// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package inbox_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/inbox"
)

func load[T any](path string) []T {
	raw, err := os.ReadFile(path)
	Expect(err).To(BeNil())
	var out []T
	Expect(json.Unmarshal(raw, &out)).To(BeNil())
	return out
}

var _ = Describe("inbox", func() {
	It("agrees with the Python on every names case", func() {
		cases := load[struct {
			Raw string   `json:"raw"`
			Out []string `json:"out"`
		}]("testdata/names.json")
		for _, c := range cases {
			Expect(inbox.Names(c.Raw)).To(Equal(c.Out), c.Raw)
		}
	})

	It("agrees with the Python on every why_it_matters case", func() {
		cases := load[struct {
			Label string `json:"label"`
			Body  string `json:"body"`
			Out   string `json:"out"`
		}]("testdata/why.json")
		for _, c := range cases {
			Expect(inbox.WhyItMatters(c.Body)).To(Equal(c.Out), c.Label)
		}
	})
})

var _ = Describe("Slug", func() {
	It("agrees with the Python on every case", func() {
		cases := load[struct {
			In  string `json:"in"`
			Out string `json:"out"`
		}]("testdata/slug.json")
		Expect(len(cases)).To(BeNumerically(">=", 8))
		distinct := map[string]bool{}
		for _, c := range cases {
			distinct[c.Out] = true
		}
		Expect(len(distinct)).To(BeNumerically(">=", 7), "the fixture must discriminate")
		for _, c := range cases {
			Expect(inbox.Slug(c.In)).To(Equal(c.Out), c.In)
		}
	})

	It("strips non-ASCII, matching the Python's [^a-z0-9] class", func() {
		// ⚠️ A slug is a JOIN KEY across three tools; a second spelling silently fails
		// to match the rows the others wrote.
		Expect(inbox.Slug("Ünïcode")).To(Equal("n-code"))
	})
})

var _ = Describe("Render", func() {
	It("is byte-identical to the Python's report", func() {
		want, err := os.ReadFile("testdata/render.txt")
		Expect(err).To(BeNil())
		got := inbox.Render([]inbox.Row{
			{Group: "Alpha", Title: "B task", Vault: "V", Why: "why b"},
			{Group: "Alpha", Title: "A task", Vault: "V", Why: "why a"},
			{Group: "Beta", Title: "C task", Vault: "W", Why: "why c"},
		}, []string{"skip one", "skip two"})
		Expect(got).To(Equal(string(want)))
	})

	It("orders groups by DESCENDING size, then by name", func() {
		// ⚠️ The biggest group is the one worth looking at first; a plain alphabetical
		// list buries it under one-row groups.
		got := inbox.Render([]inbox.Row{
			{Group: "Big", Title: "1"}, {Group: "Big", Title: "2"},
			{Group: "Small", Title: "3"},
		}, nil)
		Expect(strings.Index(got, "▸ Big")).To(BeNumerically("<", strings.Index(got, "▸ Small")))
	})

	It("says an empty inbox is empty and still reports nothing was written", func() {
		got := inbox.Render(nil, nil)
		Expect(got).To(ContainSubstring("Inbox empty"))
	})
})

var _ = Describe("LoadVaults", func() {
	It("parses the config and sorts by name", func() {
		out := `[{"name":"Zed","path":"/v/z","tasks_dir":"25 Tasks"},
		         {"name":"Alpha","path":"/v/a","tasks_dir":"24 Tasks","topics_dir":"23 Topics"}]`
		vaults, err := inbox.LoadVaults(func() (string, error) { return out, nil })
		Expect(err).To(BeNil())
		Expect(vaults).To(HaveLen(2))
		Expect(vaults[0].Name).To(Equal("Alpha"))
		Expect(vaults[0].HasTopics).To(BeTrue())
		Expect(vaults[1].HasTopics).To(BeFalse())
	})

	It("RAISES on a failed read, never returning an empty list", func() {
		// ⚠️ An empty slice and a failed config read render identically, and only one
		// of them is good news.
		_, err := inbox.LoadVaults(func() (string, error) {
			return "", errors.New("vault-cli config list failed")
		})
		Expect(err).NotTo(BeNil())

		_, err = inbox.LoadVaults(func() (string, error) { return "not json", nil })
		Expect(err).NotTo(BeNil())
	})

	It("skips a vault missing either half", func() {
		out := `[{"name":"A","path":"/v","tasks_dir":""},{"name":"B","path":"","tasks_dir":"25"}]`
		vaults, err := inbox.LoadVaults(func() (string, error) { return out, nil })
		Expect(err).To(BeNil())
		Expect(vaults).To(BeEmpty())
	})
})

