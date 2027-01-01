// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package nextfocus_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/nextfocus"
)

const (
	rankWeek    = "2026-W43"
	rankMonth   = "2026-10"
	rankQuarter = "2026-Q4"
	rankYear    = "2026"
	rankDay     = "2026-10-21"
)

const rankWeekly = `# Fixture week

# Tasks

### 1. Weekly first item

**Task:** [[Weekly Task]]

**Priority:** 🔴 HIGH

### 2. Weekly second item

**Task:** [[Todo Task]]
`

const rankMonthly = `# Plan for this month

## Must / Should / Could

**Must**
1. **Monthly item** — [[Monthly Goal]]

**Should**
2. **Monthly second** — [[Monthly Goal]]
`

const rankQuarterly = `# Plan for this quarter

**🚀 Q4 Objectives (projects):**

1. **[[Quarterly Objective]]** (P1, theme [[Some Theme]]) — text

**🔁 Standing commitments:**
- 👨‍👩‍👧 **Family** — [[Some Theme]]
`

const rankYearly = `# Plan for 2026

## 2026 Targets

### 💰 Financial (70%)

- reach [[Yearly Topic]]

### 💪 Health (10%)

- run [[Yearly Topic]]
`

const rankWeeklyDeferred = `# Fixture week

# Tasks

### 1. Weekly first item

**Task:** [[Weekly Task]]

# Explicitly Deferred

- **A single link** ([[Deferred One]]) — parked.
- **No link at all** — prose only, and it must not swallow the bullet after it.
- **📧 [[Deferred Two]] · 📊 [[Deferred Three]]** — both parked.
- **[[Deferred Goal]]** — a blocked goal is deferred by the same section.

---
# Planning Notes

- **[[After The Section]]** — a note, not a deferral.
`

const rankWeeklyDeferredRule = `# Fixture week

# Explicitly Deferred

- **Parked** ([[Deferred One]]) — parked.

---

- **[[After The Rule]]** — after the rule, and no heading between.
`

func rankTask(name string, opts ...func([]string) []string) string {
	lines := []string{"---", "status: in_progress", "phase: planning", "priority: 2"}
	if len(opts) > 0 {
		lines = opts[0](lines)
	}
	lines = append(lines, "---", "", "# "+name, "")
	return strings.Join(lines, "\n")
}

func withTaskFields(extra ...string) func([]string) []string {
	return func(lines []string) []string { return append(lines, extra...) }
}

type rankFixture struct {
	root  string
	vault string
}

func isDirectory(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func newRankFixture() *rankFixture {
	root, err := os.MkdirTemp("", "nextfocus-rank-*")
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(func() { _ = os.RemoveAll(root) })
	fixture := &rankFixture{root: root, vault: filepath.Join(root, "vault")}
	Expect(os.MkdirAll(fixture.vault, 0o755)).To(Succeed())
	fixture.makeVault()
	return fixture
}

func (f *rankFixture) write(rel, text string) string {
	path := filepath.Join(f.vault, rel)
	Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(Succeed())
	Expect(os.WriteFile(path, []byte(text), 0o644)).To(Succeed())
	return path
}

func (f *rankFixture) makeVault() {
	f.write("60 Periodic Notes/Weekly/"+rankWeek+".md", rankWeekly)
	f.write("60 Periodic Notes/Monthly/"+rankMonth+".md", rankMonthly)
	f.write("60 Periodic Notes/Quarterly/"+rankQuarter+".md", rankQuarterly)
	f.write("60 Periodic Notes/Yearly/"+rankYear+".md", rankYearly)
	f.write("25 Tasks/Weekly Task.md", rankTask("Weekly Task"))
	f.write("25 Tasks/Todo Task.md", rankTask("Todo Task", withTaskFields("phase: todo", "priority: 3")))
	f.write("25 Tasks/Due Task.md", rankTask("Due Task", withTaskFields(`defer_date: "`+rankDay+`"`)))
	f.write("24 Goals/Monthly Goal.md", rankTask("Monthly Goal", withTaskFields("status: in_progress")))
	f.write("22 Objectives/Quarterly Objective.md", rankTask("Quarterly Objective"))
	f.write("23 Topics/Yearly Topic.md", rankTask("Yearly Topic", withTaskFields("status: in_progress")))
}

func (f *rankFixture) addP1(count int) {
	for i := 0; i < count; i++ {
		name := "Unplanned P1 " + string(rune('0'+i))
		f.write("25 Tasks/"+name+".md", rankTask(name, withTaskFields("priority: 1")))
	}
}

func (f *rankFixture) addAlerts(body string) string {
	return f.write(".claude/scripts/prometheus-alerts.sh", body)
}

func (f *rankFixture) runRaw(args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	rc := nextfocus.RankMain(args, nextfocus.MainDeps{
		Stdout: &stdout, Stderr: &stderr, IsDir: isDirectory,
		VaultAPI: &fixtureVaultAPI{vault: f.vault},
	})
	return rc, stdout.String(), stderr.String()
}

func (f *rankFixture) defaultArgs(extra ...string) []string {
	args := make([]string, 0, 11+len(extra))
	args = append(args,
		"--vault", f.vault, "--tasks-dir", "25 Tasks", "--now", rankDay,
		"--json", "--live", "3", "--target", "30",
	)
	return append(args, extra...)
}

func (f *rankFixture) run(extra ...string) nextfocus.RankResult {
	rc, stdout, stderr := f.runRaw(f.defaultArgs(extra...)...)
	Expect(rc).To(Equal(0), stderr)
	var result nextfocus.RankResult
	Expect(json.Unmarshal([]byte(stdout), &result)).To(Succeed(), stdout)
	return result
}

func (f *rankFixture) runMap(extra ...string) map[string]any {
	rc, stdout, stderr := f.runRaw(f.defaultArgs(extra...)...)
	Expect(rc).To(Equal(0), stderr)
	var result map[string]any
	Expect(json.Unmarshal([]byte(stdout), &result)).To(Succeed(), stdout)
	return result
}

func candidateNames(rows []nextfocus.RankCandidate) []string {
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		names = append(names, row.Name)
	}
	return names
}

