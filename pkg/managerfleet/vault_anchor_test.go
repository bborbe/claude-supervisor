// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet_test

import (
	"context"
	stderrors "errors"
	"fmt"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

// fakeVault is a VaultAPIClient over fixed rows and pages.
type fakeVault struct {
	rows        map[string][]pkg.VaultAPIRow
	pages       map[string]pkg.VaultAPIPage
	err         error
	pageErr     error
	requests    *[]fieldRequest
	unsupported map[string]bool
	respectCtx  bool
}

// fieldRequest records one ListFields call's kind and projected fields.
type fieldRequest struct {
	kind   string
	fields []string
}

func (f fakeVault) List(context.Context, string) ([]pkg.VaultAPIRow, error) {
	return nil, nil
}

func (f fakeVault) ListAll(_ context.Context, kind string) ([]pkg.VaultAPIRow, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.rows[kind], nil
}

// ListFields serves the projection the way the server does — blanking every
// field the request did not name. The anchor reads only a few fields of a row;
// a field dropped from its projection list must fail here rather than arrive
// empty in production and answer a terminal status, a stop or a defer wrongly.
func (f fakeVault) ListFields(ctx context.Context, kind string, fields []string) ([]pkg.VaultAPIRow, error) {
	if f.respectCtx && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if f.requests != nil {
		*f.requests = append(*f.requests, fieldRequest{kind: kind, fields: fields})
	}
	for _, field := range fields {
		if f.unsupported[field] || f.unsupported[kind+"/"+field] {
			return nil, fmt.Errorf(
				"%w: vault-api: 400 unknown_field field=%s", pkg.ErrVaultAPIUnknownField, field,
			)
		}
	}
	rows, err := f.ListAll(context.Background(), kind)
	if err != nil {
		return nil, err
	}
	wanted := make(map[string]struct{}, len(fields))
	for _, name := range fields {
		wanted[name] = struct{}{}
	}
	out := make([]pkg.VaultAPIRow, 0, len(rows))
	for _, row := range rows {
		if _, ok := wanted["id"]; !ok {
			row.ID = ""
		}
		if _, ok := wanted["status"]; !ok {
			row.Status = ""
		}
		if _, ok := wanted["claude_session_id"]; !ok {
			row.SessionID = ""
		}
		if _, ok := wanted["defer_date"]; !ok {
			row.DeferDate = ""
		}
		if _, ok := wanted["running"]; !ok {
			row.Running = false
		}
		if _, ok := wanted["running_set"]; !ok {
			row.RunningSet = false
		}
		if _, ok := wanted["card_id"]; !ok {
			row.CardID = ""
		}
		if _, ok := wanted["flag"]; !ok {
			row.Flag = false
		}
		if _, ok := wanted["flag_set_by"]; !ok {
			row.FlagSetBy = ""
		}
		out = append(out, row)
	}
	return out, nil
}

func (f fakeVault) ListRunning(_ context.Context, kind string) ([]pkg.VaultAPIRow, error) {
	rows, err := f.ListAll(context.Background(), kind)
	if err != nil {
		return nil, err
	}
	out := make([]pkg.VaultAPIRow, 0, len(rows))
	for _, row := range rows {
		if row.Running {
			out = append(out, row)
		}
	}
	return out, nil
}

func (f fakeVault) Page(_ context.Context, _, id, _ string) (pkg.VaultAPIPage, error) {
	if f.pageErr != nil {
		return pkg.VaultAPIPage{}, f.pageErr
	}
	return f.pages[id], nil
}

var _ = ginkgo.Describe("the vault anchor", func() {
	ctx := context.Background()

	ginkgo.It("reports the sessions every page carries", func() {
		anchor := &managerfleet.VaultAnchor{Client: fakeVault{rows: map[string][]pkg.VaultAPIRow{
			"task": {{ID: "t1", SessionID: "sid-1", Status: "in_progress"}},
		}}}
		carried, complete := anchor.Sessions(ctx)
		gomega.Expect(complete).To(gomega.BeTrue())
		gomega.Expect(carried).To(gomega.HaveKey("sid-1"))
	})

	// A failed read proved nothing — that is task-unresolved, not unanchored.
	ginkgo.It("reports incomplete when a kind cannot be read", func() {
		anchor := &managerfleet.VaultAnchor{Client: fakeVault{err: stderrors.New("down")}}
		_, complete := anchor.Sessions(ctx)
		gomega.Expect(complete).To(gomega.BeFalse())
	})

	ginkgo.DescribeTable("terminal statuses permit the close",
		func(status string, wantOpen bool) {
			anchor := &managerfleet.VaultAnchor{Client: fakeVault{rows: map[string][]pkg.VaultAPIRow{
				"task": {{ID: "t1", SessionID: "sid-1", Status: status}},
			}}}
			gomega.Expect(anchor.Open(ctx, "sid-1")).To(gomega.Equal(wantOpen))
		},
		ginkgo.Entry("in_progress is open", "in_progress", true),
		ginkgo.Entry("completed is terminal", "completed", false),
		ginkgo.Entry("aborted is terminal", "aborted", false),
		// `hold` is the operator's own decision, not an absence of one.
		ginkgo.Entry("hold is terminal", "hold", false),
	)

	// `hold` closes for a goal or topic too: it is the operator's park, not live
	// work, and the row keeps its flag and its `running` field so the tick reopens
	// it when the hold is lifted. `in_progress` and `next` still refuse.
	ginkgo.DescribeTable("a goal or topic page uses PAGE_CLOSABLE",
		func(kind, status string, wantOpen bool) {
			anchor := &managerfleet.VaultAnchor{Client: fakeVault{rows: map[string][]pkg.VaultAPIRow{
				kind: {{ID: "p1", SessionID: "sid-1", Status: status}},
			}}}
			gomega.Expect(anchor.Open(ctx, "sid-1")).To(gomega.Equal(wantOpen))
		},
		ginkgo.Entry("a goal on hold permits", "goal", "hold", false),
		ginkgo.Entry("a topic on hold permits", "topic", "hold", false),
		ginkgo.Entry("a goal completed permits", "goal", "completed", false),
		ginkgo.Entry("a topic aborted permits", "topic", "aborted", false),
		ginkgo.Entry("a goal in_progress refuses", "goal", "in_progress", true),
		ginkgo.Entry("a topic next refuses", "topic", "next", true),
	)

	// The operator stand-down is `task_terminal()`'s fourth arm: the page's
	// `running: false` permits the close even while its status is still open.
	ginkgo.It("permits a close on a task whose page says running: false", func() {
		anchor := &managerfleet.VaultAnchor{Client: fakeVault{
			rows: map[string][]pkg.VaultAPIRow{
				"task": {{ID: "t1", SessionID: "sid-1", Status: "in_progress", RunningSet: true}},
			},
		}}
		gomega.Expect(anchor.Open(ctx, "sid-1")).To(gomega.BeFalse())
	})

	ginkgo.It("permits a close on a goal whose page says running: false", func() {
		anchor := &managerfleet.VaultAnchor{Client: fakeVault{rows: map[string][]pkg.VaultAPIRow{
			"goal": {{ID: "g1", SessionID: "sid-1", Status: "in_progress", RunningSet: true}},
		}}}
		gomega.Expect(anchor.Open(ctx, "sid-1")).To(gomega.BeFalse())
	})

	ginkgo.DescribeTable("a flagged page carrying running: false",
		func(setBy string, wantOpen bool) {
			anchor := &managerfleet.VaultAnchor{Client: fakeVault{rows: map[string][]pkg.VaultAPIRow{
				"goal": {{ID: "g1", SessionID: "sid-1", Status: "in_progress", RunningSet: true,
					Flag: true, FlagSetBy: setBy}},
			}}}
			gomega.Expect(anchor.Open(ctx, "sid-1")).To(gomega.Equal(wantOpen))
		},
		ginkgo.Entry("the operator's flag refuses the close", "operator", true),
		ginkgo.Entry("an agent's flag permits it", "agent", false),
	)

	// The typed row wins over a disagreeing page frontmatter: the row says
	// running: false (stand-down) while the page map says running: true.
	ginkgo.It("takes the task's running state from the typed row, not the page frontmatter", func() {
		anchor := &managerfleet.VaultAnchor{Client: fakeVault{
			rows: map[string][]pkg.VaultAPIRow{
				"task": {{ID: "t1", SessionID: "sid-1", Status: "in_progress", RunningSet: true}},
			},
			pages: map[string]pkg.VaultAPIPage{
				"t1": {Frontmatter: map[string]any{"running": true}},
			},
		}}
		gomega.Expect(anchor.Open(ctx, "sid-1")).To(gomega.BeFalse())
	})

	ginkgo.It("refuses the close when the task rows cannot be read", func() {
		anchor := &managerfleet.VaultAnchor{Client: fakeVault{
			err: stderrors.New("vault-api down"),
		}}
		gomega.Expect(anchor.Open(ctx, "sid-1")).To(gomega.BeTrue())
	})

	ginkgo.It("does not refuse a close when running is absent", func() {
		anchor := &managerfleet.VaultAnchor{Client: fakeVault{
			rows: map[string][]pkg.VaultAPIRow{
				"task": {{ID: "t1", SessionID: "sid-1", Status: "in_progress"}},
			},
		}}
		gomega.Expect(anchor.Open(ctx, "sid-1")).To(gomega.BeTrue())
	})

	ginkgo.It("does not refuse a task page carrying legacy stopped: true alongside running: true", func() {
		anchor := &managerfleet.VaultAnchor{Client: fakeVault{
			rows: map[string][]pkg.VaultAPIRow{
				"task": {{ID: "t1", SessionID: "sid-1", Status: "in_progress", Running: true, RunningSet: true}},
			},
		}}
		gomega.Expect(anchor.Open(ctx, "sid-1")).To(gomega.BeTrue())
	})

	ginkgo.It("falls back to the legacy projection when vault-api refuses a newer field", func() {
		anchor := &managerfleet.VaultAnchor{Client: fakeVault{
			unsupported: map[string]bool{"card_id": true, "task/running_set": true},
			rows: map[string][]pkg.VaultAPIRow{
				"task": {{ID: "t1", SessionID: "sid-1", Status: "in_progress", RunningSet: true}},
				"goal": {{ID: "g1", SessionID: "sid-2", Status: "in_progress"}},
			},
		}}
		carried, complete := anchor.Sessions(ctx)
		gomega.Expect(complete).To(gomega.BeTrue())
		gomega.Expect(carried).To(gomega.HaveKey("sid-1"))
		gomega.Expect(carried).To(gomega.HaveKey("sid-2"))
		// On the legacy task projection running_set is not requested, so the row
		// reads with no presence and the task stays open.
		gomega.Expect(anchor.Open(ctx, "sid-1")).To(gomega.BeTrue())
	})

	ginkgo.It("does not let a cancelled first caller poison the cached load", func() {
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		anchor := &managerfleet.VaultAnchor{Client: fakeVault{
			respectCtx: true,
			rows: map[string][]pkg.VaultAPIRow{
				"task": {{ID: "t1", SessionID: "sid-1", Status: "in_progress"}},
			},
		}}
		carried, complete := anchor.Sessions(cancelled)
		gomega.Expect(complete).To(gomega.BeTrue())
		gomega.Expect(carried).To(gomega.HaveKey("sid-1"))
		gomega.Expect(anchor.Open(ctx, "sid-1")).To(gomega.BeTrue())
	})

	ginkgo.It("does not retry the legacy projection on an error that is not unknown_field", func() {
		var requests []fieldRequest
		anchor := &managerfleet.VaultAnchor{Client: fakeVault{
			requests: &requests,
			err:      stderrors.New("vault-api down"),
		}}
		_, complete := anchor.Sessions(ctx)
		gomega.Expect(complete).To(gomega.BeFalse())
		gomega.Expect(requests).To(gomega.HaveLen(3))
		for _, request := range requests {
			gomega.Expect(request.fields).To(gomega.ContainElement("running_set"))
			gomega.Expect(request.fields).To(gomega.ContainElement("card_id"))
		}
	})

	ginkgo.It("reads a legacy task's running state from the record endpoint's typed Running", func() {
		stopped := false
		anchor := &managerfleet.VaultAnchor{Client: fakeVault{
			unsupported: map[string]bool{"card_id": true, "task/running_set": true},
			rows: map[string][]pkg.VaultAPIRow{
				"task": {{ID: "t1", SessionID: "sid-1", Status: "in_progress", RunningSet: true}},
			},
			pages: map[string]pkg.VaultAPIPage{
				"t1": {Running: &stopped},
			},
		}}
		gomega.Expect(anchor.Open(ctx, "sid-1")).To(gomega.BeFalse())
	})

	ginkgo.It("reads a legacy row's card_id from the record endpoint's typed CardID", func() {
		anchor := &managerfleet.VaultAnchor{Client: fakeVault{
			unsupported: map[string]bool{"card_id": true, "task/running_set": true},
			rows: map[string][]pkg.VaultAPIRow{
				"task": {{ID: "t1", SessionID: "sid-1", Status: "in_progress"}},
			},
			pages: map[string]pkg.VaultAPIPage{
				"t1": {
					CardID: "0123456789abcdef0123456789abcdef",
					Body:   "# Tasks\n\n- [ ] ⚠️ production-touching — restart the daemon\n",
				},
			},
		}}
		gomega.Expect(anchor.GateUncarded(ctx, "sid-1")).To(gomega.BeFalse())
	})

	ginkgo.It("requests running_set and card_id for every kind, including task", func() {
		var requests []fieldRequest
		anchor := &managerfleet.VaultAnchor{Client: fakeVault{
			requests: &requests,
			rows: map[string][]pkg.VaultAPIRow{
				"task": {{ID: "t1", SessionID: "sid-1", Status: "in_progress"}},
			},
		}}
		anchor.Open(ctx, "sid-1")

		byKind := map[string][]string{}
		for _, request := range requests {
			byKind[request.kind] = request.fields
		}
		for _, kind := range []string{"task", "goal", "topic"} {
			gomega.Expect(byKind[kind]).To(gomega.ContainElement("running"))
			gomega.Expect(byKind[kind]).To(gomega.ContainElement("running_set"))
			gomega.Expect(byKind[kind]).To(gomega.ContainElement("card_id"))
		}
	})

	// A future `defer_date` is `task_terminal()`'s third arm; a past one is a dead
	// park and permits nothing.
	ginkgo.DescribeTable("a defer_date decides by whether it is still ahead",
		func(deferDate string, wantOpen bool) {
			anchor := &managerfleet.VaultAnchor{
				Client: fakeVault{rows: map[string][]pkg.VaultAPIRow{
					"task": {{ID: "t1", SessionID: "sid-1", Status: "in_progress", DeferDate: deferDate}},
				}},
				Now: func() time.Time { return time.Date(2026, 12, 11, 12, 0, 0, 0, time.Local) },
			}
			gomega.Expect(anchor.Open(ctx, "sid-1")).To(gomega.Equal(wantOpen))
		},
		ginkgo.Entry("a future defer_date permits", "2027-01-01", false),
		ginkgo.Entry("a past defer_date refuses", "2026-01-01", true),
		ginkgo.Entry("no defer_date refuses", "", true),
	)

	ginkgo.It("reports uncarded when a gate is declared with no card", func() {
		anchor := &managerfleet.VaultAnchor{Client: fakeVault{
			rows: map[string][]pkg.VaultAPIRow{
				"task": {{ID: "t1", SessionID: "sid-1", Status: "in_progress"}},
			},
			pages: map[string]pkg.VaultAPIPage{
				"t1": {Body: "# Tasks\n\n- [ ] ⚠️ production-touching — restart the daemon\n"},
			},
		}}
		gomega.Expect(anchor.GateUncarded(ctx, "sid-1")).To(gomega.BeTrue())
	})

	ginkgo.It("does not report uncarded when the page records a card", func() {
		anchor := &managerfleet.VaultAnchor{Client: fakeVault{
			rows: map[string][]pkg.VaultAPIRow{
				"task": {{
					ID: "t1", SessionID: "sid-1", Status: "in_progress",
					CardID: "0123456789abcdef0123456789abcdef",
				}},
			},
			pages: map[string]pkg.VaultAPIPage{
				"t1": {
					Body: "# Tasks\n\n- [ ] ⚠️ production-touching — restart the daemon\n",
				},
			},
		}}
		gomega.Expect(anchor.GateUncarded(ctx, "sid-1")).To(gomega.BeFalse())
	})

	// The typed row wins over a disagreeing page frontmatter: the row carries
	// card_id (card recorded) while the page map carries none.
	ginkgo.It("takes card_id from the typed row, not the page frontmatter", func() {
		anchor := &managerfleet.VaultAnchor{Client: fakeVault{
			rows: map[string][]pkg.VaultAPIRow{
				"task": {{
					ID: "t1", SessionID: "sid-1", Status: "in_progress",
					CardID: "0123456789abcdef0123456789abcdef",
				}},
			},
			pages: map[string]pkg.VaultAPIPage{
				"t1": {
					Frontmatter: map[string]any{},
					Body:        "# Tasks\n\n- [ ] ⚠️ production-touching — restart the daemon\n",
				},
			},
		}}
		gomega.Expect(anchor.GateUncarded(ctx, "sid-1")).To(gomega.BeFalse())
	})

	ginkgo.It("does not report uncarded when no gate is declared", func() {
		anchor := &managerfleet.VaultAnchor{Client: fakeVault{
			rows: map[string][]pkg.VaultAPIRow{
				"task": {{ID: "t1", SessionID: "sid-1", Status: "in_progress"}},
			},
			pages: map[string]pkg.VaultAPIPage{"t1": {Body: "# Tasks\n\n- [ ] write the test\n"}},
		}}
		gomega.Expect(anchor.GateUncarded(ctx, "sid-1")).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("log-file tail readers", func() {
	ginkgo.It("takes the last entry line and skips the log frontmatter", func() {
		logText := "---\npage_type: log\n---\n\n- 2026-12-23 — a\n- 2026-12-24 — later (on CI green): merge it\n"
		gomega.Expect(managerfleet.LastLogLine(logText)).To(
			gomega.Equal("- 2026-12-24 — later (on CI green): merge it"))
		gomega.Expect(managerfleet.LastLogLine("---\npage_type: log\n---\n")).To(gomega.Equal(""))
	})
	ginkgo.It("reads the held-awaiting phrase from the log tail", func() {
		gomega.Expect(managerfleet.GateDeclaredTail("# Tasks\n- [ ] x\n", "- 2026-12-24 — waiting on the operator")).
			To(gomega.BeTrue())
		gomega.Expect(managerfleet.GateDeclaredTail("# Tasks\n- [ ] x\n", "- 2026-12-24 — done")).To(gomega.BeFalse())
	})
	ginkgo.It("reads a card id from the log tail", func() {
		gomega.Expect(managerfleet.CardRecordedTail("", "- 2026-12-24 — card 0123456789abcdef0123456789abcdef")).
			To(gomega.BeTrue())
		gomega.Expect(managerfleet.CardRecordedTail("", "- 2026-12-24 — none")).To(gomega.BeFalse())
	})
})

// logVault is a fakeVault that serves a page's log file and records the names
// WaitPageLog was asked for.
type logVault struct {
	fakeVault
	names []string
}

func (v *logVault) WaitPageLog(_ context.Context, _, _, name string) (string, bool, error) {
	v.names = append(v.names, name)
	return "---\npage_type: log\n---\n\n- 2026-12-24 — waiting on the operator\n", true, nil
}

var _ = ginkgo.Describe("VaultAnchor log-file tail", func() {
	ginkgo.It("reads the log file under the page title, not the row id", func() {
		vault := &logVault{fakeVault: fakeVault{
			rows: map[string][]pkg.VaultAPIRow{
				"task": {{ID: "t1", Title: "A Task", SessionID: "sid-1", Status: "in_progress"}},
			},
			pages: map[string]pkg.VaultAPIPage{
				"t1": {Body: "# Tasks\n\n- [ ] something\n"},
			},
		}}
		anchor := &managerfleet.VaultAnchor{Client: vault}
		gomega.Expect(anchor.GateUncarded(context.Background(), "sid-1")).To(gomega.BeTrue())
		gomega.Expect(vault.names).To(gomega.Equal([]string{"A Task"}))
	})
})