var _ = Describe("Scan", func() {
	rows := []pkg.VaultAPIRow{
		{Vault: "V", Path: "25 Tasks/todo.md", Title: "todo", Phase: "todo"},
		{Vault: "V", Path: "25 Tasks/done.md", Title: "done", Phase: "execution"},
		{Vault: "V", Path: "25 Tasks/dead.md", Title: "dead", Phase: "todo", Status: "completed"},
		{Vault: "V", Path: "25 Tasks/recur.md", Title: "recur", Phase: "todo", Recurring: "weekly"},
		{Vault: "V", Path: "25 Tasks/topic.md", Title: "topic", Phase: "todo", Topics: []string{"[[My Topic]]"}},
	}
	deps := inbox.ScanDeps{
		Rows:  func(inbox.Vault) ([]pkg.VaultAPIRow, error) { return rows, nil },
		Body: func(_ inbox.Vault, row pkg.VaultAPIRow) (string, error) {
			if row.Title == "todo" {
				return "# Impact\n\nWhy it matters.\n", nil
			}
			return "Body\n", nil
		},
	}
	vaults := []inbox.Vault{{Name: "V", Path: "/v", TasksDir: "25 Tasks", HasTopics: true}}

	It("keeps only phase:todo rows and drops recurring ones", func() {
		got, skipped := inbox.Scan(context.Background(), vaults, "", true, deps)
		titles := []string{}
		for _, row := range got {
			titles = append(titles, row.Title)
		}
		Expect(titles).To(ConsistOf("todo", "topic"),
			"done is execution, dead is completed, recur is a cadence")
		Expect(skipped).To(BeEmpty())
	})

	It("keeps every row when inboxOnly is false — ready's input is the COMPLEMENT", func() {
		got, _ := inbox.Scan(context.Background(), vaults, "", false, deps)
		Expect(len(got)).To(BeNumerically(">=", 5),
			"a resolver scoped to phase:todo would resolve the set ready must reject")
	})

	It("scans a vault from vault-api rows even when no local tasks directory exists", func() {
		vaults := []inbox.Vault{{Name: "V", Path: "/nonexistent", TasksDir: "25 Tasks", HasTopics: true}}
		got, skipped := inbox.Scan(context.Background(), vaults, "", true, deps)
		Expect(got).NotTo(BeEmpty(), "rows come from vault-api, not the local disk")
		Expect(skipped).To(BeEmpty())
	})

	It("REPORTS a row-list read error rather than reading it as an empty vault", func() {
		bad := deps
		bad.Rows = func(inbox.Vault) ([]pkg.VaultAPIRow, error) {
			return nil, errors.New("vault-api unavailable")
		}
		got, skipped := inbox.Scan(context.Background(), vaults, "", true, bad)
		Expect(got).To(BeEmpty())
		Expect(skipped).To(HaveLen(1))
		Expect(skipped[0]).To(ContainSubstring("vault-api unavailable"))
	})

	It("groups a row by its topic when the vault has topics", func() {
		got, _ := inbox.Scan(context.Background(), vaults, "", true, deps)
		groups := map[string]string{}
		for _, row := range got {
			groups[row.Title] = row.Group
		}
		Expect(groups["topic"]).To(Equal("My Topic"))
		Expect(groups["todo"]).To(Equal("V"), "no topic falls back to the vault name")
	})

	It("skips a todo row the typed row's flag admits", func() {
		flagged := inbox.ScanDeps{
				Rows: func(inbox.Vault) ([]pkg.VaultAPIRow, error) {
				return []pkg.VaultAPIRow{{
					Vault: "V", Path: "25 Tasks/flagged.md", Title: "flagged",
					Phase: "todo", Flag: true, FlagSetBy: "operator",
				}}, nil
			},
			Body: deps.Body,
		}
		got, _ := inbox.Scan(context.Background(), vaults, "", true, flagged)
		Expect(got).To(BeEmpty(), "an operator-flagged todo row is approved, not inbox work")
	})

	It("reports a body read error as a skipped row, not a kept one", func() {
		bad := deps
		bad.Body = func(inbox.Vault, pkg.VaultAPIRow) (string, error) {
			return "", errors.New("page unavailable")
		}
		got, skipped := inbox.Scan(context.Background(), vaults, "", true, bad)
		for _, row := range got {
			Expect(row.Title).NotTo(BeElementOf("todo", "topic"))
		}
		Expect(skipped).To(ContainElement(ContainSubstring("page unavailable")))
	})

	It("answers an empty Why when Body is nil", func() {
		noBody := deps
		noBody.Body = nil
		got, _ := inbox.Scan(context.Background(), vaults, "", true, noBody)
		Expect(got).NotTo(BeEmpty())
		for _, row := range got {
			Expect(row.Why).To(BeEmpty())
		}
	})

	It("keeps the blockers of a legacy scalar blocked_by row", func() {
		scalar := inbox.ScanDeps{
				Rows: func(inbox.Vault) ([]pkg.VaultAPIRow, error) {
				return []pkg.VaultAPIRow{{
					Vault: "V", Path: "25 Tasks/blocked.md", Title: "blocked",
					Phase: "todo", BlockedByScalar: true, BlockedByRaw: "[[Blocker Task]]",
				}}, nil
			},
			Body: deps.Body,
		}
		got, _ := inbox.Scan(context.Background(), vaults, "", true, scalar)
		Expect(got).To(HaveLen(1))
		Expect(got[0].BlockedBy).To(Equal([]string{"Blocker Task"}))
	})

	It("keeps only rows directly inside the vault's tasks folder", func() {
		scoped := inbox.ScanDeps{
				Rows: func(inbox.Vault) ([]pkg.VaultAPIRow, error) {
				return []pkg.VaultAPIRow{
					{Vault: "V", Path: "25 Tasks/in.md", Title: "in", Phase: "todo"},
					{Vault: "V", Path: "50 Notes/elsewhere.md", Title: "elsewhere", Phase: "todo"},
					{Vault: "V", Path: "25 Tasks/nested/deep.md", Title: "deep", Phase: "todo"},
				}, nil
			},
			Body: deps.Body,
		}
		got, _ := inbox.Scan(context.Background(), vaults, "", true, scoped)
		Expect(got).To(HaveLen(1))
		Expect(got[0].Title).To(Equal("in"))
	})

	It("reports a cancelled context as a skipped vault", func() {
		cancelled, cancel := context.WithCancel(context.Background())
		cancel()
		got, skipped := inbox.Scan(cancelled, vaults, "", true, deps)
		Expect(got).To(BeEmpty())
		Expect(skipped).To(ContainElement(ContainSubstring("scan cancelled")))
	})

	It("reports a nil row reader as a skipped vault", func() {
		noRows := deps
		noRows.Rows = nil
		got, skipped := inbox.Scan(context.Background(), vaults, "", true, noRows)
		Expect(got).To(BeEmpty())
		Expect(skipped).To(ContainElement(ContainSubstring("no row reader")))
	})

	It("never calls Body when inboxOnly is false", func() {
		called := false
		noBody := deps
		noBody.Body = func(inbox.Vault, pkg.VaultAPIRow) (string, error) {
			called = true
			return "", nil
		}
		_, _ = inbox.Scan(context.Background(), vaults, "", false, noBody)
		Expect(called).To(BeFalse(), "--locate renders no impact line")
	})
})