var _ = Describe("the next-focus ranking port", func() {
	Describe("ranking", func() {
		It("orders the four tiers after due-today", func() {
			f := newRankFixture()
			result := f.run()
			Expect(candidateNames(result.Candidates)).To(Equal([]string{
				"Due Task", "Weekly Task", "Todo Task", "Monthly Goal", "Quarterly Objective",
			}), "due-today, then weekly, monthly, quarterly — in that order")
		})

		It("ranks yearly last, and still ranks it when it is all there is", func() {
			f := newRankFixture()
			for _, period := range []struct{ dir, key string }{
				{"Weekly", rankWeek}, {"Monthly", rankMonth}, {"Quarterly", rankQuarter},
			} {
				f.write("60 Periodic Notes/"+period.dir+"/"+period.key+".md", "# Empty plan\n")
			}
			f.write("25 Tasks/Due Task.md", rankTask("Due Task", withTaskFields("status: completed")))
			Expect(candidateNames(f.run().Candidates)).To(Equal([]string{"Yearly Topic"}))
		})

		It("cites the numbered heading line of the weekly plan", func() {
			f := newRankFixture()
			result := f.run()
			var weekly nextfocus.RankCandidate
			for _, row := range result.Candidates {
				if row.Name == "Weekly Task" {
					weekly = row
				}
			}
			Expect(weekly.Source.Period).To(Equal("weekly"))
			text, err := os.ReadFile(filepath.Join(f.vault, "60 Periodic Notes/Weekly/"+rankWeek+".md"))
			Expect(err).To(BeNil())
			lines := strings.Split(string(text), "\n")
			Expect(strings.HasPrefix(lines[weekly.Source.Line-1], "### 1. ")).To(BeTrue(),
				"line %d is %q", weekly.Source.Line, lines[weekly.Source.Line-1])
		})

		It("resolves every plan citation to its heading line", func() {
			f := newRankFixture()
			for _, row := range f.run().Candidates {
				if row.Source.Period == "due-today" {
					continue
				}
				text, err := os.ReadFile(row.Source.File)
				Expect(err).To(BeNil())
				lines := strings.Split(string(text), "\n")
				line := strings.TrimLeft(lines[row.Source.Line-1], " \t")
				Expect(strings.HasPrefix(line, "#") || strings.HasPrefix(line, "1.") ||
					strings.HasPrefix(line, "2.") || strings.HasPrefix(line, "**")).To(BeTrue(),
					"%s: line %d is %q", row.Name, row.Source.Line, line)
			}
		})
	})

	Describe("the approval boundary", func() {
		It("gives a phase: todo row no action key at all", func() {
			f := newRankFixture()
			raw := f.runMap()
			candidates := raw["candidates"].([]any)
			var todo map[string]any
			for _, entry := range candidates {
				row := entry.(map[string]any)
				if row["name"] == "Todo Task" {
					todo = row
				}
			}
			Expect(todo).NotTo(BeNil())
			Expect(todo["needs_approval"]).To(BeTrue())
			Expect(todo).NotTo(HaveKey("action"), "a phase: todo row must carry no action key")
			encoded, err := json.Marshal(todo)
			Expect(err).To(BeNil())
			Expect(string(encoded)).NotTo(ContainSubstring("/supervisor:open"))
		})

		It("gives a non-todo row its open action", func() {
			f := newRankFixture()
			var weekly nextfocus.RankCandidate
			for _, row := range f.run().Candidates {
				if row.Name == "Weekly Task" {
					weekly = row
				}
			}
			Expect(weekly.NeedsApproval).To(BeFalse())
			Expect(weekly.Action).To(ContainSubstring("/supervisor:open"))
		})
	})

	Describe("proposals", func() {
		It("auto-adds a plan-absent priority-1 task to the weekly plan and never ranks it as a candidate", func() {
			f := newRankFixture()
			f.addP1(1)
			result := f.run()
			Expect(candidateNames(result.Candidates)).NotTo(ContainElement("Unplanned P1 0"))
			Expect(candidateNames(result.Added)).To(ContainElement("Unplanned P1 0"))
			Expect(candidateNames(result.Proposed)).NotTo(ContainElement("Unplanned P1 0"))
			weekly, err := os.ReadFile(filepath.Join(f.vault, "60 Periodic Notes", "Weekly", rankWeek+".md"))
			Expect(err).NotTo(HaveOccurred())
			Expect(string(weekly)).To(ContainSubstring("### 3. 📌 Unplanned P1 0"))
			Expect(string(weekly)).To(ContainSubstring("**Task:** [[Unplanned P1 0]]"))
		})

		It("auto-adds every plan-absent priority-1 task with distinct keys and no card", func() {
			f := newRankFixture()
			f.addP1(4)
			result := f.run()
			Expect(result.Added).To(HaveLen(4))
			Expect(result.Proposed).To(BeEmpty())
			Expect(result.ProposedOverflow).To(BeEmpty())
			keys := map[string]bool{}
			for _, row := range result.Added {
				keys[row.CardKey] = true
			}
			Expect(keys).To(HaveLen(4))
		})

		It("auto-adds an on-disk priority-1 page when --tasks-dir is an absolute path", func() {
			f := newRankFixture()
			for _, name := range []string{
				"ORB GBPJPY Weekly Review (W54)",
				"ORB DE40 W54 Sunday Review and Extend Closing to W55",
			} {
				f.write("25 Tasks/"+name+".md", rankTask(name,
					withTaskFields("priority: 1", `defer_date: "2027-01-09"`)))
			}
			absTasks := filepath.Join(f.vault, "25 Tasks")
			rc, stdout, stderr := f.runRaw("--vault", f.vault, "--tasks-dir", absTasks,
				"--now", rankDay, "--json", "--live", "3", "--target", "30")
			Expect(rc).To(Equal(0), stderr)
			var result nextfocus.RankResult
			Expect(json.Unmarshal([]byte(stdout), &result)).To(Succeed(), stdout)
			Expect(candidateNames(result.Added)).To(ConsistOf(
				"ORB GBPJPY Weekly Review (W54)",
				"ORB DE40 W54 Sunday Review and Extend Closing to W55",
			))
			Expect(candidateNames(result.Proposed)).To(BeEmpty())
			for _, note := range result.Notes {
				Expect(note).NotTo(ContainSubstring("no page for"))
			}
			weekly, err := os.ReadFile(filepath.Join(f.vault, "60 Periodic Notes", "Weekly", rankWeek+".md"))
			Expect(err).NotTo(HaveOccurred())
			Expect(string(weekly)).To(ContainSubstring("**Task:** [[ORB GBPJPY Weekly Review (W54)]]"))
			Expect(string(weekly)).To(ContainSubstring(
				"**Task:** [[ORB DE40 W54 Sunday Review and Extend Closing to W55]]"))
		})

		It("keeps a failed auto-add out of proposed[] and prints only a note, while alert and blocked-goal proposals keep their cards", func() {
			f := newRankFixture()
			f.addAlerts("#!/bin/bash\necho 'total active alerts: 1'\n" +
				"echo 'KafkaLagHigh - consumer group is 5000 behind'\n")
			f.write("24 Goals/Blocked Goal.md", rankTask("Blocked Goal",
				withTaskFields("status: hold", "blocked_by: Some Bug Task")))
			api := &extraRowsVaultAPI{
				fixtureVaultAPI: &fixtureVaultAPI{vault: f.vault},
				extra: map[string][]pkg.VaultAPIRow{
					"task": {{
						Title: "Ghost P1", Path: "25 Tasks/Ghost P1.md",
						Status: "in_progress", Phase: "planning", Priority: 1,
					}},
				},
			}
			var stdout, stderr bytes.Buffer
			rc := nextfocus.RankMain(f.defaultArgs(), nextfocus.MainDeps{
				Stdout: &stdout, Stderr: &stderr, IsDir: isDirectory, VaultAPI: api,
			})
			Expect(rc).To(Equal(0), stderr.String())
			var result nextfocus.RankResult
			Expect(json.Unmarshal(stdout.Bytes(), &result)).To(Succeed(), stdout.String())
			Expect(candidateNames(result.Added)).NotTo(ContainElement("Ghost P1"))
			Expect(candidateNames(result.Proposed)).NotTo(ContainElement("Ghost P1"))
			Expect(candidateNames(result.Proposed)).To(ContainElement(
				"KafkaLagHigh - consumer group is 5000 behind"))
			Expect(candidateNames(result.Proposed)).To(ContainElement("Blocked Goal"))
			Expect(result.Render).NotTo(ContainSubstring("  - Ghost P1 —"))
			found := false
			for _, note := range result.Notes {
				if strings.Contains(note, "auto-add Ghost P1") && strings.Contains(note, "no page for") {
					found = true
					Expect(result.Render).To(ContainSubstring("  note: " + note))
				}
			}
			Expect(found).To(BeTrue(), "notes: %v", result.Notes)
		})

		It("keeps a card key stable across runs", func() {
			f := newRankFixture()
			f.write("24 Goals/Blocked Goal.md", rankTask("Blocked Goal",
				withTaskFields("status: hold", "blocked_by: Some Bug Task")))
			Expect(f.run().Proposed[0].CardKey).To(Equal(f.run().Proposed[0].CardKey))
		})

		It("keeps card keys distinct for names that slug alike", func() {
			f := newRankFixture()
			f.write("25 Tasks/A B.md", rankTask("A B", withTaskFields("priority: 1")))
			f.write("25 Tasks/A-B.md", rankTask("A-B", withTaskFields("priority: 1")))
			keys := map[string]string{}
			for _, row := range f.run().Added {
				keys[row.Name] = row.CardKey
			}
			Expect(keys).To(HaveKey("A B"))
			Expect(keys).To(HaveKey("A-B"))
			Expect(keys["A B"]).NotTo(Equal(keys["A-B"]))
		})

		It("proposes a goal blocked on a bug and not a bare hold", func() {
			f := newRankFixture()
			f.write("24 Goals/Blocked Goal.md", rankTask("Blocked Goal",
				withTaskFields("status: hold", "blocked_by: Some Bug Task")))
			f.write("24 Goals/Parked Goal.md", rankTask("Parked Goal", withTaskFields("status: hold")))
			names := candidateNames(f.run().Proposed)
			Expect(names).To(ContainElement("Blocked Goal"))
			Expect(names).NotTo(ContainElement("Parked Goal"))
		})

		It("reads a block-style blocked_by", func() {
			f := newRankFixture()
			f.write("24 Goals/Blocked Goal.md",
				"---\nstatus: hold\nphase: planning\nblocked_by:\n  - Some Bug Task\n---\n\n# Blocked Goal\n")
			Expect(candidateNames(f.run().Proposed)).To(ContainElement("Blocked Goal"))
		})

		It("never proposes an explicitly deferred row, and still proposes rows after the section", func() {
			f := newRankFixture()
			f.write("60 Periodic Notes/Weekly/"+rankWeek+".md", rankWeeklyDeferred)
			for _, name := range []string{"Deferred One", "Deferred Two", "Deferred Three",
				"After The Section", "Unplanned P1 0"} {
				f.write("25 Tasks/"+name+".md", rankTask(name, withTaskFields("priority: 1")))
			}
			f.write("24 Goals/Deferred Goal.md", rankTask("Deferred Goal",
				withTaskFields("status: hold", "blocked_by: Some Bug Task")))
			result := f.run()
			proposed := candidateNames(result.Proposed)
			added := candidateNames(result.Added)
			Expect(added).NotTo(ContainElement("Deferred One"))
			Expect(added).NotTo(ContainElement("Deferred Two"))
			Expect(added).NotTo(ContainElement("Deferred Three"))
			Expect(proposed).NotTo(ContainElement("Deferred Goal"))
			Expect(added).To(ContainElement("Unplanned P1 0"))
			Expect(added).To(ContainElement("After The Section"))
		})

		It("names the deferred exclusion in the output with its count", func() {
			f := newRankFixture()
			f.write("60 Periodic Notes/Weekly/"+rankWeek+".md", rankWeeklyDeferred)
			for _, name := range []string{"Deferred One", "Deferred Two", "Deferred Three"} {
				f.write("25 Tasks/"+name+".md", rankTask(name, withTaskFields("priority: 1")))
			}
			result := f.run()
			named := []string{}
			for _, note := range result.Notes {
				if strings.Contains(note, "# Explicitly Deferred") {
					named = append(named, note)
				}
			}
			Expect(named).To(HaveLen(1))
			Expect(named[0]).To(ContainSubstring("— 3 name(s) excluded"))
			Expect(result.Render).To(ContainSubstring("note: " + named[0]))
		})

		It("reports zero names excluded when the section is present but empty", func() {
			f := newRankFixture()
			f.write("60 Periodic Notes/Weekly/"+rankWeek+".md",
				rankWeekly+"\n# Explicitly Deferred\n\n- **prose only** — no link.\n")
			result := f.run()
			named := []string{}
			for _, note := range result.Notes {
				if strings.Contains(note, "# Explicitly Deferred") {
					named = append(named, note)
				}
			}
			Expect(named).To(HaveLen(1))
			Expect(named[0]).To(ContainSubstring("— 0 name(s) excluded"))
		})

		It("ends the deferred section at its rule without a heading", func() {
			f := newRankFixture()
			f.write("60 Periodic Notes/Weekly/"+rankWeek+".md", rankWeeklyDeferredRule)
			f.write("25 Tasks/Deferred One.md", rankTask("Deferred One", withTaskFields("priority: 1")))
			f.write("25 Tasks/After The Rule.md", rankTask("After The Rule", withTaskFields("priority: 1")))
			result := f.run()
			Expect(candidateNames(result.Added)).NotTo(ContainElement("Deferred One"))
			Expect(candidateNames(result.Proposed)).NotTo(ContainElement("Deferred One"))
			// The rule note carries no `### N.` block, so After The Rule's auto-add is
			// refused and printed as a note — proof the deferred section ended at the rule.
			notes := strings.Join(result.Notes, "\n")
			Expect(notes).To(ContainSubstring("auto-add After The Rule"))
			Expect(notes).NotTo(ContainSubstring("Deferred One"))
		})

		It("resolves a deferred link regardless of filename case", func() {
			f := newRankFixture()
			f.write("60 Periodic Notes/Weekly/"+rankWeek+".md",
				rankWeekly+"\n# Explicitly Deferred\n\n- **[[deferred task]]** — link.\n")
			f.write("25 Tasks/Deferred Task.md", rankTask("Deferred Task", withTaskFields("priority: 1")))
			result := f.run()
			Expect(candidateNames(result.Added)).NotTo(ContainElement("Deferred Task"))
			Expect(candidateNames(result.Proposed)).NotTo(ContainElement("Deferred Task"))
			for _, note := range result.Notes {
				if strings.Contains(note, "# Explicitly Deferred") {
					Expect(note).To(ContainSubstring("— 1 name(s) excluded"))
				}
			}
		})

		It("says nothing about a deferred section when the note carries none", func() {
			f := newRankFixture()
			for _, note := range f.run().Notes {
				Expect(note).NotTo(ContainSubstring("Explicitly Deferred"))
			}
		})
	})

	Describe("the three-valued reads", func() {
		It("renders alerts unread on a non-zero exit and on unparseable output", func() {
			f := newRankFixture()
			f.addAlerts("#!/bin/bash\nexit 1\n")
			Expect(f.run().Alerts).To(Equal("unread"))
			f.addAlerts("#!/bin/bash\necho 'connection reset by peer'\n")
			Expect(f.run().Alerts).To(Equal("unread"))
		})

		It("renders alerts unavailable without the script and clear at zero", func() {
			f := newRankFixture()
			Expect(f.run().Alerts).To(Equal("unavailable"))
			f.addAlerts("#!/bin/bash\necho 'total active alerts: 0'\n")
			Expect(f.run().Alerts).To(Equal("clear"))
		})

		It("reads an alerts script outside the vault through --alerts-script", func() {
			f := newRankFixture()
			outside := filepath.Join(f.root, "alerts.sh")
			Expect(os.WriteFile(outside, []byte(
				"#!/bin/bash\necho 'total active alerts: 1'\necho 'KafkaLagHigh'\n"), 0o644)).To(Succeed())
			Expect(f.run("--alerts-script", outside).Alerts).To(Equal("firing"))
		})

		It("renders a non-UTF-8 plan as unread, not a crash", func() {
			f := newRankFixture()
			path := filepath.Join(f.vault, "60 Periodic Notes", "Weekly", rankWeek+".md")
			Expect(os.WriteFile(path, []byte{0xff, 0xfe, ' ', 'n', 'o', 't'}, 0o644)).To(Succeed())
			result := f.run()
			found := false
			for _, note := range result.Notes {
				if strings.Contains(note, "unreadable") {
					found = true
				}
			}
			Expect(found).To(BeTrue(), "expected an unreadable note, got %v", result.Notes)
		})

		It("treats an unreadable capacity as unknown, never zero", func() {
			f := newRankFixture()
			real := os.Getenv("CLAUDE_WRAPPER_BIN")
			Expect(real).NotTo(BeEmpty(), "CLAUDE_WRAPPER_BIN must be set by the test target")
			stub := filepath.Join(f.vault, "wrapper-stub")
			content := "#!/bin/sh\ncase \"$1\" in worker-sessions) exit 1;; esac\nexec \"" + real + "\" \"$@\"\n"
			Expect(os.WriteFile(stub, []byte(content), 0o755)).To(Succeed())
			Expect(os.Setenv("CLAUDE_WRAPPER_BIN", stub)).To(Succeed())
			DeferCleanup(func() { _ = os.Setenv("CLAUDE_WRAPPER_BIN", real) })
			rc, stdout, stderr := f.runRaw("--vault", f.vault, "--tasks-dir", "25 Tasks",
				"--now", rankDay, "--json", "--plugin", "/nonexistent")
			Expect(rc).To(Equal(0), stderr)
			var result nextfocus.RankResult
			Expect(json.Unmarshal([]byte(stdout), &result)).To(Succeed())
			Expect(result.Capacity.Live).To(BeNil())
			Expect(result.Capacity.Target).To(BeNil())
		})

		It("renders at-target as held, not empty", func() {
			f := newRankFixture()
			rc, stdout, stderr := f.runRaw("--vault", f.vault, "--tasks-dir", "25 Tasks",
				"--now", rankDay, "--live", "30", "--target", "30")
			Expect(rc).To(Equal(0), stderr)
			Expect(strings.Split(stdout, "\n")[0]).To(HavePrefix("Next focus: held — at target (30/30)"))
		})

		It("refuses a missing vault and a bad --now with exit 2", func() {
			f := newRankFixture()
			rc, _, stderr := f.runRaw("--vault", "/nonexistent-vault", "--tasks-dir", "25 Tasks",
				"--live", "1", "--target", "30")
			Expect(rc).To(Equal(2))
			Expect(stderr).To(ContainSubstring("REFUSED"))
			rc, _, stderr = f.runRaw("--vault", f.vault, "--tasks-dir", "25 Tasks",
				"--now", "not-a-date", "--live", "1", "--target", "30")
			Expect(rc).To(Equal(2))
			Expect(stderr).To(ContainSubstring("REFUSED"))
		})
	})

	Describe("regressions the review found", func() {
		It("ranks an overdue task and says so", func() {
			f := newRankFixture()
			f.write("25 Tasks/Overdue Task.md", rankTask("Overdue Task", withTaskFields(`due_date: "2026-10-19"`)))
			var row nextfocus.RankCandidate
			for _, candidate := range f.run().Candidates {
				if candidate.Name == "Overdue Task" {
					row = candidate
				}
			}
			Expect(row.Source.Period).To(Equal("due-today"))
			Expect(row.Why).To(ContainSubstring("overdue since 2026-10-19"))
		})

		It("parks a future defer_date and surfaces an arrived one", func() {
			f := newRankFixture()
			f.write("25 Tasks/Parked Task.md", rankTask("Parked Task",
				withTaskFields(`defer_date: "2027-01-01"`, `due_date: "2026-09-01"`)))
			f.write("25 Tasks/Resumed Task.md", rankTask("Resumed Task",
				withTaskFields(`defer_date: "2026-10-19"`, `due_date: "2027-05-01"`)))
			result := f.run()
			Expect(candidateNames(result.Candidates)).NotTo(ContainElement("Parked Task"))
			var resumed nextfocus.RankCandidate
			for _, candidate := range result.Candidates {
				if candidate.Name == "Resumed Task" {
					resumed = candidate
				}
			}
			Expect(resumed.Why).To(ContainSubstring("active since 2026-10-19"))
		})

		It("resolves a weekly link carrying a heading", func() {
			f := newRankFixture()
			f.write("60 Periodic Notes/Weekly/"+rankWeek+".md",
				strings.Replace(rankWeekly, "[[Weekly Task]]", "[[Weekly Task#Some Section]]", 1))
			Expect(candidateNames(f.run().Candidates)).To(ContainElement("Weekly Task"))
		})

		It("refuses a link escaping the board dirs", func() {
			f := newRankFixture()
			f.write("60 Periodic Notes/Weekly/"+rankWeek+".md",
				strings.Replace(rankWeekly, "[[Weekly Task]]", "[[../../etc/passwd]]", 1))
			result := f.run()
			Expect(candidateNames(result.Candidates)).NotTo(ContainElement("../../etc/passwd"))
			found := false
			for _, note := range result.Notes {
				if strings.Contains(note, "no page") {
					found = true
				}
			}
			Expect(found).To(BeTrue())
		})

		It("keeps a supplied --live when --target is absent", func() {
			f := newRankFixture()
			rc, stdout, stderr := f.runRaw("--vault", f.vault, "--tasks-dir", "25 Tasks",
				"--now", rankDay, "--json", "--plugin", "/nonexistent", "--live", "3")
			Expect(rc).To(Equal(0), stderr)
			var result nextfocus.RankResult
			Expect(json.Unmarshal([]byte(stdout), &result)).To(Succeed())
			Expect(result.Capacity.Live).NotTo(BeNil())
			Expect(*result.Capacity.Live).To(Equal(3))
		})

		It("renders target 0 as unlimited, not held", func() {
			f := newRankFixture()
			rc, stdout, stderr := f.runRaw("--vault", f.vault, "--tasks-dir", "25 Tasks",
				"--now", rankDay, "--live", "5", "--target", "0")
			Expect(rc).To(Equal(0), stderr)
			Expect(strings.Split(stdout, "\n")[0]).To(HavePrefix("Next focus (5/unlimited)"))
		})

		It("names an alert proposal after the alert, not the count line", func() {
			f := newRankFixture()
			f.addAlerts("#!/bin/bash\necho 'total active alerts: 2'\n" +
				"echo 'KafkaLagHigh - consumer group is 5000 behind'\n")
			result := f.run()
			Expect(result.Alerts).To(Equal("firing"))
			names := candidateNames(result.Proposed)
			Expect(names).To(ContainElement("KafkaLagHigh - consumer group is 5000 behind"))
			Expect(names).NotTo(ContainElement("total active alerts: 2"))
		})

		It("keeps a firing alert first and never capped out by P1 tasks", func() {
			f := newRankFixture()
			f.addP1(4)
			f.addAlerts("#!/bin/bash\necho 'total active alerts: 1'\n" +
				"echo 'KafkaLagHigh - consumer group is 5000 behind'\n")
			result := f.run()
			Expect(result.Alerts).To(Equal("firing"))
			Expect(result.Proposed).To(HaveLen(1))
			Expect(result.Proposed[0].Kind).To(Equal("alert"))
			Expect(candidateNames(result.Proposed)).To(ContainElement("KafkaLagHigh - consumer group is 5000 behind"))
			Expect(result.Added).To(HaveLen(4))
		})

		It("shell-quotes the proposal payload as one unexpanded word", func() {
			f := newRankFixture()
			hostile := `Evil " ; $(id) ` + "`whoami`" + ` Task`
			path := f.write("25 Tasks/"+hostile+".md", rankTask(hostile, withTaskFields("priority: 1")))
			var row nextfocus.RankCandidate
			for _, candidate := range f.run().Added {
				if candidate.Kind == "task" {
					row = candidate
				}
			}
			Expect(row.Name).To(Equal(hostile))
			Expect(row.Payload).To(Equal("'" + strings.ReplaceAll(
				hostile+" — priority: 1, in no current plan — "+path+":1", "'", `'"'"'`) + "'"))
		})

		It("renders the auto-added plan rows and keeps the alert proposal", func() {
			f := newRankFixture()
			f.addP1(4)
			f.addAlerts("#!/bin/bash\necho 'total active alerts: 1'\n" +
				"echo 'KafkaLagHigh - consumer group is 5000 behind'\n")
			rc, stdout, stderr := f.runRaw("--vault", f.vault, "--tasks-dir", "25 Tasks",
				"--now", rankDay, "--live", "3", "--target", "30")
			Expect(rc).To(Equal(0), stderr)
			Expect(stdout).To(ContainSubstring("Added to this week's plan:"))
			Expect(stdout).To(ContainSubstring("  - Unplanned P1 3 — priority: 1, in no current plan"))
			Expect(stdout).To(ContainSubstring("Proposed for this week's plan:"))
			Expect(stdout).To(ContainSubstring("KafkaLagHigh - consumer group is 5000 behind"))
			Expect(stdout).To(ContainSubstring("left for the next round (cap 5)"))
		})

		It("carries the same rendered block in --json as the render path prints", func() {
			f := newRankFixture()
			f.write("24 Goals/Blocked Goal.md", rankTask("Blocked Goal",
				withTaskFields("status: hold", "blocked_by: Some Bug Task")))
			result := f.run()
			rc, stdout, stderr := f.runRaw("--vault", f.vault, "--tasks-dir", "25 Tasks",
				"--now", rankDay, "--live", "3", "--target", "30")
			Expect(rc).To(Equal(0), stderr)
			Expect(strings.TrimSpace(result.Render)).To(Equal(strings.TrimSpace(stdout)))
		})
	})

	Describe("the operator flag is approval", func() {
		It("treats an operator-flagged todo row as actionable", func() {
			row := nextfocus.Candidate("T", "task", pkg.VaultAPIRow{
				Status: "in_progress", Phase: "todo", FlagYAML: true, FlagSetBy: "operator",
			}, nextfocus.RankSource{}, "why")
			Expect(row.NeedsApproval).To(BeFalse())
			Expect(row.Action).NotTo(BeEmpty())
		})

		It("keeps agent-set and quoted flags needing approval", func() {
			for _, row := range []pkg.VaultAPIRow{
				{Status: "in_progress", Phase: "todo", FlagYAML: true, FlagSetBy: "claude-1"},
				{Status: "in_progress", Phase: "todo", Flag: true, FlagSetBy: "operator"},
				{Status: "in_progress", Phase: "todo"},
			} {
				candidate := nextfocus.Candidate("T", "task", row, nextfocus.RankSource{}, "why")
				Expect(candidate.NeedsApproval).To(BeTrue(), "row %+v", row)
				Expect(candidate.Action).To(BeEmpty())
			}
		})
	})
})

