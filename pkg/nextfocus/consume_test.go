// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package nextfocus_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/nextfocus"
)

// fixtureState reads the fixture vault's page status/phase off disk, standing in
// for the vault-api row projection in these tests.
func fixtureState(vaultPath, relPath string) (string, string) {
	raw, err := os.ReadFile(filepath.Join(vaultPath, filepath.FromSlash(relPath)))
	if err != nil {
		return "", ""
	}
	text := string(raw)
	if !strings.HasPrefix(text, "---") {
		return "", ""
	}
	end := strings.Index(text[3:], "\n---")
	if end < 0 {
		return "", ""
	}
	status, phase := "", ""
	for _, line := range strings.Split(text[3:3+end], "\n") {
		if strings.HasPrefix(line, "status:") {
			status = strings.Trim(strings.TrimSpace(strings.TrimPrefix(line, "status:")), `"'`)
		}
		if strings.HasPrefix(line, "phase:") {
			phase = strings.Trim(strings.TrimSpace(strings.TrimPrefix(line, "phase:")), `"'`)
		}
	}
	return status, phase
}

// fakeNextFocusVaultAPI answers the task projection the state lookup reads.
type fakeNextFocusVaultAPI struct {
	rows []pkg.VaultAPIRow
	err  error
}

func (f *fakeNextFocusVaultAPI) List(context.Context, string) ([]pkg.VaultAPIRow, error) {
	return nil, nil
}

func (f *fakeNextFocusVaultAPI) ListAll(context.Context, string) ([]pkg.VaultAPIRow, error) {
	return nil, nil
}

func (f *fakeNextFocusVaultAPI) ListFields(
	_ context.Context,
	kind string,
	_ []string,
) ([]pkg.VaultAPIRow, error) {
	if f.err != nil {
		return nil, f.err
	}
	if kind != "task" {
		return nil, nil
	}
	return f.rows, nil
}

func (f *fakeNextFocusVaultAPI) ListRunning(context.Context, string) ([]pkg.VaultAPIRow, error) {
	return nil, nil
}

func (f *fakeNextFocusVaultAPI) Page(
	context.Context,
	string,
	string,
	string,
) (pkg.VaultAPIPage, error) {
	return pkg.VaultAPIPage{}, nil
}

