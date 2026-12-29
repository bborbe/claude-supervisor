// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

type nativeSupervisor struct {
	children []Session
	err      error
}

func (n nativeSupervisor) List(context.Context) ([]Session, error) { return n.children, n.err }

// fakeVaultAPI answers the two questions the source asks. It is the whole point
// of the client interface: an outage, an empty set and a row are all producible
// without a server or a vault on disk.
type fakeVaultAPI struct {
	eligible map[string][]VaultAPIRow
	all      map[string][]VaultAPIRow
	pages    map[string]VaultAPIPage
	// pageErr makes Page fail for ONE id, reproducing the live trigger: vault-api
	// answers 500 for a single unreadable page while the rest read fine. A whole-
	// client outage is `err`; a per-page failure must not be simulated by `err`,
	// which fails every page and so cannot prove per-row isolation.
	pageErr map[string]error
	err     error
	// pageTexts serves the page-text read by vault-relative path (a task's log
	// file); a path not in the map is a 404, which is "no log file".
	pageTexts map[string]string
}

// PageTextInVault serves the log-file read by vault-relative path.
func (f fakeVaultAPI) PageTextInVault(
	_ context.Context, _, relPath string,
) (string, bool, error) {
	if f.err != nil {
		return "", false, f.err
	}
	content, ok := f.pageTexts[relPath]
	if !ok {
		return "", false, nil
	}
	return content, true, nil
}

func (f fakeVaultAPI) List(_ context.Context, kind string) ([]VaultAPIRow, error) {
	if f.err != nil {
		return nil, f.err
	}
	if rows, ok := f.eligible[kind]; ok {
		return rows, nil
	}
	return []VaultAPIRow{}, nil
}

func (f fakeVaultAPI) ListAll(_ context.Context, kind string) ([]VaultAPIRow, error) {
	if f.err != nil {
		return nil, f.err
	}
	if rows, ok := f.all[kind]; ok {
		return rows, nil
	}
	return []VaultAPIRow{}, nil
}

// ListFields serves the projection the way the server does — by blanking every
// field the request did not name.
//
// The blanking is the point. A fake that returned whole rows would let a field
// missing from the tick's own projection list pass the whole suite and then
// arrive empty in production, where it resolves a wrong owner, blocker or defer
// date with no error at all. VaultAPIRow carries no omitempty, so "not served" is
// exactly the zero value.
func (f fakeVaultAPI) ListFields(
	_ context.Context, kind string, fields []string,
) ([]VaultAPIRow, error) {
	rows, err := f.ListAll(context.Background(), kind)
	if err != nil {
		return nil, err
	}
	wanted := make(map[string]struct{}, len(fields))
	for _, name := range fields {
		wanted[name] = struct{}{}
	}
	out := make([]VaultAPIRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, projectedRow(row, wanted))
	}
	return out, nil
}

// projectedRow blanks every field the projection did not name.
func projectedRow(row VaultAPIRow, wanted map[string]struct{}) VaultAPIRow {
	keep := func(name string) bool {
		_, ok := wanted[name]
		return ok
	}
	if !keep("id") {
		row.ID = ""
	}
	if !keep("title") {
		row.Title = ""
	}
	if !keep("path") {
		row.Path = ""
	}
	if !keep("status") {
		row.Status = ""
	}
	if !keep("flag") {
		row.Flag = false
	}
	if !keep("vault") {
		row.Vault = ""
	}
	if !keep("claude_session_id") {
		row.SessionID = ""
	}
	if !keep("goals") {
		row.Goals = nil
	}
	if !keep("flag_set_by") {
		row.FlagSetBy = ""
	}
	if !keep("role") {
		row.Role = ""
	}
	if !keep("mode") {
		row.Mode = ""
	}
	if !keep("defer_date") {
		row.DeferDate = ""
	}
	if !keep("blocked_by") {
		row.BlockedBy = nil
	}
	if !keep("stopped") {
		row.Stopped = false
	}
	if !keep("stop_date") {
		row.StopDate = nil
	}
	if !keep("phase") {
		row.Phase = ""
	}
	if !keep("priority") {
		row.Priority = 0
	}
	if !keep("running") {
		row.Running = false
	}
	if !keep("running_set") {
		row.RunningSet = false
	}
	return row
}

// ListRunning serves the running set, applying the same predicate the server
// applies so a fixture's running-but-unflagged row still reaches the union.
func (f fakeVaultAPI) ListRunning(_ context.Context, kind string) ([]VaultAPIRow, error) {
	rows, err := f.ListAll(context.Background(), kind)
	if err != nil {
		return nil, err
	}
	out := make([]VaultAPIRow, 0, len(rows))
	for _, row := range rows {
		if row.Running {
			out = append(out, row)
		}
	}
	return out, nil
}

func (f fakeVaultAPI) Page(_ context.Context, _, id, _ string) (VaultAPIPage, error) {
	if f.err != nil {
		return VaultAPIPage{}, f.err
	}
	if err, ok := f.pageErr[id]; ok {
		return VaultAPIPage{}, err
	}
	return f.pages[id], nil
}

