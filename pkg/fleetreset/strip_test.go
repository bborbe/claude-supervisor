// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreset_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/fleetreset"
)

// fakeLister is the vault-api seam: one vault's task rows, or an error.
type fakeLister struct {
	rows  map[string][]pkg.VaultAPIRow
	err   error
	calls []string
}

func (f *fakeLister) ListVault(_ context.Context, kind, vault string) ([]pkg.VaultAPIRow, error) {
	f.calls = append(f.calls, kind+":"+vault)
	if f.err != nil {
		return nil, f.err
	}
	return f.rows[vault], nil
}

var _ = Describe("fleet-reset strip path", func() {
	var vaults []fleetreset.VaultRef

	BeforeEach(func() {
		vaults = []fleetreset.VaultRef{{Name: "private-personal", Dir: "/tasks"}}
	})

	deadState := func(dead map[string]bool) *fleetreset.LinkState {
		return &fleetreset.LinkState{
			Verdict: func(string) fleetreset.Verdict { return fleetreset.VerdictAbsent },
			Alive:   func(sid string) bool { return !dead[sid] },
		}
	}

	It("strips only when EVERY id the row carries is dead", func() {
		// ⚠️ The metrics block can name a DIFFERENT, live session; gating on
		// claude_session_id alone would unlink a resumable task.
		row := fleetreset.TaskRow{SessionID: "a", MetricsSessionIDs: []string{"b"}}
		bothDead := deadState(map[string]bool{"a": true, "b": true})
		bothDead.Snapshot([]string{"a", "b"})
		Expect(fleetreset.Strippable(row, bothDead)).To(BeTrue())

		oneLive := deadState(map[string]bool{"a": true, "b": false})
		oneLive.Snapshot([]string{"a", "b"})
		Expect(fleetreset.Strippable(row, oneLive)).To(BeFalse(),
			"alive if ANY id in the set is alive")
	})

	It("keeps a row that carries no id at all", func() {
		state := deadState(map[string]bool{})
		Expect(fleetreset.Strippable(fleetreset.TaskRow{Status: "next"}, state)).To(BeFalse())
	})

	It("collects ids only from linked, non-terminal tasks", func() {
		client := &fakeLister{rows: map[string][]pkg.VaultAPIRow{
			"private-personal": {
				{Title: "live", Path: "25 Tasks/live.md", Status: "next", SessionID: "a"},
				{Title: "done", Path: "25 Tasks/done.md", Status: "completed", SessionID: "b"},
				{Title: "plain", Path: "25 Tasks/plain.md", Status: "next"},
				{Title: "metrics-only", Path: "25 Tasks/metrics-only.md", Status: "in_progress", MetricsSessions: []string{"c"}},
			},
		}}
		ids, err := fleetreset.AllSessionIDs(context.Background(), client, vaults)
		Expect(err).To(BeNil())
		Expect(ids).To(Equal([]string{"a", "c"}),
			"a terminal task's link is history, not a resume target")
	})

	It("fails closed when vault-api is unavailable instead of answering empty", func() {
		client := &fakeLister{err: pkg.ErrVaultAPIUnavailable}
		rows, err := fleetreset.ScanTasks(context.Background(), client, vaults)
		Expect(err).NotTo(BeNil(), "an outage is an error, never an empty list")
		Expect(rows).To(BeNil())

		ids, err := fleetreset.AllSessionIDs(context.Background(), client, vaults)
		Expect(err).NotTo(BeNil())
		Expect(ids).To(BeNil())
	})

	It("reads the client's answer, not the on-disk page", func() {
		// The disk page claims a link; the client's row does not. The client wins.
		dir := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(dir, "page.md"),
			[]byte("---\nstatus: next\nclaude_session_id: disk-session\n---\nbody\n"), 0o644)).To(Succeed())
		client := &fakeLister{rows: map[string][]pkg.VaultAPIRow{
			"private-personal": {{Title: "page", Path: "25 Tasks/page.md", Status: "next"}},
		}}
		rows, err := fleetreset.ScanTasks(context.Background(), client,
			[]fleetreset.VaultRef{{Name: "private-personal", Dir: dir}})
		Expect(err).To(BeNil())
		Expect(rows).To(HaveLen(1))
		Expect(rows[0].HasLinks()).To(BeFalse(), "the client's answer wins over the disk page")
	})

	It("treats a zero-row vault as a valid empty list", func() {
		client := &fakeLister{rows: map[string][]pkg.VaultAPIRow{}}
		rows, err := fleetreset.ScanTasks(context.Background(), client, vaults)
		Expect(err).To(BeNil())
		Expect(rows).To(BeEmpty())
	})

	It("reads an absent field as the zero value", func() {
		client := &fakeLister{rows: map[string][]pkg.VaultAPIRow{
			"private-personal": {{Title: "bare"}},
		}}
		rows, err := fleetreset.ScanTasks(context.Background(), client, vaults)
		Expect(err).To(BeNil())
		Expect(rows).To(HaveLen(1))
		Expect(rows[0].Status).To(BeEmpty())
		Expect(rows[0].SessionID).To(BeEmpty())
		Expect(rows[0].MetricsSessionIDs).To(BeNil())
		Expect(rows[0].SessionIDs()).To(BeEmpty())
	})

	It("derives the task name from the page path", func() {
		client := &fakeLister{rows: map[string][]pkg.VaultAPIRow{
			"private-personal": {{Title: "ignored", Path: "25 Tasks/The Page.md", Status: "next", SessionID: "a"}},
		}}
		rows, err := fleetreset.ScanTasks(context.Background(), client, vaults)
		Expect(err).To(BeNil())
		Expect(rows[0].Name).To(Equal("The Page"))
	})

	It("leaves a terminal task untouched and reports what it would strip", func() {
		client := &fakeLister{rows: map[string][]pkg.VaultAPIRow{
			"private-personal": {
				{Title: "done", Path: "25 Tasks/done.md", Status: "completed", SessionID: "b"},
			},
		}}
		state := deadState(map[string]bool{"b": true})
		state.Snapshot([]string{"b"})
		var cleared []string
		clear := func(_ context.Context, vault, name, key string) error {
			cleared = append(cleared, vault+"/"+name+"/"+key)
			return nil
		}
		candidates, stripped, kept, err := fleetreset.StripTaskLinks(
			context.Background(), client, vaults, false, state, clear)
		Expect(err).To(BeNil())
		Expect(candidates).To(Equal(0), "a terminal task is not a candidate")
		Expect(stripped).To(Equal(0))
		Expect(kept).To(Equal(0))
		Expect(cleared).To(BeEmpty(), "a terminal task is left untouched")
	})

	It("strips a dead non-terminal task through vault-cli, and reports 0 stripped in a dry run", func() {
		client := &fakeLister{rows: map[string][]pkg.VaultAPIRow{
			"private-personal": {
				{Title: "live", Path: "25 Tasks/live.md", Status: "next", SessionID: "a", MetricsSessions: []string{"a"}},
			},
		}}
		state := deadState(map[string]bool{"a": true})
		state.Snapshot([]string{"a"})
		var cleared []string
		clear := func(_ context.Context, vault, name, key string) error {
			cleared = append(cleared, vault+"/"+name+"/"+key)
			return nil
		}
		candidates, stripped, kept, err := fleetreset.StripTaskLinks(
			context.Background(), client, vaults, true, state, clear)
		Expect(err).To(BeNil())
		Expect(candidates).To(Equal(1))
		Expect(stripped).To(Equal(0), "a dry run writes nothing")
		Expect(kept).To(Equal(0))
		Expect(cleared).To(BeEmpty())

		_, stripped, _, err = fleetreset.StripTaskLinks(
			context.Background(), client, vaults, false, state, clear)
		Expect(err).To(BeNil())
		Expect(stripped).To(Equal(1))
		Expect(cleared).To(Equal([]string{
			"private-personal/live/claude_session_id",
			"private-personal/live/metrics_sessions",
		}), "both link keys are cleared through vault-cli")
	})

	It("keeps a live non-terminal task and counts it as kept", func() {
		client := &fakeLister{rows: map[string][]pkg.VaultAPIRow{
			"private-personal": {
				{Title: "live", Path: "25 Tasks/live.md", Status: "next", SessionID: "a"},
			},
		}}
		state := deadState(map[string]bool{"a": false})
		state.Snapshot([]string{"a"})
		candidates, stripped, kept, err := fleetreset.StripTaskLinks(
			context.Background(), client, vaults, false, state,
			func(context.Context, string, string, string) error { return nil })
		Expect(err).To(BeNil())
		Expect(candidates).To(Equal(0))
		Expect(stripped).To(Equal(0))
		Expect(kept).To(Equal(1))
	})

	It("returns the write error instead of reporting a partial strip as success", func() {
		client := &fakeLister{rows: map[string][]pkg.VaultAPIRow{
			"private-personal": {
				{Title: "live", Path: "25 Tasks/live.md", Status: "next", SessionID: "a"},
			},
		}}
		state := deadState(map[string]bool{"a": true})
		state.Snapshot([]string{"a"})
		_, _, _, err := fleetreset.StripTaskLinks(
			context.Background(), client, vaults, false, state,
			func(context.Context, string, string, string) error { return errors.New("clear failed") })
		Expect(err).NotTo(BeNil(), "a failed clear must surface, not read as complete")
	})

	It("refuses a strip with no writer wired", func() {
		client := &fakeLister{rows: map[string][]pkg.VaultAPIRow{
			"private-personal": {
				{Title: "live", Path: "25 Tasks/live.md", Status: "next", SessionID: "a"},
			},
		}}
		state := deadState(map[string]bool{"a": true})
		state.Snapshot([]string{"a"})
		_, _, _, err := fleetreset.StripTaskLinks(
			context.Background(), client, vaults, false, state, nil)
		Expect(errors.Is(err, fleetreset.ErrNoTaskWriter)).To(BeTrue())
	})

	It("refuses to write a row whose vault could not be resolved", func() {
		client := &fakeLister{rows: map[string][]pkg.VaultAPIRow{
			"": {{Title: "live", Path: "25 Tasks/live.md", Status: "next", SessionID: "a"}},
		}}
		state := deadState(map[string]bool{"a": true})
		state.Snapshot([]string{"a"})
		_, _, _, err := fleetreset.StripTaskLinks(
			context.Background(), client, []fleetreset.VaultRef{{Name: "", Dir: "/tasks"}},
			false, state, func(context.Context, string, string, string) error { return nil })
		Expect(err).NotTo(BeNil(), "a bare --vault would write the default vault")
	})
})