var _ = Describe("Main", func() {
	deps := func(out, errOut *bytes.Buffer, rows []inbox.ScannedRow, skipped []string) inbox.MainDeps {
		return inbox.MainDeps{
			Stdout: out, Stderr: errOut,
			LoadVaults: func() ([]inbox.Vault, error) {
				return []inbox.Vault{{Name: "V", Path: "/v", TasksDir: "25"}}, nil
			},
			Scan: func(context.Context, []inbox.Vault, string, bool) ([]inbox.ScannedRow, []string) {
				return rows, skipped
			},
		}
	}

	It("returns 2 when the config cannot be read", func() {
		var out, errOut bytes.Buffer
		d := deps(&out, &errOut, nil, nil)
		d.LoadVaults = func() ([]inbox.Vault, error) { return nil, errors.New("no config") }
		Expect(inbox.Main(nil, d)).To(Equal(2))
	})

	It("returns 3 for a name not found, and CAVEATS when vaults were skipped", func() {
		var out, errOut bytes.Buffer
		code := inbox.Main([]string{"--locate", "Ghost"},
			deps(&out, &errOut, nil, []string{"W (no 25/)"}))
		Expect(code).To(Equal(3))
		Expect(errOut.String()).To(ContainSubstring("could not be read"),
			"a short list must never read as a complete one")
	})

	It("returns 4 for a name in more than one vault", func() {
		var out, errOut bytes.Buffer
		rows := []inbox.ScannedRow{
			{Title: "Dup", Vault: "A"}, {Title: "Dup", Vault: "B"},
		}
		Expect(inbox.Main([]string{"--locate", "Dup"}, deps(&out, &errOut, rows, nil))).
			To(Equal(4), "ambiguous is not the same answer as not-found")
		Expect(errOut.String()).To(ContainSubstring("pass --vault"))
	})

	It("prints the one owning vault", func() {
		var out, errOut bytes.Buffer
		rows := []inbox.ScannedRow{{Title: "One", Vault: "A"}}
		Expect(inbox.Main([]string{"--locate", "One"}, deps(&out, &errOut, rows, nil))).
			To(Equal(0))
		Expect(out.String()).To(Equal("A\n"))
	})
})