// taskRow is an operator-flagged row: the index serves flag_set_by for every kind
// now, so a fixture without it is refused rather than opened.
func taskRow(id, title string) VaultAPIRow {
	return VaultAPIRow{
		ID:        id,
		Title:     title,
		Status:    "in_progress",
		Flag:      true,
		Vault:     "private-personal",
		FlagSetBy: "operator",
	}
}

// taskRowWith is taskRow with the frontmatter fields a spec names projected onto
// the typed row — the projection the reader reads them from since vault-api
// serves them on TaskItem.
func taskRowWith(id, title string, fields map[string]any) VaultAPIRow {
	row := taskRow(id, title)
	if v, ok := fields["role"].(string); ok {
		row.Role = v
	}
	if v, ok := fields["mode"].(string); ok {
		row.Mode = v
	}
	if v, ok := fields["flag_set_by"].(string); ok {
		row.FlagSetBy = v
	}
	if v, ok := fields["cwd"].(string); ok {
		row.Cwd = v
	}
	if v, ok := fields["defer_date"].(string); ok {
		row.DeferDate = v
	}
	if v, ok := fields["managed_by"].(string); ok {
		row.ManagedBy = v
	}
	if v, ok := fields["phase"].(string); ok {
		row.Phase = v
	}
	switch v := fields["blocked_by"].(type) {
	case []any:
		for _, entry := range v {
			if text, ok := entry.(string); ok {
				row.BlockedBy = append(row.BlockedBy, text)
			}
		}
	case []string:
		row.BlockedBy = v
	}
	if v, ok := fields["goals"].([]string); ok {
		row.Goals = v
	}
	if v, ok := fields["running"].(bool); ok {
		row.Running = v
		row.RunningSet = true
	}
	return row
}