type reservedFixture struct {
	*rankFixture
}

func newReservedFixture() *reservedFixture {
	root, err := os.MkdirTemp("", "nextfocus-reserved-*")
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(func() { _ = os.RemoveAll(root) })
	vault := filepath.Join(root, "vault")
	Expect(os.MkdirAll(vault, 0o755)).To(Succeed())
	return &reservedFixture{&rankFixture{root: root, vault: vault}}
}

func (f *reservedFixture) makePlan(taskNames ...string) {
	blocks := make([]string, 0, 4+4*len(taskNames))
	blocks = append(blocks, "# Fixture week", "", "# Tasks", "")
	for i, name := range taskNames {
		blocks = append(blocks, "### "+string(rune('1'+i))+". item "+string(rune('1'+i)),
			"", "**Task:** [["+name+"]]", "")
	}
	f.write("60 Periodic Notes/Weekly/"+rankWeek+".md", strings.Join(blocks, "\n"))
}

func (f *reservedFixture) objective(name, share string) {
	fm := "status: in_progress\npage_type: objective\n"
	if share != "" {
		fm += "stated_share: \"" + share + "\"\n"
	}
	f.write("22 Objectives/"+name+".md", "---\n"+fm+"---\n\n# "+name+"\n")
}

func (f *reservedFixture) goalLine(name, objective string) {
	f.write("24 Goals/"+name+".md",
		"---\nstatus: in_progress\nphase: execution\nobjective: '[["+objective+"]]'\n---\n\n# "+name+"\n")
}