var _ = Describe("the clause-7 view", func() {
	rows := []inbox.ScannedRow{
		{Group: "G", Title: "Scored", Vault: "V", Why: "w1"},
		{Group: "G", Title: "Unscored", Vault: "V", Why: "w2"},
		{Group: "G", Title: "GoalRow", Vault: "V", Why: "w3", Goals: []string{"A Goal"}},
		{Group: "G", Title: "Blocker", Vault: "V", Why: "w4"},
		{Group: "G", Title: "Blocked", Vault: "V", Why: "w5", BlockedBy: []string{"Blocker"}},
	}
	scores := map[string]float64{"Scored": 7, "GoalRow": 2}

	It("orders goal-serving, then unblockers, then score", func() {
		ranked := inbox.Rank(rows, scores)
		order := []string{}
		for _, row := range ranked {
			order = append(order, row.Title)
		}
		Expect(order).To(Equal([]string{"GoalRow", "Blocker", "Scored", "Blocked", "Unscored"}),
			"a goal-serving row outranks an unblocker, which outranks the rest")
	})

	It("is byte-identical to the Python's ranked render", func() {
		raw, err := os.ReadFile("testdata/ranked.json")
		Expect(err).To(BeNil())
		var fixture struct {
			Order  []string `json:"order"`
			Render string   `json:"render"`
		}
		Expect(json.Unmarshal(raw, &fixture)).To(BeNil())
		got := inbox.RenderRanked(inbox.Rank(rows, scores), 3, "subject: X",
			[]string{"skip"}, scores)
		Expect(got).To(Equal(fixture.Render))
	})

	It("renders a score with its decimal, matching the Python", func() {
		got := inbox.RenderRanked(rows[2:3], 3, "x", nil, scores)
		Expect(got).To(ContainSubstring("2.0/10"), "not a bare 2/10")
	})

	It("RAISES when clause (7) carries no cap", func() {
		_, err := inbox.Clause7Cap(func() (string, error) { return "no cap here", nil })
		Expect(err).NotTo(BeNil(), "a silent default cap would diverge from the runbook")
	})
})