var _ = ginkgo.Describe("VaultAPIFlaggedRowsSource", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() { ctx = context.Background() })

	source := func(client VaultAPIClient, registry SessionRegistry) VaultAPIFlaggedRowsSource {
		return VaultAPIFlaggedRowsSource{
			Client:     client,
			Supervisor: nativeSupervisor{},
			Registry:   registry,
		}
	}

	ginkgo.It("reads an operator-flagged task from the client, not from disk", func() {
		client := fakeVaultAPI{
			eligible: map[string][]VaultAPIRow{"task": {
				taskRowWith("t1", "Alpha", map[string]any{"role": "agent", "flag_set_by": "operator"}),
			}},
		}

		rows, err := source(client, nil).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Name).To(gomega.Equal("Alpha"))
		gomega.Expect(rows[0].Kind).To(gomega.Equal("task"))
		gomega.Expect(rows[0].Role).To(gomega.Equal(RoleAgent))
		gomega.Expect(rows[0].Refused).To(gomega.BeEmpty())
	})

	ginkgo.It("one unreadable page is a named row error, the readable rows still return", func() {
		// The live trigger: vault-api answers 500 for ONE page. Before the fix the
		// loop returned on the first per-row error, failing the whole read; here the
		// bad page must become a single named row and the other rows must survive.
		client := fakeVaultAPI{
			eligible: map[string][]VaultAPIRow{"task": {
				taskRowWith("t1", "Alpha", map[string]any{"role": "agent", "flag_set_by": "operator"}),
				taskRow("t2", "Broken"),
				taskRowWith("t3", "Gamma", map[string]any{"role": "agent", "flag_set_by": "operator"}),
			}},
			pageErr: map[string]error{
				"t2": stderrors.New("vault-api answered 500 for tasks/t2: vault-api unavailable"),
			},
		}

		rows, err := source(client, nil).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(3))

		byName := map[string]FlaggedRow{}
		for _, row := range rows {
			byName[row.Name] = row
		}
		gomega.Expect(byName["Alpha"].RowError).To(gomega.BeEmpty())
		gomega.Expect(byName["Gamma"].RowError).To(gomega.BeEmpty())
		gomega.Expect(byName["Broken"].RowError).To(gomega.ContainSubstring("500"))
		gomega.Expect(byName["Broken"].Kind).To(gomega.Equal("task"))
		gomega.Expect(byName["Broken"].Vault).To(gomega.Equal("private-personal"))
	})

	ginkgo.It("carries the provenance refusal for an agent-set flag", func() {
		client := fakeVaultAPI{
			eligible: map[string][]VaultAPIRow{"task": {
				taskRowWith("t1", "Alpha", map[string]any{"flag_set_by": "agent"}),
			}},
		}

		rows, err := source(client, nil).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Refused).To(gomega.ContainElement(RefusalAgentSetFlag))
	})

	ginkgo.It("carries a DISTINCT refusal for unrecorded provenance, with the remedy", func() {
		// `unknown` is the no-actor default. It must not read as agent-set: the
		// refusal names the state and the one command that records the actor, so a
		// legitimate operator row is not permanently unopenable.
		client := fakeVaultAPI{
			eligible: map[string][]VaultAPIRow{"task": {
				taskRowWith("t1", "Alpha", map[string]any{"flag_set_by": "unknown"}),
			}},
		}

		rows, err := source(client, nil).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Provenance).To(gomega.Equal(ProvenanceUnrecorded))
		gomega.Expect(rows[0].Refused).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Refused[0]).To(gomega.ContainSubstring(RefusalProvenanceUnrecorded))
		gomega.Expect(rows[0].Refused[0]).NotTo(gomega.ContainSubstring(RefusalAgentSetFlag))
		gomega.Expect(rows[0].Refused[0]).To(gomega.ContainSubstring("--by operator"))
	})

	ginkgo.It("carries the provenance class on an admitted row", func() {
		client := fakeVaultAPI{
			eligible: map[string][]VaultAPIRow{"task": {
				taskRowWith("t1", "Alpha", map[string]any{"flag_set_by": "operator"}),
			}},
		}

		rows, err := source(client, nil).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Provenance).To(gomega.Equal(ProvenanceOperator))
		gomega.Expect(rows[0].Refused).To(gomega.BeEmpty())
	})

	ginkgo.It("applies the provenance rule to goals and topics too", func() {
		// The index serves flag_set_by for every kind, so the pre-swap rule applies
		// uniformly: an operator flag opens, an agent flag refuses.
		client := fakeVaultAPI{
			eligible: map[string][]VaultAPIRow{
				"goal": {
					{ID: "g1", Title: "Operator Goal", Status: "in_progress", Flag: true,
						Vault: "v", FlagSetBy: "operator"},
					{ID: "g2", Title: "Agent Goal", Status: "in_progress", Flag: true,
						Vault: "v", FlagSetBy: "agent"},
				},
				"topic": {{ID: "p1", Title: "A Topic", Status: "in_progress", Flag: true,
					Vault: "v", FlagSetBy: "operator"}},
			},
		}

		rows, err := source(client, nil).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(3))
		byName := map[string]FlaggedRow{}
		for _, row := range rows {
			byName[row.Name] = row
		}
		gomega.Expect(byName["Operator Goal"].Refused).To(gomega.BeEmpty())
		gomega.Expect(byName["A Topic"].Refused).To(gomega.BeEmpty())
		gomega.Expect(byName["Agent Goal"].Refused).To(gomega.ContainElement(RefusalAgentSetFlag))
	})

	ginkgo.It("reports a goal deferred to the future as deferred, without dropping it", func() {
		// The deleted page-reading source parsed defer_date from every page. Reading
		// it only for tasks let a future-deferred goal open its manager early. The
		// row is now REPORTED with Deferred set so the census can name it; `decision`
		// holds it, so the manager still cannot open early.
		client := fakeVaultAPI{
			eligible: map[string][]VaultAPIRow{
				"goal": {{ID: "g1", Title: "Later Goal", Status: "in_progress", Flag: true,
					Vault: "v", DeferDate: "2999-01-01"}},
			},
		}

		rows, err := source(client, nil).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Deferred).To(gomega.BeTrue())
	})

	ginkgo.It("carries a goal's own role and blockers", func() {
		client := fakeVaultAPI{
			eligible: map[string][]VaultAPIRow{
				"goal": {{ID: "g1", Title: "A Goal", Status: "in_progress", Flag: true,
					Vault: "v", Role: "manager", BlockedBy: []string{"[[Unfinished]]"}}},
			},
		}

		rows, err := source(client, nil).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Role).To(gomega.Equal(RoleManager))
		gomega.Expect(rows[0].BlockedBy).To(gomega.ConsistOf("[[Unfinished]]"))
	})

	ginkgo.It("carries a goal's and topic's phase; an operator flag still opens a subject below execution", func() {
		// vault-api serves phase on GoalItem/TopicItem. Before this the row's Phase
		// was populated only for tasks. An operator-flagged subject below execution
		// is not held (its manager runs the gate); an agent-flagged one is refused by
		// provenance before the hold is ever consulted.
		client := fakeVaultAPI{
			eligible: map[string][]VaultAPIRow{
				"goal": {
					{ID: "g1", Title: "Operator Todo Goal", Status: "in_progress", Flag: true,
						Vault: "v", FlagSetBy: "operator", Phase: "todo"},
					{ID: "g2", Title: "Agent Todo Goal", Status: "in_progress", Flag: true,
						Vault: "v", FlagSetBy: "agent", Phase: "todo"},
					{ID: "g3", Title: "Planning Goal", Status: "in_progress", Flag: true,
						Vault: "v", FlagSetBy: "operator", Phase: "planning"},
				},
				"topic": {{ID: "p1", Title: "Operator Todo Topic", Status: "in_progress", Flag: true,
					Vault: "v", FlagSetBy: "operator", Phase: "todo"}},
			},
		}

		rows, err := source(client, nil).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(4))
		byName := map[string]FlaggedRow{}
		for _, row := range rows {
			byName[row.Name] = row
		}
		gomega.Expect(byName["Operator Todo Goal"].Phase).To(gomega.Equal("todo"))
		gomega.Expect(byName["Planning Goal"].Phase).To(gomega.Equal("planning"))
		gomega.Expect(byName["Operator Todo Topic"].Phase).To(gomega.Equal("todo"))

		gomega.Expect(heldStateReason(byName["Operator Todo Goal"])).To(gomega.BeEmpty())
		gomega.Expect(heldStateReason(byName["Operator Todo Topic"])).To(gomega.BeEmpty())
		gomega.Expect(heldStateReason(byName["Planning Goal"])).To(gomega.BeEmpty())
		gomega.Expect(byName["Agent Todo Goal"].Refused).To(gomega.ContainElement(RefusalAgentSetFlag),
			"decision() reads Refused before heldStateReason, so the refusal is what holds it")
	})

	ginkgo.It("keys the goal→topic map by the case-preserving title", func() {
		// ResolveOwner looks the goal up with the page's own Title-Case title, so a
		// folded key made the declaring-topic rung unreachable for every Title-Case
		// page and the owner silently fell through to the fleet.
		client := fakeVaultAPI{
			all: map[string][]VaultAPIRow{
				"topic": {{
					ID: "p1", Title: "A Topic", Vault: "v",
					Goals: []string{"[[A Goal]]"},
				}},
			},
		}

		idx, err := source(client, nil).subjectIndex(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(topicOfForVault(idx, "v")).To(gomega.HaveKey("A Goal"))
		gomega.Expect(wikilinkTitle("[[A Goal|alias]]")).To(gomega.Equal("A Goal"))
	})

	ginkgo.It("emits rows_source only when the source names one", func() {
		gomega.Expect(FlaggedTickResult{RowsSource: "vault-api"}.Line()).
			To(gomega.ContainSubstring("rows_source=vault-api"))
		gomega.Expect(FlaggedTickResult{}.Line()).
			ToNot(gomega.ContainSubstring("rows_source="))
	})

	ginkgo.It("drops a blocker the index reports as completed", func() {
		client := fakeVaultAPI{
			eligible: map[string][]VaultAPIRow{
				"task": {{ID: "t1", Title: "Blocked", Status: "in_progress", Flag: true, Vault: "v",
					FlagSetBy: "operator", BlockedBy: []string{"[[Done Already]]"}}},
			},
			all: map[string][]VaultAPIRow{
				"task": {{ID: "t2", Title: "Done Already", Status: "completed", Vault: "v"}},
			},
		}

		rows, err := source(client, nil).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].BlockedBy).To(gomega.BeEmpty(),
			"a blocker that already completed must not keep the row blocked")
	})

	ginkgo.It("classifies a task under a future-deferred parent goal as deferred, not stalled", func() {
		// The live specimen: a task with no `defer_date` of its own whose parent goal
		// carries a future one. The task endpoint serves only the task's own date, so
		// without the goal lookup the row read `broken / progress-stalled` although it
		// waits on a date that will pass on its own.
		child := taskRow("t-child", "Child of a Deferred Goal")
		child.Goals = []string{"[[Deferred Parent Goal]]"}
		child.Role = "agent"
		child.Phase = "execution"
		parent := VaultAPIRow{
			ID: "g-parent", Title: "Deferred Parent Goal", Status: "in_progress",
			Flag: true, Vault: "private-personal", FlagSetBy: "operator",
			DeferDate: "2026-12-20T02:00:00+01:00",
		}
		client := fakeVaultAPI{
			eligible: map[string][]VaultAPIRow{"task": {child}},
			all:      map[string][]VaultAPIRow{"goal": {parent}},
		}
		src := source(client, nil)
		src.Now = fixedNow(time.Date(2026, 12, 9, 22, 0, 0, 0, time.UTC))

		rows, err := src.Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Deferred).To(gomega.BeTrue(),
			"a parent goal's future defer_date defers the task, with no date of its own")
		gomega.Expect(rows[0].DeferDate).To(gomega.BeEmpty(),
			"the row carries no defer_date of its own; the inherited park is the parent's")
	})

	ginkgo.It("does not defer a task whose parent goal's defer_date has already passed", func() {
		child := taskRow("t-child", "Child of a Dead-Park Goal")
		child.Goals = []string{"[[Past-Dated Goal]]"}
		child.Role = "agent"
		child.Phase = "execution"
		parent := VaultAPIRow{
			ID: "g-parent", Title: "Past-Dated Goal", Status: "in_progress",
			Flag: true, Vault: "private-personal", FlagSetBy: "operator",
			DeferDate: "2026-12-01T02:00:00+01:00",
		}
		client := fakeVaultAPI{
			eligible: map[string][]VaultAPIRow{"task": {child}},
			all:      map[string][]VaultAPIRow{"goal": {parent}},
		}
		src := source(client, nil)
		src.Now = fixedNow(time.Date(2026, 12, 9, 22, 0, 0, 0, time.UTC))

		rows, err := src.Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Deferred).To(gomega.BeFalse(),
			"an expired parent defer is a dead park, not a wait")
	})

	ginkgo.It("reads goals and topics from their own lists", func() {
		client := fakeVaultAPI{
			eligible: map[string][]VaultAPIRow{
				"goal":  {{ID: "g1", Title: "A Goal", Status: "in_progress", Flag: true, Vault: "v"}},
				"topic": {{ID: "p1", Title: "A Topic", Status: "in_progress", Flag: true, Vault: "v"}},
			},
		}

		rows, err := source(client, nil).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(2))
		kinds := []string{rows[0].Kind, rows[1].Kind}
		gomega.Expect(kinds).To(gomega.ConsistOf("goal", "topic"))
	})

	ginkgo.It("reports an outage as ErrVaultAPIUnavailable, never as no rows", func() {
		client := fakeVaultAPI{err: ErrVaultAPIUnavailable}

		rows, err := source(client, nil).Rows(ctx)
		gomega.Expect(rows).To(gomega.BeNil())
		gomega.Expect(stderrors.Is(err, ErrVaultAPIUnavailable)).To(gomega.BeTrue())
	})

	ginkgo.It("fails rather than reporting no rows when the child table cannot be read", func() {
		client := fakeVaultAPI{}
		s := VaultAPIFlaggedRowsSource{
			Client:     client,
			Supervisor: nativeSupervisor{err: stderrors.New("boom")},
		}

		_, err := s.Rows(ctx)
		gomega.Expect(err).ToNot(gomega.BeNil())
	})

	ginkgo.It("reports a flagged page deferred to the future as deferred, without dropping it", func() {
		client := fakeVaultAPI{
			eligible: map[string][]VaultAPIRow{"task": {
				taskRowWith("t1", "Later", map[string]any{"defer_date": "2999-01-01"}),
			}},
		}

		rows, err := source(client, nil).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Deferred).To(gomega.BeTrue())
		gomega.Expect(rows[0].DeadPark).To(gomega.BeFalse())
	})

	ginkgo.It("names an expired defer_date as a dead park, still openable", func() {
		client := fakeVaultAPI{
			eligible: map[string][]VaultAPIRow{"task": {
				taskRowWith("t1", "Overdue", map[string]any{"defer_date": "2020-01-01"}),
			}},
		}

		rows, err := source(client, nil).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].DeadPark).To(gomega.BeTrue())
		gomega.Expect(rows[0].Deferred).To(gomega.BeFalse())
	})

	ginkgo.It("resolves a goal's owner through its declaring topic", func() {
		client := fakeVaultAPI{
			eligible: map[string][]VaultAPIRow{
				"goal": {{ID: "g1", Title: "A Goal", Status: "in_progress", Flag: true, Vault: "v"}},
			},
			all: map[string][]VaultAPIRow{
				"topic": {{
					ID: "p1", Title: "A Topic", Status: "in_progress", Vault: "v",
					Goals: []string{"[[A Goal]]"},
				}},
			},
		}

		rows, err := source(client, nil).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		// The goal is owned by the topic that declares it, so the branch is the
		// manager route rather than a fleet-level create.
		gomega.Expect(rows[0].Branch).ToNot(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("bounded admission path for absent goal managers", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() { ctx = context.Background() })

	// Nothing recorded is live, so every recorded session reads ABSENT — the
	// crash this path exists to restart. A live topic manager is added per test
	// where the resume branch needs a live chain.
	source := func(client VaultAPIClient, registry SessionRegistry) VaultAPIFlaggedRowsSource {
		return VaultAPIFlaggedRowsSource{
			Client:     client,
			Supervisor: nativeSupervisor{},
			Registry:   registry,
		}
	}

	// liveTopic registers a topic manager by name, so the goal's owner chain is
	// live and ResolveBranch reaches `resume` rather than `open-manager`.
	liveTopic := func(topic string) SessionRegistry {
		return &fakeFleetRegistry{entries: []RegistryEntry{
			{SessionID: "topic-mgr", Name: topic, PID: 1},
		}}
	}

	ginkgo.It("resumes an unflagged, topic-declared goal whose recorded manager is absent", func() {
		// The gap: the operator never flagged this goal, so the provenance rule
		// refused it and nothing restarted its crashed manager. The admission path
		// must clear that refusal and let the tick resume the recorded session.
		client := fakeVaultAPI{
			eligible: map[string][]VaultAPIRow{
				"goal": {{
					ID: "g1", Title: "Crashed Goal", Status: "in_progress",
					Vault: "v", SessionID: "s-crashed", Priority: 1,
				}},
			},
			all: map[string][]VaultAPIRow{
				"topic": {{
					ID: "p1", Title: "A Topic", Vault: "v",
					Goals: []string{"[[Crashed Goal]]"},
				}},
			},
		}

		rows, err := source(client, liveTopic("A Topic")).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Liveness).To(gomega.Equal("ABSENT"))
		gomega.Expect(rows[0].Refused).To(gomega.BeEmpty(),
			"the admission path must clear the provenance refusal, or the tick refuses the row")
		gomega.Expect(rows[0].Branch).To(gomega.Equal("resume"))
	})

	ginkgo.It("holds an admitted absent goal still in the approval inbox instead of resuming it", func() {
		// The one tick behaviour the goal phase changes. The admission path clears
		// the provenance refusal of an unflagged, topic-declared goal, so the hold is
		// the next gate it meets. With Phase empty (before vault-api's phase was
		// decoded) an unapproved `todo` goal was resumed — into a manager whose loop
		// refuses below execution and stands straight back down.
		client := fakeVaultAPI{
			eligible: map[string][]VaultAPIRow{
				"goal": {
					{ID: "g1", Title: "Inbox Goal", Status: "in_progress",
						Vault: "v", SessionID: "s-inbox", Priority: 2, Phase: "todo"},
					{ID: "g2", Title: "Running Goal", Status: "in_progress",
						Vault: "v", SessionID: "s-running", Priority: 1, Phase: "execution"},
				},
			},
			all: map[string][]VaultAPIRow{
				"topic": {{
					ID: "p1", Title: "A Topic", Vault: "v",
					Goals: []string{"[[Inbox Goal]]", "[[Running Goal]]"},
				}},
			},
		}

		rows, err := source(client, liveTopic("A Topic")).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		byName := map[string]FlaggedRow{}
		for _, row := range rows {
			byName[row.Name] = row
		}
		gomega.Expect(byName).To(gomega.HaveKey("Inbox Goal"))
		gomega.Expect(byName).To(gomega.HaveKey("Running Goal"))
		gomega.Expect(byName["Inbox Goal"].Refused).To(gomega.BeEmpty())
		gomega.Expect(heldStateReason(byName["Inbox Goal"])).To(gomega.Equal("awaiting-approval"))
		gomega.Expect(heldStateReason(byName["Running Goal"])).To(gomega.BeEmpty())
	})

	ginkgo.It("admits at most the cap and marks the rest admission-capped", func() {
		// The ruling's written rule: 3 absent rows yield exactly 2 admissions. The
		// third is held for the next tick (admission-capped), not dropped — the
		// separate re-check case below covers a row that resumed itself.
		client := fakeVaultAPI{
			eligible: map[string][]VaultAPIRow{
				"goal": {
					{ID: "g1", Title: "Low", Status: "in_progress", Vault: "v",
						SessionID: "s-low", Priority: 1},
					{ID: "g2", Title: "High", Status: "in_progress", Vault: "v",
						SessionID: "s-high", Priority: 3},
					{ID: "g3", Title: "Mid", Status: "in_progress", Vault: "v",
						SessionID: "s-mid", Priority: 2},
				},
			},
			all: map[string][]VaultAPIRow{
				"topic": {{
					ID: "p1", Title: "A Topic", Vault: "v",
					Goals: []string{"[[Low]]", "[[High]]", "[[Mid]]"},
				}},
			},
		}

		rows, err := source(client, liveTopic("A Topic")).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(3))

		byName := map[string]FlaggedRow{}
		for _, row := range rows {
			byName[row.Name] = row
		}
		gomega.Expect(byName["High"].Refused).To(gomega.BeEmpty(), "highest priority admitted")
		gomega.Expect(byName["Mid"].Refused).To(gomega.BeEmpty(), "second priority admitted")
		gomega.Expect(byName["Low"].Refused).To(gomega.Equal([]string{RefusalAdmissionCapped}),
			"the third is held for the next tick, not dropped")
	})

	ginkgo.It("does not admit a goal whose manager resumed itself between sweep and tick", func() {
		// The still-absent re-check. A manager that came back after the sweep reads
		// LIVE on this tick's own liveness probe, so it is neither admitted nor
		// capped — admitting it would put a second writer on a live process. Delete
		// the `Liveness != "ABSENT"` guard and this case fails: the row would be
		// admitted and its provenance refusal cleared.
		client := fakeVaultAPI{
			eligible: map[string][]VaultAPIRow{
				"goal": {
					{ID: "g1", Title: "Back Already", Status: "in_progress", Vault: "v",
						SessionID: "s-live", Priority: 9},
					{ID: "g2", Title: "Still Down", Status: "in_progress", Vault: "v",
						SessionID: "s-crashed", Priority: 1},
				},
			},
			all: map[string][]VaultAPIRow{
				"topic": {{
					ID: "p1", Title: "A Topic", Vault: "v",
					Goals: []string{"[[Back Already]]", "[[Still Down]]"},
				}},
			},
		}
		registry := &fakeFleetRegistry{entries: []RegistryEntry{
			{SessionID: "topic-mgr", Name: "A Topic", PID: 1},
			{SessionID: "s-live", PID: 2},
		}}

		rows, err := source(client, registry).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		byName := map[string]FlaggedRow{}
		for _, row := range rows {
			byName[row.Name] = row
		}

		live, ok := byName["Back Already"]
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(live.Liveness).To(gomega.Equal("LIVE"))
		gomega.Expect(live.Refused).To(gomega.ContainElement(
			gomega.ContainSubstring(RefusalProvenanceUnrecorded)),
			"a resumed manager is not admitted: its provenance refusal stays")
		gomega.Expect(live.Refused).ToNot(gomega.ContainElement(RefusalAdmissionCapped),
			"it is not capped either — it is simply not this path's subject")

		down, ok := byName["Still Down"]
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(down.Refused).To(gomega.BeEmpty(),
			"the absent manager is still admitted, even at lower priority")
	})

	ginkgo.It("does not admit an absent topicless goal — that one is keepalive's", func() {
		// A topicless goal belongs to topicless-goal-keepalive.py. Admitting it here
		// would double-spawn it, so it stays refused.
		client := fakeVaultAPI{
			eligible: map[string][]VaultAPIRow{
				"goal": {{
					ID: "g1", Title: "Topicless Goal", Status: "in_progress",
					Vault: "v", SessionID: "s-topicless",
				}},
			},
			all: map[string][]VaultAPIRow{},
		}

		rows, err := source(client, &fakeFleetRegistry{}).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Refused).To(gomega.ContainElement(
			gomega.ContainSubstring(RefusalProvenanceUnrecorded)),
			"a topicless goal is not the admission path's subject")
	})
})