func (f *reservedFixture) task(name, goal, priority, deferDate string) {
	lines := []string{"---", "status: in_progress", "phase: execution", "priority: " + priority}
	if goal != "" {
		lines = append(lines, "goals:\n    - '[["+goal+"]]'")
	}
	if deferDate != "" {
		lines = append(lines, `defer_date: "`+deferDate+`"`)
	}
	lines = append(lines, "---", "", "# "+name, "")
	f.write("25 Tasks/"+name+".md", strings.Join(lines, "\n"))
}

func (f *reservedFixture) lineage(perObjective map[string]int, population int) {
	payload, err := json.Marshal(map[string]any{
		"per_objective": perObjective, "population": population,
	})
	Expect(err).To(BeNil())
	f.write(".claude/scripts/task-lineage.py",
		"import json\nprint(json.dumps("+string(payload)+"))\n")
}

func (f *reservedFixture) buildTwoObjectives(aFinished, bFinished, population int) {
	f.makePlan("Task A", "Task B")
	f.objective("Obj A", "50.0%")
	f.objective("Obj B", "10.0%")
	f.goalLine("Goal A", "Obj A")
	f.goalLine("Goal B", "Obj B")
	f.task("Task A", "Goal A", "2", "")
	f.task("Task B", "Goal B", "2", "")
	f.lineage(map[string]int{"Obj A": aFinished, "Obj B": bFinished}, population)
}

