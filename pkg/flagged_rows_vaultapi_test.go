// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"fmt"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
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

func (f fakeVaultAPI) Page(_ context.Context, _, id string) (VaultAPIPage, error) {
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

func taskPage(fields map[string]any) VaultAPIPage {
	return VaultAPIPage{Frontmatter: fields}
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
			eligible: map[string][]VaultAPIRow{"task": {taskRow("t1", "Alpha")}},
			pages: map[string]VaultAPIPage{
				"t1": taskPage(map[string]any{"role": "agent", "flag_set_by": "operator"}),
			},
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
				taskRow("t1", "Alpha"),
				taskRow("t2", "Broken"),
				taskRow("t3", "Gamma"),
			}},
			pages: map[string]VaultAPIPage{
				"t1": taskPage(map[string]any{"role": "agent", "flag_set_by": "operator"}),
				"t3": taskPage(map[string]any{"role": "agent", "flag_set_by": "operator"}),
			},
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
			eligible: map[string][]VaultAPIRow{"task": {taskRow("t1", "Alpha")}},
			pages: map[string]VaultAPIPage{
				"t1": taskPage(map[string]any{"flag_set_by": "agent"}),
			},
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
			eligible: map[string][]VaultAPIRow{"task": {taskRow("t1", "Alpha")}},
			pages: map[string]VaultAPIPage{
				"t1": taskPage(map[string]any{"flag_set_by": "unknown"}),
			},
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
			eligible: map[string][]VaultAPIRow{"task": {taskRow("t1", "Alpha")}},
			pages: map[string]VaultAPIPage{
				"t1": taskPage(map[string]any{"flag_set_by": "operator"}),
			},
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

	ginkgo.It("carries a goal's stand-down marker from the list projection", func() {
		// A goal's stop lives on the list projection (vault-api serves Stopped and
		// StopDate on GoalItem), not the record endpoint. Before this the row carried
		// Stopped=false for every goal, so a stood-down goal manager was resumed on
		// ABSENT — the reasonStopped branch was starved of input.
		stopAt := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
		client := fakeVaultAPI{
			eligible: map[string][]VaultAPIRow{
				"goal": {{ID: "g1", Title: "Stopped Goal", Status: "in_progress", Flag: true,
					Vault: "v", FlagSetBy: "operator", Stopped: true, StopDate: &stopAt}},
			},
		}

		rows, err := source(client, nil).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Stopped).To(gomega.BeTrue())
		gomega.Expect(rows[0].StopDate).NotTo(gomega.BeNil())
		gomega.Expect(rows[0].StopDate.UTC().Format(time.RFC3339)).
			To(gomega.Equal("2026-11-29T12:00:00Z"))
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
				"task": {{ID: "t1", Title: "Blocked", Status: "in_progress", Flag: true, Vault: "v"}},
			},
			all: map[string][]VaultAPIRow{
				"task": {{ID: "t2", Title: "Done Already", Status: "completed", Vault: "v"}},
			},
			pages: map[string]VaultAPIPage{
				"t1": taskPage(map[string]any{
					"flag_set_by": "operator",
					"blocked_by":  []any{"[[Done Already]]"},
				}),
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
		parent := VaultAPIRow{
			ID: "g-parent", Title: "Deferred Parent Goal", Status: "in_progress",
			Flag: true, Vault: "private-personal", FlagSetBy: "operator",
			DeferDate: "2026-12-20T02:00:00+01:00",
		}
		client := fakeVaultAPI{
			eligible: map[string][]VaultAPIRow{"task": {child}},
			all:      map[string][]VaultAPIRow{"goal": {parent}},
			pages: map[string]VaultAPIPage{
				"t-child": taskPage(map[string]any{
					"role": "agent", "flag_set_by": "operator", "phase": "execution",
				}),
			},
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
		parent := VaultAPIRow{
			ID: "g-parent", Title: "Past-Dated Goal", Status: "in_progress",
			Flag: true, Vault: "private-personal", FlagSetBy: "operator",
			DeferDate: "2026-12-01T02:00:00+01:00",
		}
		client := fakeVaultAPI{
			eligible: map[string][]VaultAPIRow{"task": {child}},
			all:      map[string][]VaultAPIRow{"goal": {parent}},
			pages: map[string]VaultAPIPage{
				"t-child": taskPage(map[string]any{
					"role": "agent", "flag_set_by": "operator", "phase": "execution",
				}),
			},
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
			eligible: map[string][]VaultAPIRow{"task": {taskRow("t1", "Later")}},
			pages: map[string]VaultAPIPage{
				"t1": taskPage(map[string]any{"defer_date": "2999-01-01"}),
			},
		}

		rows, err := source(client, nil).Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Deferred).To(gomega.BeTrue())
		gomega.Expect(rows[0].DeadPark).To(gomega.BeFalse())
	})

	ginkgo.It("names an expired defer_date as a dead park, still openable", func() {
		client := fakeVaultAPI{
			eligible: map[string][]VaultAPIRow{"task": {taskRow("t1", "Overdue")}},
			pages: map[string]VaultAPIPage{
				"t1": taskPage(map[string]any{"defer_date": "2020-01-01"}),
			},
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

var _ = ginkgo.Describe("SC4 probe: crash versus deliberate close", func() {
	// The probe runs THROUGH the source adapter, not the resolver alone: it builds
	// two goal rows from the vault-api payload and lets the adapter populate the
	// stand-down marker. The test never sets Stopped on a row after construction —
	// that is the whole point, because the defect was the adapter leaving it false
	// for every goal.
	ginkgo.It("leaves a deliberately stopped manager and resumes a crashed one", func() {
		ctx := context.Background()
		stopAt := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
		client := fakeVaultAPI{
			eligible: map[string][]VaultAPIRow{
				"goal": {
					{
						ID: "g-retired", Title: "Retired Goal", Status: "in_progress",
						Vault: "v", SessionID: "s-retired", Flag: true, FlagSetBy: "operator",
						Stopped: true, StopDate: &stopAt, Priority: 1,
					},
					{
						ID: "g-crashed", Title: "Crashed Goal", Status: "in_progress",
						Vault: "v", SessionID: "s-crashed", Priority: 1,
					},
				},
			},
			all: map[string][]VaultAPIRow{
				"topic": {{
					ID: "p1", Title: "A Topic", Vault: "v",
					Goals: []string{"[[Retired Goal]]", "[[Crashed Goal]]"},
				}},
			},
		}
		src := VaultAPIFlaggedRowsSource{
			Client:     client,
			Supervisor: nativeSupervisor{},
			Registry: &fakeFleetRegistry{entries: []RegistryEntry{
				{SessionID: "topic-mgr", Name: "A Topic", PID: 1},
			}},
		}

		rows, err := src.Rows(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		byName := map[string]FlaggedRow{}
		for _, row := range rows {
			byName[row.Name] = row
		}
		retired, ok := byName["Retired Goal"]
		gomega.Expect(ok).To(gomega.BeTrue())
		crashed, ok := byName["Crashed Goal"]
		gomega.Expect(ok).To(gomega.BeTrue())

		// The adapter itself populated the marker from the payload.
		gomega.Expect(retired.Stopped).To(gomega.BeTrue(),
			"the adapter must read a goal's stand-down from the list projection")
		gomega.Expect(retired.StopDate).ToNot(gomega.BeNil())
		gomega.Expect(crashed.Stopped).To(gomega.BeFalse())

		// verdictWord projects `decision`'s three-way outcome onto the criterion's
		// vocabulary. The distinction that matters is leave vs refuse: on the
		// pre-fix tree the crashed row is refused, which is the broken state this
		// task exists to remove.
		verdictWord := func(row FlaggedRow) string {
			_, refused, skipped := decision(row, nil, livenessAbsent, time.Now(), false, false, false, nil, nil)
			switch {
			case refused:
				return "refuse"
			case skipped:
				return "leave"
			default:
				return "resume"
			}
		}

		stoppedVerdict := verdictWord(retired)
		absentVerdict := verdictWord(crashed)
		ginkgo.GinkgoWriter.Println("verdict(stopped)=" + stoppedVerdict +
			" verdict(absent)=" + absentVerdict)

		gomega.Expect(stoppedVerdict).To(gomega.Equal("leave"),
			"a deliberate stand-down is left alone, never reopened")
		gomega.Expect(absentVerdict).To(gomega.Equal("resume"),
			"a crashed manager with a recorded session is resumed")
	})
})

var _ = ginkgo.Describe("populates the stand-down marker from the record frontmatter", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() { ctx = context.Background() })

	source := func(client VaultAPIClient, registry SessionRegistry) VaultAPIFlaggedRowsSource {
		return VaultAPIFlaggedRowsSource{
			Client:     client,
			Supervisor: nativeSupervisor{},
			Registry:   registry,
		}
	}

	// stamp renders a parsed instant the way the tick will see it: a nil stamp
	// (absent or unparseable) prints as the empty string, never a zero time.Time.
	stamp := func(at *time.Time) string {
		if at == nil {
			return ""
		}
		return at.Format(time.RFC3339Nano)
	}

	ginkgo.DescribeTable("reads the marker and both instants from the task page",
		func(frontmatter map[string]any, expected string) {
			client := fakeVaultAPI{
				eligible: map[string][]VaultAPIRow{"task": {taskRow("t1", "Alpha")}},
				pages:    map[string]VaultAPIPage{"t1": taskPage(frontmatter)},
			}

			rows, err := source(client, nil).Rows(ctx)
			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(rows).To(gomega.HaveLen(1))

			line := fmt.Sprintf(
				"stopped=%t stop_date=%s flag_set_at=%s",
				rows[0].Stopped, stamp(rows[0].StopDate), stamp(rows[0].FlagSetAt),
			)
			ginkgo.GinkgoWriter.Println(line)
			gomega.Expect(line).To(gomega.Equal(expected))
		},
		ginkgo.Entry("all three keys, quoted forms",
			map[string]any{
				"flag_set_by": "operator",
				"stopped":     "true",
				"stop_date":   "2026-11-24T18:05:33+01:00",
				"flag_set_at": "2026-11-24T19:36:58.408271+01:00",
			},
			"stopped=true stop_date=2026-11-24T18:05:33+01:00 flag_set_at=2026-11-24T19:36:58.408271+01:00",
		),
		ginkgo.Entry("unquoted YAML bool",
			map[string]any{
				"flag_set_by": "operator",
				"stopped":     true,
				"stop_date":   "2026-11-24T18:05:33+01:00",
				"flag_set_at": "2026-11-24T19:36:58.408271+01:00",
			},
			"stopped=true stop_date=2026-11-24T18:05:33+01:00 flag_set_at=2026-11-24T19:36:58.408271+01:00",
		),
		ginkgo.Entry("none",
			map[string]any{"flag_set_by": "operator"},
			"stopped=false stop_date= flag_set_at=",
		),
		ginkgo.Entry("unparseable stop_date",
			map[string]any{
				"flag_set_by": "operator",
				"stopped":     "true",
				"stop_date":   "not-a-date",
				"flag_set_at": "2026-11-24T19:36:58.408271+01:00",
			},
			"stopped=true stop_date= flag_set_at=2026-11-24T19:36:58.408271+01:00",
		),
		ginkgo.Entry("unparseable flag_set_at",
			map[string]any{
				"flag_set_by": "operator",
				"stopped":     "true",
				"stop_date":   "2026-11-24T18:05:33+01:00",
				"flag_set_at": "not-a-time",
			},
			"stopped=true stop_date=2026-11-24T18:05:33+01:00 flag_set_at=",
		),
	)
})