var _ = ginkgo.Describe("running presence", func() {
	ctx := context.Background()

	src := func(client VaultAPIClient) VaultAPIFlaggedRowsSource {
		return VaultAPIFlaggedRowsSource{
			Client:     client,
			Supervisor: nativeSupervisor{},
			Registry:   &fakeFleetRegistry{},
		}
	}

	ginkgo.DescribeTable("a task's presence comes from the projection's running_set",
		func(running, runningSet, wantSet bool) {
			row := taskRow("t1", "Alpha")
			row.Running = running
			row.RunningSet = runningSet
			client := fakeVaultAPI{
				eligible: map[string][]VaultAPIRow{"task": {row}},
			}
			rows, err := src(client).Rows(ctx)
			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(rows).To(gomega.HaveLen(1))
			gomega.Expect(rows[0].RunningSet).To(gomega.Equal(wantSet))
		},
		ginkgo.Entry("explicit false is present", false, true, true),
		ginkgo.Entry("explicit true is present", true, true, true),
		ginkgo.Entry("absent is not present", false, false, false),
	)

	// SC2: a goal's presence comes from the projection's `running_set`, so an
	// explicit `running: false` — a deliberate stand-down — is distinguishable from
	// a page with no `running` key. Before vault-api served the field, both
	// reported `RunningSet == false` and a stopped goal had to be held by a marker.
	ginkgo.It("a goal's presence comes from the projection's running_set", func() {
		client := fakeVaultAPI{
			eligible: map[string][]VaultAPIRow{"goal": {
				{ID: "g1", Title: "Stopped Goal", Status: "in_progress", Flag: true,
					Vault: "v", FlagSetBy: "operator", Running: false, RunningSet: true},
				{ID: "g2", Title: "Unmarked Goal", Status: "in_progress", Flag: true,
					Vault: "v", FlagSetBy: "operator"},
			}},
		}
		rows, err := src(client).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		byName := map[string]FlaggedRow{}
		for _, row := range rows {
			byName[row.Name] = row
		}
		gomega.Expect(byName["Stopped Goal"].RunningSet).To(gomega.BeTrue())
		gomega.Expect(byName["Stopped Goal"].Running).To(gomega.BeFalse())
		gomega.Expect(byName["Unmarked Goal"].RunningSet).To(gomega.BeFalse())
	})

	ginkgo.It("a topic's presence comes from the projection's running_set", func() {
		client := fakeVaultAPI{
			eligible: map[string][]VaultAPIRow{"topic": {
				{ID: "t1", Title: "Stopped Topic", Status: "in_progress", Flag: true,
					Vault: "v", FlagSetBy: "operator", Running: false, RunningSet: true},
				{ID: "t2", Title: "Unmarked Topic", Status: "in_progress", Flag: true,
					Vault: "v", FlagSetBy: "operator"},
			}},
		}
		rows, err := src(client).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		byName := map[string]FlaggedRow{}
		for _, row := range rows {
			byName[row.Name] = row
		}
		gomega.Expect(byName["Stopped Topic"].RunningSet).To(gomega.BeTrue())
		gomega.Expect(byName["Stopped Topic"].Running).To(gomega.BeFalse())
		gomega.Expect(byName["Unmarked Topic"].RunningSet).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("VaultAPIRow decodes the wire shape vault-api serves", func() {
	// The fakes above set struct fields directly, so a missing or renamed JSON tag
	// would pass every one of them and read as a zero value against the real API.
	// This decodes the exact JSON keys vault-api's TaskItem emits.
	ginkgo.It("decodes every typed TaskItem field the flagged-rows source reads", func() {
		const wire = `{
			"id": "task-1", "title": "Alpha", "path": "25 Tasks/Alpha.md",
			"status": "in_progress", "phase": "execution", "flag": true,
			"flag_set_by": "operator", "vault": "private-personal",
			"claude_session_id": "sid-1", "goals": ["[[Goal A]]"],
			"blocked_by": ["[[Blocker A]]"], "role": "agent", "mode": "headless",
			"cwd": "/tmp/work", "defer_date": "2026-12-19T00:00:00Z",
			"managed_by": "manager", "running": false, "running_set": true,
			"progress_hash": "abc123", "met": "1/2"
		}`
		var row VaultAPIRow
		gomega.Expect(json.Unmarshal([]byte(wire), &row)).To(gomega.Succeed())
		gomega.Expect(row.Role).To(gomega.Equal("agent"))
		gomega.Expect(row.Mode).To(gomega.Equal("headless"))
		gomega.Expect(row.FlagSetBy).To(gomega.Equal("operator"))
		gomega.Expect(row.Cwd).To(gomega.Equal("/tmp/work"))
		gomega.Expect(row.DeferDate).To(gomega.Equal("2026-12-19T00:00:00Z"))
		gomega.Expect(row.BlockedBy).To(gomega.Equal([]string{"[[Blocker A]]"}))
		gomega.Expect(row.ManagedBy).To(gomega.Equal("manager"))
		gomega.Expect(row.Goals).To(gomega.Equal([]string{"[[Goal A]]"}))
		gomega.Expect(row.Phase).To(gomega.Equal("execution"))
		gomega.Expect(row.RunningSet).To(gomega.BeTrue())
		gomega.Expect(row.Running).To(gomega.BeFalse())
		gomega.Expect(row.SessionID).To(gomega.Equal("sid-1"))
	})

	ginkgo.It("decodes the decision-park timestamps and blocked_by wire keys", func() {
		const wire = `{
			"id": "task-2", "title": "Parked", "path": "25 Tasks/Parked.md",
			"status": "in_progress", "claude_session_id": "sid-2",
			"approved_at": "2026-11-06T00:00:00Z",
			"reapproved_at": "2026-11-07T00:00:00Z",
			"completed_date": "2026-11-06T00:00:00Z",
			"blocked_by": ["[[Dep Done]]"]
		}`
		var row VaultAPIRow
		gomega.Expect(json.Unmarshal([]byte(wire), &row)).To(gomega.Succeed())
		gomega.Expect(row.ApprovedAt).To(gomega.Equal("2026-11-06T00:00:00Z"))
		gomega.Expect(row.ReapprovedAt).To(gomega.Equal("2026-11-07T00:00:00Z"))
		gomega.Expect(row.CompletedDate).To(gomega.Equal("2026-11-06T00:00:00Z"))
		gomega.Expect(row.BlockedBy).To(gomega.Equal([]string{"[[Dep Done]]"}))
	})
})

var _ = ginkgo.Describe("VaultAPIFlaggedRowsSource task log file", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() { ctx = context.Background() })

	source := func(client VaultAPIClient) VaultAPIFlaggedRowsSource {
		return VaultAPIFlaggedRowsSource{
			Client:     client,
			Supervisor: nativeSupervisor{},
		}
	}

	const (
		pageBody = "---\n---\n\n# Progress\n- 2026-12-29 — page entry\n"
		logOne   = "---\npage_type: log\n---\n\n- 2026-12-29 — log entry one\n"
		logTwo   = logOne + "- 2026-12-29 — log entry two\n"
	)

	ginkgo.It("reads the progress hash and tail from the log, so a log-only append moves them", func() {
		client := fakeVaultAPI{
			eligible:  map[string][]VaultAPIRow{"task": {taskRow("t1", "Alpha")}},
			pages:     map[string]VaultAPIPage{"t1": {Body: pageBody}},
			pageTexts: map[string]string{sweepgate.TaskLogPath("Alpha"): logOne},
		}
		before, err := source(client).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(before).To(gomega.HaveLen(1))
		gomega.Expect(before[0].ProgressHash).To(gomega.Equal(sweepgate.LogProgressHash(logOne)))
		gomega.Expect(before[0].ProgressHash).NotTo(gomega.Equal(sweepgate.ProgressHash(pageBody)))
		gomega.Expect(before[0].ProgressTail).To(gomega.Equal("- 2026-12-29 — log entry one"))

		client.pageTexts[sweepgate.TaskLogPath("Alpha")] = logTwo
		after, err := source(client).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(after[0].ProgressHash).NotTo(gomega.Equal(before[0].ProgressHash),
			"a log-only append must move the stall clock's signal")
		gomega.Expect(after[0].ProgressTail).To(gomega.Equal("- 2026-12-29 — log entry two"))
	})

	ginkgo.It("keeps the page's progress hash when the task has no log file", func() {
		client := fakeVaultAPI{
			eligible: map[string][]VaultAPIRow{"task": {taskRow("t1", "Alpha")}},
			pages:    map[string]VaultAPIPage{"t1": {Body: pageBody}},
		}
		rows, err := source(client).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].ProgressHash).To(gomega.Equal(sweepgate.ProgressHash(pageBody)))
	})

	ginkgo.It("stalls a log-backed row with no new log entry for 30 minutes, and a log-only append clears it", func() {
		dir := ginkgo.GinkgoT().TempDir()
		root := filepath.Join(dir, "sessions")
		gomega.Expect(os.MkdirAll(root, 0o700)).To(gomega.Succeed())
		tick := &FlaggedTick{CacheDir: dir, Sessions: NewSessionStore(root)}
		now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)

		client := fakeVaultAPI{
			eligible:  map[string][]VaultAPIRow{"task": {taskRow("t1", "Alpha")}},
			pages:     map[string]VaultAPIPage{"t1": {Body: pageBody}},
			pageTexts: map[string]string{sweepgate.TaskLogPath("Alpha"): logOne},
		}
		rows, err := source(client).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		row := rows[0]
		row.Phase = "execution"
		row.Met = "1/3"

		// The clock was first seen 40 minutes ago on this log hash: stalled now.
		tick.progressStallFor(ctx).Stalled(row.Key(), row.ProgressHash+"|"+row.Met, now.Add(-40*time.Minute))
		reason, held := tick.progressStalledHold(ctx, row, now, false, map[string]struct{}{})
		gomega.Expect(held).To(gomega.BeTrue(), "no new log entry for 30m must report progress-stalled")
		gomega.Expect(reason).To(gomega.Equal(reasonProgressStalled))

		// A log-only append moves the ProgressHash; the row is no longer stalled.
		client.pageTexts[sweepgate.TaskLogPath("Alpha")] = logTwo
		rows, err = source(client).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		moved := rows[0]
		moved.Phase = "execution"
		moved.Met = "1/3"
		gomega.Expect(moved.ProgressHash).NotTo(gomega.Equal(row.ProgressHash))
		_, held = tick.progressStalledHold(ctx, moved, now, false, map[string]struct{}{})
		gomega.Expect(held).To(gomega.BeFalse(), "a log-only append must clear the stall verdict")
	})
})