var _ = Describe("the reserved slot and per-objective cap", func() {
	It("fills the reserved slot from the objective furthest below its share", func() {
		f := newReservedFixture()
		f.buildTwoObjectives(0, 5, 10)
		result := f.run()
		Expect(result.ReservedRow).NotTo(BeNil())
		Expect(*result.ReservedRow).To(Equal("Task A"))
		Expect(result.Candidates[0].Name).To(Equal("Task A"))
		Expect(result.Candidates[0].Reserved).To(BeTrue())
		Expect(result.ReservedSlot).NotTo(BeNil())
		Expect(result.ReservedSlot.Name).To(Equal("Obj A"))
	})

	It("moves the reserved row when the shares swap", func() {
		f := newReservedFixture()
		f.buildTwoObjectives(5, 0, 10)
		result := f.run()
		Expect(*result.ReservedRow).To(Equal("Task B"))
		Expect(result.Candidates[0].Name).To(Equal("Task B"))
		Expect(result.ReservedSlot.Name).To(Equal("Obj B"))
	})

	It("never lets a due-today row take the reserved slot", func() {
		f := newReservedFixture()
		f.buildTwoObjectives(0, 5, 10)
		f.task("Due A", "Goal A", "2", rankDay)
		f.makePlan("Task A", "Task B", "Due A")
		result := f.run()
		Expect(*result.ReservedRow).To(Equal("Task A"))
		Expect(result.Candidates[0].Name).To(Equal("Task A"))
		for _, row := range result.Candidates {
			if row.Name == "Due A" {
				Expect(row.Reserved).To(BeFalse())
			}
		}
	})

	It("reports no reserved slot when no objective states a share", func() {
		f := newReservedFixture()
		f.makePlan("Task A", "Task B")
		f.objective("Obj A", "")
		f.goalLine("Goal A", "Obj A")
		f.task("Task A", "Goal A", "2", "")
		f.lineage(map[string]int{"Obj A": 0}, 10)
		result := f.run()
		Expect(result.ReservedRow).To(BeNil())
		Expect(result.DeficitState).To(Equal("no-stated-shares"))
		Expect(candidateNames(result.Candidates)).To(Equal([]string{"Task A"}))
	})

	It("reports an unread lineage rather than an empty one", func() {
		f := newReservedFixture()
		f.buildTwoObjectives(0, 5, 10)
		Expect(os.Remove(filepath.Join(f.vault, ".claude/scripts/task-lineage.py"))).To(Succeed())
		result := f.run()
		Expect(result.ReservedRow).To(BeNil())
		Expect(result.DeficitState).To(Equal("unavailable"))
		Expect(result.Render).To(ContainSubstring("deficits: unavailable"))
	})

	It("withholds and names rows at the per-objective cap", func() {
		f := newReservedFixture()
		f.makePlan()
		f.objective("Obj A", "50.0%")
		for i := 0; i < 3; i++ {
			name := "Blocked Goal " + string(rune('0'+i))
			f.write("24 Goals/"+name+".md",
				"---\nstatus: hold\nphase: planning\nobjective: '[[Obj A]]'\nblocked_by: Some Bug Task\n---\n\n# "+name+"\n")
		}
		f.lineage(map[string]int{"Obj A": 0}, 10)
		result := f.run()
		Expect(candidateNames(result.Proposed)).To(Equal([]string{"Blocked Goal 0", "Blocked Goal 1"}))
		Expect(result.ProposedWithheld).To(Equal([]string{"Blocked Goal 2"}))
		Expect(result.Render).To(ContainSubstring("withheld at the per-objective cap (2)"))
	})

	It("never caps rows that trace to no objective", func() {
		f := newReservedFixture()
		f.makePlan()
		for i := 0; i < 3; i++ {
			name := "Free Goal " + string(rune('0'+i))
			f.write("24 Goals/"+name+".md",
				"---\nstatus: hold\nphase: planning\nblocked_by: Some Bug Task\n---\n\n# "+name+"\n")
		}
		f.lineage(map[string]int{}, 10)
		result := f.run()
		Expect(result.Proposed).To(HaveLen(3))
		Expect(result.ProposedWithheld).To(BeEmpty())
	})
})