var _ = Describe("SessionSubject and LiveSlugs", func() {
	It("reads the manager record's subject, or empty", func() {
		read := func(sid string) (map[string]any, bool) {
			return map[string]any{"subject": "Fleet Manager"}, true
		}
		Expect(inbox.SessionSubject("s1", read)).To(Equal("Fleet Manager"))
		Expect(inbox.SessionSubject("", read)).To(BeEmpty())
		Expect(inbox.SessionSubject("s1", func(string) (map[string]any, bool) {
			return nil, false
		})).To(BeEmpty())
	})

	It("counts WORKING and IDLE as live owners, not only OK", func() {
		// ⚠️ Counting only OK would hand a live manager's rows to the residual bucket
		// and report them as unowned.
		liveness := func(slug string) (map[string]any, bool) {
			states := map[string]string{"a": "OK", "b": "WORKING", "c": "IDLE", "d": "STALLED"}
			state, ok := states[slug]
			return map[string]any{"state": state}, ok
		}
		live := inbox.LiveSlugs([]string{"a", "b", "c", "d"}, liveness)
		Expect(live).To(HaveKey("a"))
		Expect(live).To(HaveKey("b"))
		Expect(live).To(HaveKey("c"))
		Expect(live).NotTo(HaveKey("d"), "a stalled loop is not a live owner")
	})
})

var _ = Describe("Main's clause-7 branch", func() {
	It("renders the scoped, ranked view by default", func() {
		var out, errOut bytes.Buffer
		d := inbox.MainDeps{
			Stdout: &out, Stderr: &errOut,
			LoadVaults: func() ([]inbox.Vault, error) {
				return []inbox.Vault{{Name: "V", Path: "/v", TasksDir: "25"}}, nil
			},
			Scan: func(context.Context, []inbox.Vault, string, bool) ([]inbox.ScannedRow, []string) {
				return []inbox.ScannedRow{{Group: "G", Title: "T", Vault: "V", Why: "w"}}, nil
			},
			Clause7Cap:     func() (int, error) { return 5, nil },
			SessionSubject: func(string) string { return "Fleet Manager" },
			LiveSlugs:      func(bool) map[string]bool { return map[string]bool{} },
			CachedScores:   func() map[string]float64 { return map[string]float64{} },
		}
		Expect(inbox.Main(nil, d)).To(Equal(0))
		Expect(out.String()).To(ContainSubstring("subject: Fleet Manager"),
			"the default view is the clause-7 scoped one, not the plain Render")
		Expect(out.String()).To(ContainSubstring("clause (7) order"))
	})

	It("returns 2 when clause (7) carries no cap", func() {
		var out, errOut bytes.Buffer
		d := inbox.MainDeps{
			Stdout: &out, Stderr: &errOut,
			LoadVaults: func() ([]inbox.Vault, error) {
				return []inbox.Vault{{Name: "V", Path: "/v", TasksDir: "25"}}, nil
			},
			Scan: func(context.Context, []inbox.Vault, string, bool) ([]inbox.ScannedRow, []string) { return nil, nil },
			Clause7Cap: func() (int, error) {
				return 0, errors.New("no cap found in clause (7)")
			},
		}
		Expect(inbox.Main(nil, d)).To(Equal(2),
			"a missing cap is a config failure, not a silent default")
	})

	It("caps --json rows to the cap and includes scope and score", func() {
		var out, errOut bytes.Buffer
		d := inbox.MainDeps{
			Stdout: &out, Stderr: &errOut,
			LoadVaults: func() ([]inbox.Vault, error) {
				return []inbox.Vault{{Name: "V", Path: "/v", TasksDir: "25"}}, nil
			},
			Scan: func(context.Context, []inbox.Vault, string, bool) ([]inbox.ScannedRow, []string) {
				return []inbox.ScannedRow{
					{Group: "G", Title: "A", Vault: "V", Why: "w"},
					{Group: "G", Title: "B", Vault: "V", Why: "w"},
				}, nil
			},
			Clause7Cap:     func() (int, error) { return 1, nil },
			SessionSubject: func(string) string { return "" },
			LiveSlugs:      func(bool) map[string]bool { return map[string]bool{} },
			CachedScores:   func() map[string]float64 { return map[string]float64{"A": 8} },
		}
		Expect(inbox.Main([]string{"--json"}, d)).To(Equal(0))
		var doc map[string]any
		Expect(json.Unmarshal(out.Bytes(), &doc)).To(BeNil())
		Expect(doc["scope"]).To(Equal("residual"))
		Expect(doc["cap"]).To(Equal(float64(1)))
		rows, ok := doc["rows"].([]any)
		Expect(ok).To(BeTrue())
		Expect(rows).To(HaveLen(1))
		row := rows[0].(map[string]any)
		Expect(row["score"]).To(Equal(float64(8)))
	})

})