var _ = Describe("next-focus-answer consume", func() {
	var root, vault, tasks, dismissed, consumed string
	now := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)

	BeforeEach(func() {
		root = GinkgoT().TempDir()
		vault = filepath.Join(root, "vault")
		tasks = filepath.Join(vault, "25 Tasks")
		dismissed = filepath.Join(root, "dismissed")
		consumed = filepath.Join(root, "consumed")
		Expect(os.MkdirAll(filepath.Join(vault, "60 Periodic Notes", "Weekly"), 0o755)).To(Succeed())
		Expect(os.MkdirAll(tasks, 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(vault, "60 Periodic Notes", "Weekly", "2026-W46.md"),
			[]byte("---\npage_type: weekly\n---\n\n# Weekly\n\n## ✅ Picked (1)\n\n"+
				"| # | Item | Why it made the cut |\n| --- | --- | --- |\n"+
				"| 1 | 🔧 Something else | P1 |\n\n# Tasks\n\n"+
				"### 1. 🔧 Existing 1\n\n**Task:** [[Existing 1]]\n\n**What:** x.\n"), 0o644)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(tasks, "My Task.md"),
			[]byte("---\nstatus: next\nphase: planning\n---\n\nbody\n"), 0o644)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(tasks, "Other Task.md"),
			[]byte("---\nstatus: next\n---\n\nbody\n"), 0o644)).To(Succeed())
	})

	card := func(key, itemID, state, answeredAt, answer, payload string) nextfocus.HistoryItem {
		item := nextfocus.HistoryItem{
			ItemID: itemID, State: state, DedupKey: key, Payload: payload, AnsweredAt: answeredAt,
		}
		if answer != "" {
			item.Answer = &nextfocus.HistoryAnswer{Value: answer}
		}
		return item
	}

	weekly := func() string {
		raw, err := os.ReadFile(filepath.Join(vault, "60 Periodic Notes", "Weekly", "2026-W46.md"))
		Expect(err).To(BeNil())
		return string(raw)
	}

	It("adds a task to both weekly artifacts and is idempotent by name", func() {
		items := []nextfocus.HistoryItem{
			card("next-focus:testvault:task:my-task-abcdef12", strings.Repeat("a", 32),
				"answered", "2026-11-09T11:00:00Z", "add it to the plan",
				"My Task — why — 25 Tasks/My Task.md:1"),
		}
		results, notes, pending, err := nextfocus.ConsumeItems(items, vault, "25 Tasks",
			dismissed, consumed, now, fixtureState)
		Expect(err).To(BeNil())
		Expect(results).To(HaveLen(1))
		Expect(results[0].Action).To(Equal("added"))
		Expect(*results[0].Block).To(Equal(2))
		Expect(*results[0].Row).To(Equal(2))
		Expect(notes).To(BeEmpty())
		Expect(pending).To(Equal(0))
		text := weekly()
		Expect(text).To(ContainSubstring("### 2. 📌 My Task"))
		Expect(text).To(ContainSubstring("**Task:** [[My Task]]"))
		Expect(text).To(ContainSubstring("| 2 | 📌 My Task | Added 2026-11-09 on the operator's answer — why. `next / planning`. |"))
		Expect(text).To(ContainSubstring("## ✅ Picked (2)"))

		results, notes, pending, err = nextfocus.ConsumeItems(items, vault, "25 Tasks",
			dismissed, consumed, now, fixtureState)
		Expect(err).To(BeNil())
		Expect(results).To(BeEmpty())
		Expect(pending).To(Equal(0))
		Expect(notes).To(BeEmpty())
		Expect(strings.Count(weekly(), "### 2. 📌 My Task")).To(Equal(1))
		Expect(strings.Count(weekly(), "| 2 | 📌 My Task |")).To(Equal(1))
	})

	It("unquotes a whole-quoted payload carrying an apostrophe", func() {
		Expect(nextfocus.UnquotePayload(`'A Worker'"'"'s Gate — why — 25 Tasks/A Worker'"'"'s Gate.md:1'`)).To(
			Equal(`A Worker's Gate — why — 25 Tasks/A Worker's Gate.md:1`))
		Expect(nextfocus.UnquotePayload(`'A Worker'"'"'s Gate — why'`)).To(
			Equal(`A Worker's Gate — why`))
	})

	It("resolves a task name containing the em-dash separator from the payload path", func() {
		Expect(os.WriteFile(filepath.Join(tasks, "My — Task.md"),
			[]byte("---\nstatus: next\n---\n\nbody\n"), 0o644)).To(Succeed())
		items := []nextfocus.HistoryItem{
			card("next-focus:testvault:task:my-dash-task-1", strings.Repeat("e", 32),
				"answered", "2026-11-09T11:00:00Z", "add it to the plan",
				"My — Task — why — 25 Tasks/My — Task.md:1"),
		}
		results, _, _, err := nextfocus.ConsumeItems(items, vault, "25 Tasks", dismissed, consumed, now, fixtureState)
		Expect(err).To(BeNil())
		Expect(results).To(HaveLen(1))
		Expect(results[0].Name).To(Equal("My — Task"))
	})

	It("writes a durable dismissal for leave it out", func() {
		items := []nextfocus.HistoryItem{
			card("next-focus:testvault:task:other-task-11111111", strings.Repeat("b", 32),
				"closed", "2026-11-09T11:05:00Z", "leave it out",
				"Other Task — why — 25 Tasks/Other Task.md:1"),
		}
		results, _, pending, err := nextfocus.ConsumeItems(items, vault, "25 Tasks",
			dismissed, consumed, now, fixtureState)
		Expect(err).To(BeNil())
		Expect(results).To(HaveLen(1))
		Expect(results[0].Action).To(Equal("dismissed"))
		Expect(pending).To(Equal(0))
		entries, err := os.ReadDir(dismissed)
		Expect(err).To(BeNil())
		Expect(entries).To(HaveLen(1))
		raw, err := os.ReadFile(filepath.Join(dismissed, entries[0].Name()))
		Expect(err).To(BeNil())
		Expect(string(raw)).To(ContainSubstring(`"card_key": "next-focus:testvault:task:other-task-11111111"`))
		Expect(string(raw)).To(ContainSubstring(`"dismissed_at": "2026-11-09T12:00:00+00:00"`))
	})

	It("does not consume an unhandled answer and leaves it pending", func() {
		items := []nextfocus.HistoryItem{
			card("next-focus:testvault:task:my-task-abcdef12", strings.Repeat("a", 32),
				"answered", "2026-11-09T11:00:00Z", "maybe later",
				"My Task — why — 25 Tasks/My Task.md:1"),
		}
		results, notes, pending, err := nextfocus.ConsumeItems(items, vault, "25 Tasks",
			dismissed, consumed, now, fixtureState)
		Expect(err).To(BeNil())
		Expect(results).To(BeEmpty())
		Expect(pending).To(Equal(1))
		Expect(notes).To(ContainElement(ContainSubstring("unhandled answer 'maybe later'")))
		Expect(weekly()).NotTo(ContainSubstring("My Task"))
	})

	It("records an alert add as a dismissal without touching the weekly note", func() {
		items := []nextfocus.HistoryItem{
			card("next-focus:testvault:alert:alert-1", strings.Repeat("c", 32),
				"answered", "2026-11-09T11:00:00Z", "add it to the plan",
				"High CPU — alert firing — prometheus-alerts.sh:3"),
		}
		results, notes, _, err := nextfocus.ConsumeItems(items, vault, "25 Tasks",
			dismissed, consumed, now, fixtureState)
		Expect(err).To(BeNil())
		Expect(results).To(HaveLen(1))
		Expect(results[0].Action).To(Equal("added"))
		Expect(results[0].Name).To(Equal("High CPU"), "alert name is the first segment")
		Expect(results[0].Block).To(BeNil())
		Expect(results[0].Row).To(BeNil())
		Expect(notes).To(ContainElement(ContainSubstring("alert row")))
		Expect(weekly()).NotTo(ContainSubstring("High CPU"))
		entries, err := os.ReadDir(dismissed)
		Expect(err).To(BeNil())
		Expect(entries).To(HaveLen(1))
	})

	It("records an unresolvable add as refused so pending drains", func() {
		items := []nextfocus.HistoryItem{
			card("next-focus:testvault:task:missing-1", strings.Repeat("d", 32),
				"answered", "2026-11-09T11:00:00Z", "add it to the plan",
				"Missing — why — 25 Tasks/Missing.md:1"),
		}
		results, notes, pending, err := nextfocus.ConsumeItems(items, vault, "25 Tasks",
			dismissed, consumed, now, fixtureState)
		Expect(err).To(BeNil())
		Expect(results).To(BeEmpty())
		Expect(pending).To(Equal(0))
		Expect(notes).To(ContainElement(ContainSubstring("refused — no page for 'Missing'")))
		raw, err := os.ReadFile(filepath.Join(consumed, "vault.jsonl"))
		Expect(err).To(BeNil())
		Expect(string(raw)).To(ContainSubstring(`"action":"refused"`))
	})

	It("does not record a transient refusal (weekly note with no blocks)", func() {
		Expect(os.WriteFile(filepath.Join(vault, "60 Periodic Notes", "Weekly", "2026-W46.md"),
			[]byte("# Weekly\n\nno blocks here\n"), 0o644)).To(Succeed())
		items := []nextfocus.HistoryItem{
			card("next-focus:testvault:task:my-task-abcdef12", strings.Repeat("a", 32),
				"answered", "2026-11-09T11:00:00Z", "add it to the plan",
				"My Task — why — 25 Tasks/My Task.md:1"),
		}
		results, notes, pending, err := nextfocus.ConsumeItems(items, vault, "25 Tasks",
			dismissed, consumed, now, fixtureState)
		Expect(err).To(BeNil())
		Expect(results).To(BeEmpty())
		Expect(pending).To(Equal(1))
		Expect(notes).To(ContainElement(ContainSubstring("weekly note carries no `### N.` block")))
		_, statErr := os.Stat(filepath.Join(consumed, "vault.jsonl"))
		Expect(os.IsNotExist(statErr)).To(BeTrue())
	})

	It("refuses missing vault, missing --consume, bad --now and store errors", func() {
		var out, errOut bytes.Buffer
		deps := nextfocus.MainDeps{
			Stdout: &out, Stderr: &errOut,
			IsDir: func(path string) bool { info, err := os.Stat(path); return err == nil && info.IsDir() },
		}
		Expect(nextfocus.Main([]string{"--vault", filepath.Join(root, "missing"), "--consume"}, deps)).To(Equal(2))
		Expect(errOut.String()).To(ContainSubstring("vault not found"))

		errOut.Reset()
		Expect(nextfocus.Main([]string{"--vault", vault}, deps)).To(Equal(2))
		Expect(errOut.String()).To(ContainSubstring("pass --consume"))

		errOut.Reset()
		Expect(nextfocus.Main([]string{"--vault", vault, "--consume", "--now", "not-a-date"}, deps)).To(Equal(2))
		Expect(errOut.String()).To(ContainSubstring("bad --now"))

		errOut.Reset()
		failing := deps
		failing.FetchHistory = func(string, float64, int) ([]nextfocus.HistoryItem, error) {
			return nil, errors.New("connection refused")
		}
		Expect(nextfocus.Main([]string{"--vault", vault, "--consume"}, failing)).To(Equal(2))
		Expect(errOut.String()).To(ContainSubstring("store unreadable"))
	})

	It("prints the empty render when nothing is awaiting and reports JSON fields", func() {
		var out, errOut bytes.Buffer
		deps := nextfocus.MainDeps{
			Stdout: &out, Stderr: &errOut,
			IsDir: func(path string) bool { info, err := os.Stat(path); return err == nil && info.IsDir() },
			FetchHistory: func(string, float64, int) ([]nextfocus.HistoryItem, error) {
				return nil, nil
			},
		}
		Expect(nextfocus.Main([]string{"--vault", vault, "--consume", "--now", "2026-11-09T12:00:00Z",
			"--dismissed-dir", dismissed, "--consumed-dir", consumed}, deps)).To(Equal(0))
		Expect(out.String()).To(ContainSubstring("nothing to consume (0 answered card(s) awaiting; 0 open)"))

		out.Reset()
		Expect(nextfocus.Main([]string{"--vault", vault, "--consume", "--json", "--now", "2026-11-09T12:00:00Z",
			"--dismissed-dir", dismissed, "--consumed-dir", consumed}, deps)).To(Equal(0))
		Expect(out.String()).To(ContainSubstring(`"consumed": []`))
		Expect(out.String()).To(ContainSubstring(`"open": 0`))
		Expect(out.String()).To(ContainSubstring(`"pending": 0`))
	})

	It("takes the page state from the vault-api rows over a disagreeing page on disk", func() {
		items := []nextfocus.HistoryItem{
			card("next-focus:testvault:task:my-task-abcdef12", strings.Repeat("a", 32),
				"answered", "2026-11-09T11:00:00Z", "add it to the plan",
				"My Task — why — 25 Tasks/My Task.md:1"),
		}
		var out, errOut bytes.Buffer
		deps := nextfocus.MainDeps{
			Stdout: &out, Stderr: &errOut,
			IsDir: func(path string) bool { info, err := os.Stat(path); return err == nil && info.IsDir() },
			FetchHistory: func(string, float64, int) ([]nextfocus.HistoryItem, error) {
				return items, nil
			},
			VaultAPI: &fakeNextFocusVaultAPI{rows: []pkg.VaultAPIRow{
				{Vault: "vault", Path: "25 Tasks/My Task.md", Status: "completed", Phase: "done"},
			}},
		}
		Expect(nextfocus.Main([]string{"--vault", vault, "--consume", "--now", "2026-11-09T12:00:00Z",
			"--dismissed-dir", dismissed, "--consumed-dir", consumed}, deps)).To(Equal(0))
		Expect(weekly()).To(ContainSubstring("`completed / done`"))
	})

	It("omits the page state on a vault-api outage instead of falling back to disk", func() {
		items := []nextfocus.HistoryItem{
			card("next-focus:testvault:task:my-task-abcdef12", strings.Repeat("a", 32),
				"answered", "2026-11-09T11:00:00Z", "add it to the plan",
				"My Task — why — 25 Tasks/My Task.md:1"),
		}
		var out, errOut bytes.Buffer
		deps := nextfocus.MainDeps{
			Stdout: &out, Stderr: &errOut,
			IsDir: func(path string) bool { info, err := os.Stat(path); return err == nil && info.IsDir() },
			FetchHistory: func(string, float64, int) ([]nextfocus.HistoryItem, error) {
				return items, nil
			},
			VaultAPI: &fakeNextFocusVaultAPI{err: pkg.ErrVaultAPIUnavailable},
		}
		Expect(nextfocus.Main([]string{"--vault", vault, "--consume", "--now", "2026-11-09T12:00:00Z",
			"--dismissed-dir", dismissed, "--consumed-dir", consumed}, deps)).To(Equal(0))
		text := weekly()
		Expect(text).To(ContainSubstring("Added 2026-11-09 on the operator's answer — why."))
		Expect(text).NotTo(ContainSubstring("`next / planning`"))
	})

	It("omits the page state when no row matches", func() {
		items := []nextfocus.HistoryItem{
			card("next-focus:testvault:task:my-task-abcdef12", strings.Repeat("a", 32),
				"answered", "2026-11-09T11:00:00Z", "add it to the plan",
				"My Task — why — 25 Tasks/My Task.md:1"),
		}
		var out, errOut bytes.Buffer
		deps := nextfocus.MainDeps{
			Stdout: &out, Stderr: &errOut,
			IsDir: func(path string) bool { info, err := os.Stat(path); return err == nil && info.IsDir() },
			FetchHistory: func(string, float64, int) ([]nextfocus.HistoryItem, error) {
				return items, nil
			},
			VaultAPI: &fakeNextFocusVaultAPI{},
		}
		Expect(nextfocus.Main([]string{"--vault", vault, "--consume", "--now", "2026-11-09T12:00:00Z",
			"--dismissed-dir", dismissed, "--consumed-dir", consumed}, deps)).To(Equal(0))
		text := weekly()
		Expect(text).To(ContainSubstring("Added 2026-11-09 on the operator's answer — why."))
		Expect(text).NotTo(ContainSubstring("`next / planning`"))
	})
})