var _ = Describe("the dismissal legacy fallback", func() {
	var root string
	var current, legacy string

	BeforeEach(func() {
		tmp, err := os.MkdirTemp("", "nextfocus-dismiss-*")
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = os.RemoveAll(tmp) })
		root = tmp
		home := filepath.Join(root, "home")
		xdg := filepath.Join(root, "xdg")
		current = filepath.Join(xdg, "claude-supervisor", "next-focus-dismissed")
		legacy = filepath.Join(home, ".claude", "state", "next-focus-dismissed")
		Expect(os.MkdirAll(current, 0o755)).To(Succeed())
		Expect(os.MkdirAll(legacy, 0o755)).To(Succeed())
		Expect(os.Setenv("HOME", home)).To(Succeed())
		Expect(os.Setenv("XDG_STATE_HOME", xdg)).To(Succeed())
		DeferCleanup(func() {
			_ = os.Unsetenv("HOME")
			_ = os.Unsetenv("XDG_STATE_HOME")
		})
	})

	writeDismissal := func(dir, key, name string) {
		raw, err := json.Marshal(map[string]string{"card_key": key, "name": name})
		Expect(err).NotTo(HaveOccurred())
		Expect(os.WriteFile(filepath.Join(dir, key+".json"), raw, 0o644)).To(Succeed())
	}

	It("reads the legacy directory when the current one has nothing", func() {
		writeDismissal(legacy, "next-focus:task:X", "X")
		records, notes := nextfocus.LoadDismissals("")
		Expect(records).To(HaveLen(1))
		Expect(records[0]["card_key"]).To(Equal("next-focus:task:X"))
		Expect(notes).To(BeEmpty())
	})

	It("lets the current record win over the legacy one", func() {
		writeDismissal(legacy, "next-focus:task:X", "Old X")
		writeDismissal(current, "next-focus:task:X", "New X")
		records, _ := nextfocus.LoadDismissals("")
		Expect(records).To(HaveLen(1))
		Expect(records[0]["name"]).To(Equal("New X"))
	})

	It("reads only the explicit directory when one is passed", func() {
		writeDismissal(legacy, "next-focus:task:X", "X")
		records, notes := nextfocus.LoadDismissals(current)
		Expect(records).To(BeEmpty())
		Expect(notes).To(BeEmpty())
	})
})

func goldenTask(name, phase, status, priority string, extra ...string) string {
	lines := make([]string, 0, 8+len(extra))
	lines = append(lines, "---", "status: "+status, "phase: "+phase, "priority: "+priority)
	lines = append(lines, extra...)
	lines = append(lines, "---", "", "# "+name, "")
	return strings.Join(lines, "\n")
}

func makeGoldenFixture(f *rankFixture) {
	f.write("60 Periodic Notes/Weekly/"+rankWeek+".md", rankWeeklyDeferred)
	f.write("60 Periodic Notes/Monthly/"+rankMonth+".md", rankMonthly)
	f.write("60 Periodic Notes/Quarterly/"+rankQuarter+".md", rankQuarterly)
	f.write("60 Periodic Notes/Yearly/"+rankYear+".md", rankYearly)
	f.write("25 Tasks/Weekly Task.md", goldenTask("Weekly Task", "planning", "in_progress", "2"))
	f.write("25 Tasks/Todo Task.md", goldenTask("Todo Task", "todo", "in_progress", "3"))
	f.write("25 Tasks/Due Task.md", goldenTask("Due Task", "planning", "in_progress", "2",
		`defer_date: "`+rankDay+`"`))
	f.write("25 Tasks/Overdue Task.md", goldenTask("Overdue Task", "planning", "in_progress", "2",
		`due_date: "2026-10-19"`))
	f.write("25 Tasks/Flagged Task.md", goldenTask("Flagged Task", "planning", "in_progress", "2",
		"flag: true", "flag_set_by: operator"))
	f.write("24 Goals/Monthly Goal.md", goldenTask("Monthly Goal", "planning", "in_progress", "2"))
	f.write("22 Objectives/Quarterly Objective.md", goldenTask("Quarterly Objective", "planning", "in_progress", "2"))
	f.write("23 Topics/Yearly Topic.md", goldenTask("Yearly Topic", "planning", "in_progress", "2"))
	for i := 0; i < 4; i++ {
		name := "Unplanned P1 " + string(rune('0'+i))
		f.write("25 Tasks/"+name+".md", goldenTask(name, "planning", "in_progress", "1"))
	}
	for _, name := range []string{"Deferred One", "Deferred Two", "Deferred Three", "After The Section"} {
		f.write("25 Tasks/"+name+".md", goldenTask(name, "planning", "in_progress", "1"))
	}
	f.write("24 Goals/Deferred Goal.md", goldenTask("Deferred Goal", "planning", "hold", "2",
		"blocked_by: Some Bug Task"))
	f.addAlerts("#!/bin/bash\necho 'total active alerts: 2'\n" +
		"echo 'KafkaLagHigh - consumer group is 5000 behind'\n")
}

var _ = Describe("the golden fixture captured from the Python reference", func() {
	It("reproduces render and proposed[] field-by-field", func() {
		raw, err := os.ReadFile(filepath.Join("testdata", "rank_golden.json"))
		Expect(err).To(BeNil())
		var golden struct {
			Result nextfocus.RankResult `json:"result"`
		}
		Expect(json.Unmarshal(raw, &golden)).To(Succeed())

		root, err := os.MkdirTemp("", "nextfocus-golden-*")
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = os.RemoveAll(root) })
		vault := filepath.Join(root, "vault")
		state := filepath.Join(root, "state")
		Expect(os.MkdirAll(vault, 0o755)).To(Succeed())
		Expect(os.MkdirAll(state, 0o755)).To(Succeed())
		fixture := &rankFixture{root: root, vault: vault}
		makeGoldenFixture(fixture)
		rc, stdout, stderr := fixture.runRaw("--vault", vault, "--tasks-dir", "25 Tasks",
			"--now", rankDay, "--live", "3", "--target", "30", "--state-dir", state, "--json")
		Expect(rc).To(Equal(0), stderr)
		var actual nextfocus.RankResult
		Expect(json.Unmarshal([]byte(stdout), &actual)).To(Succeed())
		// Paths carry the temp root; normalise both sides before comparing.
		normalise := func(value string) string { return strings.ReplaceAll(value, root, "<ROOT>") }
		Expect(normalise(actual.Render)).To(Equal(golden.Result.Render))

		Expect(actual.Proposed).To(HaveLen(len(golden.Result.Proposed)))
		for i, want := range golden.Result.Proposed {
			got := actual.Proposed[i]
			Expect(normalise(got.CardKey)).To(Equal(want.CardKey), "proposed[%d].card_key", i)
			Expect(normalise(got.Payload)).To(Equal(want.Payload), "proposed[%d].payload", i)
			Expect(got.Name).To(Equal(want.Name), "proposed[%d].name", i)
			Expect(got.Why).To(Equal(want.Why), "proposed[%d].why", i)
			Expect(got.Kind).To(Equal(want.Kind), "proposed[%d].kind", i)
			Expect(got.Source.Period).To(Equal(want.Source.Period))
			Expect(normalise(got.Source.File)).To(Equal(want.Source.File))
			Expect(got.Source.Line).To(Equal(want.Source.Line))
		}
		Expect(actual.Added).To(HaveLen(len(golden.Result.Added)))
		for i, want := range golden.Result.Added {
			got := actual.Added[i]
			Expect(normalise(got.CardKey)).To(Equal(want.CardKey), "added[%d].card_key", i)
			Expect(normalise(got.Payload)).To(Equal(want.Payload), "added[%d].payload", i)
			Expect(got.Name).To(Equal(want.Name), "added[%d].name", i)
			Expect(got.Why).To(Equal(want.Why), "added[%d].why", i)
			Expect(got.Kind).To(Equal(want.Kind), "added[%d].kind", i)
			Expect(normalise(got.Source.File)).To(Equal(want.Source.File))
			Expect(got.Source.Line).To(Equal(want.Source.Line))
		}
		Expect(actual.Candidates).To(HaveLen(len(golden.Result.Candidates)))
		for i, want := range golden.Result.Candidates {
			got := actual.Candidates[i]
			Expect(got.Name).To(Equal(want.Name), "candidates[%d].name", i)
			Expect(got.Rank).To(Equal(want.Rank), "candidates[%d].rank", i)
			Expect(got.Why).To(Equal(want.Why), "candidates[%d].why", i)
			Expect(got.Reserved).To(Equal(want.Reserved), "candidates[%d].reserved", i)
			Expect(got.NeedsApproval).To(Equal(want.NeedsApproval))
			Expect(got.Action).To(Equal(want.Action))
			Expect(normalise(got.Source.File)).To(Equal(want.Source.File))
			Expect(got.Source.Line).To(Equal(want.Source.Line))
		}
		Expect(actual.Overflow).To(Equal(golden.Result.Overflow))
		Expect(actual.ProposedOverflow).To(Equal(golden.Result.ProposedOverflow))
		Expect(actual.ProposedWithheld).To(Equal(golden.Result.ProposedWithheld))
		Expect(actual.Alerts).To(Equal(golden.Result.Alerts))
		Expect(actual.Capacity).To(Equal(golden.Result.Capacity))
		Expect(actual.Notes).To(Equal(golden.Result.Notes))
		Expect(actual.AsOf).To(Equal(golden.Result.AsOf))
		Expect(actual.ReservedRow).To(Equal(golden.Result.ReservedRow))
		Expect(actual.ReservedSlot).To(Equal(golden.Result.ReservedSlot))
	})
})

var _ = Describe("the port runs its own logic with no Python on PATH", func() {
	It("still produces the golden render and proposed[] with a failing python3 stub", func() {
		raw, err := os.ReadFile(filepath.Join("testdata", "rank_golden.json"))
		Expect(err).To(BeNil())
		var golden struct {
			Result nextfocus.RankResult `json:"result"`
		}
		Expect(json.Unmarshal(raw, &golden)).To(Succeed())

		root, err := os.MkdirTemp("", "nextfocus-stubpy-*")
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = os.RemoveAll(root) })
		vault := filepath.Join(root, "vault")
		state := filepath.Join(root, "state")
		stubDir := filepath.Join(root, "stub-bin")
		Expect(os.MkdirAll(vault, 0o755)).To(Succeed())
		Expect(os.MkdirAll(state, 0o755)).To(Succeed())
		Expect(os.MkdirAll(stubDir, 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(stubDir, "python3"),
			[]byte("#!/bin/sh\nexit 1\n"), 0o755)).To(Succeed())
		fixture := &rankFixture{root: root, vault: vault}
		makeGoldenFixture(fixture)

		originalPath := os.Getenv("PATH")
		Expect(os.Setenv("PATH", stubDir+":"+originalPath)).To(Succeed())
		DeferCleanup(func() { _ = os.Setenv("PATH", originalPath) })

		rc, stdout, stderr := fixture.runRaw("--vault", vault, "--tasks-dir", "25 Tasks",
			"--now", rankDay, "--live", "3", "--target", "30", "--state-dir", state, "--json")
		Expect(rc).To(Equal(0), stderr)
		var actual nextfocus.RankResult
		Expect(json.Unmarshal([]byte(stdout), &actual)).To(Succeed())
		normalise := func(value string) string { return strings.ReplaceAll(value, root, "<ROOT>") }
		Expect(normalise(actual.Render)).To(Equal(golden.Result.Render))
		Expect(actual.Proposed).To(HaveLen(len(golden.Result.Proposed)))
		for i, want := range golden.Result.Proposed {
			got := actual.Proposed[i]
			Expect(normalise(got.CardKey)).To(Equal(want.CardKey), "proposed[%d].card_key", i)
			Expect(normalise(got.Payload)).To(Equal(want.Payload), "proposed[%d].payload", i)
			Expect(got.Name).To(Equal(want.Name), "proposed[%d].name", i)
			Expect(got.Why).To(Equal(want.Why), "proposed[%d].why", i)
		}
		Expect(actual.Added).To(HaveLen(len(golden.Result.Added)))
		for i, want := range golden.Result.Added {
			got := actual.Added[i]
			Expect(got.Name).To(Equal(want.Name), "added[%d].name", i)
			Expect(got.Why).To(Equal(want.Why), "added[%d].why", i)
		}
	})
})

var _ = Describe("the gate modes", func() {
	It("emits period keys and plan paths for a day", func() {
		f := newRankFixture()
		rc, stdout, stderr := f.runRaw("--gate-plan-paths", "--vault", f.vault, "--now", rankDay)
		Expect(rc).To(Equal(0), stderr)
		var out struct {
			PeriodKeys map[string]string `json:"period_keys"`
			PlanPaths  map[string]string `json:"plan_paths"`
		}
		Expect(json.Unmarshal([]byte(stdout), &out)).To(Succeed())
		Expect(out.PeriodKeys).To(Equal(map[string]string{
			"weekly": rankWeek, "monthly": rankMonth, "quarterly": rankQuarter, "yearly": rankYear,
		}))
		Expect(out.PlanPaths["weekly"]).To(Equal(
			filepath.Join(f.vault, "60 Periodic Notes", "Weekly", rankWeek+".md")))
	})

	It("emits the alerts state and lines", func() {
		f := newRankFixture()
		f.addAlerts("#!/bin/bash\necho 'total active alerts: 1'\necho 'KafkaLagHigh'\n")
		rc, stdout, stderr := f.runRaw("--gate-alerts", "--vault", f.vault)
		Expect(rc).To(Equal(0), stderr)
		var out struct {
			State string   `json:"state"`
			Lines []string `json:"lines"`
		}
		Expect(json.Unmarshal([]byte(stdout), &out)).To(Succeed())
		Expect(out.State).To(Equal("firing"))
		Expect(out.Lines).To(Equal([]string{"KafkaLagHigh"}))
	})

	It("emits the capacity read, or unknown when it cannot resolve", func() {
		f := newRankFixture()
		real := os.Getenv("CLAUDE_WRAPPER_BIN")
		Expect(real).NotTo(BeEmpty())
		stub := filepath.Join(f.vault, "capacity-stub")
		Expect(os.WriteFile(stub, []byte(
			"#!/bin/sh\ncase \"$1\" in worker-sessions) echo 3;; worker-target) echo 30;; esac\n"), 0o755)).To(Succeed())
		Expect(os.Setenv("CLAUDE_WRAPPER_BIN", stub)).To(Succeed())
		DeferCleanup(func() { _ = os.Setenv("CLAUDE_WRAPPER_BIN", real) })
		rc, stdout, stderr := f.runRaw("--gate-capacity")
		Expect(rc).To(Equal(0), stderr)
		var out struct {
			Live   *int   `json:"live"`
			Target *int   `json:"target"`
			Source string `json:"source"`
		}
		Expect(json.Unmarshal([]byte(stdout), &out)).To(Succeed())
		Expect(out.Live).NotTo(BeNil())
		Expect(*out.Live).To(Equal(3))
		Expect(*out.Target).To(Equal(30))
		Expect(out.Source).To(Equal("scripts"))

		Expect(os.WriteFile(stub, []byte("#!/bin/sh\nexit 1\n"), 0o755)).To(Succeed())
		rc, stdout, stderr = f.runRaw("--gate-capacity")
		Expect(rc).To(Equal(0), stderr)
		var unknown struct {
			Live   *int   `json:"live"`
			Target *int   `json:"target"`
			Source string `json:"source"`
		}
		Expect(json.Unmarshal([]byte(stdout), &unknown)).To(Succeed())
		Expect(unknown.Live).To(BeNil())
		Expect(unknown.Target).To(BeNil())
		Expect(unknown.Source).To(Equal("unknown"))
	})
})
