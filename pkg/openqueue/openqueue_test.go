// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package openqueue_test

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/declaredwait"
	"github.com/bborbe/claude-supervisor/pkg/managerliveness"
	"github.com/bborbe/claude-supervisor/pkg/openqueue"
)

func TestOpenQueue(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Open Queue Suite")
}

const (
	tasksDir     = "testdata/vault/25 Tasks"
	attentionDir = "testdata/vault/attention"
)

// parityRow is one row as the Python oracle emitted it.
type parityRow struct {
	Name       string  `json:"name"`
	ApprovedAt string  `json:"approved_at"`
	AgeSeconds float64 `json:"age_seconds"`
	Manager    *string `json:"manager"`
	Flagged    bool    `json:"flagged"`
	Priority   *int    `json:"priority"`
}

// parityFile is the captured Python oracle on the fixture vault.
type parityFile struct {
	Now     string `json:"now"`
	Collect struct {
		Rows    []parityRow         `json:"rows"`
		Skipped []openqueue.Skipped `json:"skipped"`
		Stderr  string              `json:"stderr"`
	} `json:"collect"`
	Selections []struct {
		Label   string              `json:"label"`
		Live    int                 `json:"live"`
		Target  *int                `json:"target"`
		Opened  []parityRow         `json:"opened"`
		Skipped []openqueue.Skipped `json:"skipped"`
		Render  string              `json:"render"`
	} `json:"selections"`
	Main []struct {
		Args   []string `json:"args"`
		Live   string   `json:"live"`
		Target string   `json:"target"`
		Stdout string   `json:"stdout"`
		Stderr string   `json:"stderr"`
		Exit   int      `json:"exit"`
	} `json:"main"`
}

func loadJSON(name string, target any) {
	ginkgo.GinkgoHelper()
	body, err := os.ReadFile(filepath.Join("testdata", name))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(json.Unmarshal(body, target)).To(gomega.Succeed())
}

func fixtureNow() time.Time {
	return time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
}

// fixtureInputs builds injected readers over the fixture vault.
func fixtureInputs(payload openqueue.ApprovedPayload) openqueue.Inputs {
	return openqueue.Inputs{
		Approved: func(context.Context, string) (openqueue.ApprovedPayload, error) {
			return payload, nil
		},
		Rows: func(_ context.Context, vault string) (openqueue.VaultRows, error) {
			root := filepath.Dir(tasksDir)
			// The vault-api key is the resolved vault name, never `--vault`'s display
			// label — any other key means the reader was handed the wrong vault name.
			if vault != filepath.Base(root) {
				return openqueue.VaultRows{}, stderrors.New("unexpected vault key " + vault)
			}
			return fixtureVaultRows(root), nil
		},
		VaultName: func(_ context.Context, vaultRoot string) (string, error) {
			return filepath.Base(vaultRoot), nil
		},
		Capacity: func(context.Context) (int, *int, bool) {
			target := 3
			return 0, &target, true
		},
		Stopped: func(vault, subject, branch string) bool {
			return managerliveness.SubjectStopped(vault, subject, branch)
		},
		DeclaredWait: func(sid, dir string, now time.Time) (string, string, error) {
			record, ok := declaredwait.WaitRecord(declaredwait.Config{
				StateDir: dir,
				Now:      now,
			}, sid)
			if !ok {
				return "", "", nil
			}
			return record.Verdict, record.Mechanism, nil
		},
		AttentionDir: attentionDir,
		Now:          fixtureNow,
	}
}

func collectFixture(payload openqueue.ApprovedPayload) ([]openqueue.Row, []openqueue.Skipped, string) {
	ginkgo.GinkgoHelper()
	var stderr bytes.Buffer
	inputs := fixtureInputs(payload)
	rows, skipped, err := openqueue.Collect(context.Background(), tasksDir, openqueue.CollectDeps{
		Today:  fixtureNow(),
		Stderr: &stderr,
		Inputs: inputs,
	})
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return rows, skipped, stderr.String()
}

func asParity(rows []openqueue.Row) []parityRow {
	out := make([]parityRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, parityRow{
			Name:       row.Name,
			ApprovedAt: row.ApprovedAt,
			AgeSeconds: row.AgeSeconds,
			Manager:    row.Manager,
			Flagged:    row.Flagged,
			Priority:   row.Priority,
		})
	}
	return out
}

// parseCapacity parses the captured scalar strings the Python run_scalar returned.
func parseCapacity(liveRaw, targetRaw string) (int, *int) {
	live, err := strconv.Atoi(strings.TrimSpace(liveRaw))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	if targetRaw == "unlimited" {
		return live, nil
	}
	target, err := strconv.Atoi(strings.TrimSpace(targetRaw))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return live, &target
}

var _ = ginkgo.Describe("open-queue parity with the Python oracle", func() {
	var parity parityFile
	var payload openqueue.ApprovedPayload
	var rows []openqueue.Row
	var skipped []openqueue.Skipped
	var collectStderr string

	ginkgo.BeforeEach(func() {
		loadJSON("python_parity.json", &parity)
		loadJSON("approved_payload.json", &payload)
		rows, skipped, collectStderr = collectFixture(payload)
	})

	ginkgo.It("collect matches the Python rows, skips and stderr", func() {
		gomega.Expect(asParity(rows)).To(gomega.Equal(parity.Collect.Rows))
		gomega.Expect(skipped).To(gomega.Equal(parity.Collect.Skipped))
		gomega.Expect(collectStderr).To(gomega.Equal(parity.Collect.Stderr))
	})

	ginkgo.It("every select/render scenario matches the Python", func() {
		gomega.Expect(parity.Selections).NotTo(gomega.BeEmpty())
		for _, scenario := range parity.Selections {
			opened, selectSkipped := openqueue.Select(rows, scenario.Live, scenario.Target)
			gomega.Expect(asParity(opened)).To(gomega.Equal(scenario.Opened), scenario.Label)
			gomega.Expect(selectSkipped).To(gomega.Equal(scenario.Skipped), scenario.Label)
			gomega.Expect(openqueue.Render(opened, selectSkipped, scenario.Live, scenario.Target)).
				To(gomega.Equal(scenario.Render), scenario.Label)
		}
	})

	ginkgo.It("main matches the Python stdout, stderr and exit code", func() {
		gomega.Expect(parity.Main).NotTo(gomega.BeEmpty())
		for _, scenario := range parity.Main {
			live, target := parseCapacity(scenario.Live, scenario.Target)
			inputs := fixtureInputs(payload)
			inputs.Capacity = func(context.Context) (int, *int, bool) { return live, target, true }
			var stdout, stderr bytes.Buffer
			exit := openqueue.Main(scenario.Args, openqueue.MainDeps{
				Stdout: &stdout,
				Stderr: &stderr,
				Inputs: inputs,
			})
			label := strings.Join(scenario.Args, " ")
			gomega.Expect(exit).To(gomega.Equal(scenario.Exit), label)
			gomega.Expect(stdout.String()).To(gomega.Equal(scenario.Stdout), label)
			gomega.Expect(stderr.String()).To(gomega.Equal(scenario.Stderr), label)
		}
	})
})

var _ = ginkgo.Describe("open-queue held-out Python golden", func() {
	type heldOutScenario struct {
		Label   string              `json:"label"`
		Live    int                 `json:"live"`
		Target  *int                `json:"target"`
		Opened  []parityRow         `json:"opened"`
		Skipped []openqueue.Skipped `json:"skipped"`
		Render  string              `json:"render"`
	}

	ginkgo.It("matches the held-out select/render scenario (live 1, target 3)", func() {
		var scenarios []heldOutScenario
		loadJSON("held_out.json", &scenarios)
		gomega.Expect(scenarios).NotTo(gomega.BeEmpty())

		var payload openqueue.ApprovedPayload
		loadJSON("approved_payload.json", &payload)
		rows, _, _ := collectFixture(payload)

		for _, scenario := range scenarios {
			opened, selectSkipped := openqueue.Select(rows, scenario.Live, scenario.Target)
			gomega.Expect(asParity(opened)).To(gomega.Equal(scenario.Opened), scenario.Label)
			gomega.Expect(selectSkipped).To(gomega.Equal(scenario.Skipped), scenario.Label)
			gomega.Expect(openqueue.Render(opened, selectSkipped, scenario.Live, scenario.Target)).
				To(gomega.Equal(scenario.Render), scenario.Label)
		}
	})
})

var _ = ginkgo.Describe("open-queue refusals", func() {
	ginkgo.It("refuses an unreadable approved queue with exit 2 and unknown on stdout", func() {
		inputs := fixtureInputs(openqueue.ApprovedPayload{})
		inputs.Approved = func(context.Context, string) (openqueue.ApprovedPayload, error) {
			return openqueue.ApprovedPayload{}, os.ErrNotExist
		}
		var stdout, stderr bytes.Buffer
		exit := openqueue.Main([]string{"--tasks-dir", tasksDir}, openqueue.MainDeps{
			Stdout: &stdout,
			Stderr: &stderr,
			Inputs: inputs,
		})
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stdout.String()).To(gomega.Equal("open-queue: unknown\n"))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("⚠️ approved queue unreadable — "))
	})

	ginkgo.It("refuses an unreadable capacity with exit 2 and unknown on stdout", func() {
		inputs := fixtureInputs(openqueue.ApprovedPayload{})
		inputs.Capacity = func(context.Context) (int, *int, bool) { return 0, nil, false }
		var stdout, stderr bytes.Buffer
		exit := openqueue.Main([]string{"--tasks-dir", tasksDir}, openqueue.MainDeps{
			Stdout: &stdout,
			Stderr: &stderr,
			Inputs: inputs,
		})
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stdout.String()).To(gomega.Equal("open-queue: unknown\n"))
		gomega.Expect(stderr.String()).To(gomega.Equal(
			"⚠️ capacity unreadable — cannot tell free slots from a full fleet\n"))
	})

	ginkgo.It("refuses a bad --now with exit 2 and the bad value named", func() {
		var stdout, stderr bytes.Buffer
		exit := openqueue.Main(
			[]string{"--tasks-dir", tasksDir, "--now", "not-a-date"},
			openqueue.MainDeps{
				Stdout: &stdout,
				Stderr: &stderr,
				Inputs: fixtureInputs(openqueue.ApprovedPayload{}),
			},
		)
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stdout.String()).To(gomega.Equal("open-queue: unknown\n"))
		gomega.Expect(stderr.String()).To(gomega.Equal("❌ bad --now: not-a-date\n"))
	})

	ginkgo.It("emits the empty selection as a JSON array, not null", func() {
		inputs := fixtureInputs(payloadWithRows())
		inputs.Capacity = func(context.Context) (int, *int, bool) {
			target := 30
			return 30, &target, true
		}
		var stdout, stderr bytes.Buffer
		exit := openqueue.Main(
			[]string{"--tasks-dir", tasksDir, "--now", "2026-10-30T12:00:00+00:00", "--json"},
			openqueue.MainDeps{Stdout: &stdout, Stderr: &stderr, Inputs: inputs},
		)
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring(`"selected": []`))
		var decoded struct {
			Render string `json:"render"`
		}
		gomega.Expect(json.Unmarshal(stdout.Bytes(), &decoded)).To(gomega.Succeed())
		gomega.Expect(decoded.Render).To(gomega.Equal(
			"open-queue: no free slots — selected 0 (workers 30/30)"))
	})
})

// payloadWithRows is a minimal approved payload for tests that only exercise
// capacity and rendering.
func payloadWithRows() openqueue.ApprovedPayload {
	return openqueue.ApprovedPayload{Rows: []openqueue.ApprovedEntry{
		{Name: "High Row", AgeSeconds: 10},
	}}
}

var _ = ginkgo.Describe("open-queue pure helpers", func() {
	ginkgo.It("quotes arguments like Python shlex.quote", func() {
		gomega.Expect(openqueue.ShlexQuote("simple")).To(gomega.Equal("simple"))
		gomega.Expect(openqueue.ShlexQuote("")).To(gomega.Equal("''"))
		gomega.Expect(openqueue.ShlexQuote("has space")).To(gomega.Equal("'has space'"))
		gomega.Expect(openqueue.ShlexQuote("it's")).To(gomega.Equal(`'it'"'"'s'`))
		gomega.Expect(openqueue.ShlexQuote("a/b:c,d.e-f_g")).To(gomega.Equal("a/b:c,d.e-f_g"))
	})

	ginkgo.It("detects blocked_by in either frontmatter shape", func() {
		gomega.Expect(openqueue.HasBlockedBy(pkg.VaultAPIRow{BlockedByScalar: true})).To(gomega.BeTrue())
		gomega.Expect(openqueue.HasBlockedBy(pkg.VaultAPIRow{BlockedBy: []string{"[[X]]"}})).To(gomega.BeTrue())
		gomega.Expect(openqueue.HasBlockedBy(pkg.VaultAPIRow{})).To(gomega.BeFalse())
	})

	ginkgo.It("computes the blocker verdict against the task status index", func() {
		statuses := map[string]string{
			"done blocker.md":    "completed",
			"open blocker.md":    "in_progress",
			"aborted blocker.md": "aborted",
		}
		met := openqueue.BlockedByVerdict(
			pkg.VaultAPIRow{BlockedBy: []string{"[[Done Blocker]]"}}, statuses)
		gomega.Expect(met.Blocked).To(gomega.BeFalse())
		unmet := openqueue.BlockedByVerdict(
			pkg.VaultAPIRow{BlockedBy: []string{"[[Open Blocker]]"}}, statuses)
		gomega.Expect(unmet.Blocked).To(gomega.BeTrue())
		gomega.Expect(unmet.Unmet).To(gomega.Equal([]string{"Open Blocker"}))
		aborted := openqueue.BlockedByVerdict(
			pkg.VaultAPIRow{BlockedBy: []string{"[[Aborted Blocker]]"}}, statuses)
		gomega.Expect(aborted.Blocked).To(gomega.BeTrue())
		missing := openqueue.BlockedByVerdict(
			pkg.VaultAPIRow{BlockedBy: []string{"[[No Such Blocker]]"}}, statuses)
		gomega.Expect(missing.Blocked).To(gomega.BeTrue())
		unparsed := openqueue.BlockedByVerdict(
			pkg.VaultAPIRow{BlockedByScalar: true}, statuses)
		gomega.Expect(unparsed.Blocked).To(gomega.BeTrue())
		gomega.Expect(unparsed.Unmet).To(gomega.Equal([]string{"<unparsed blocked_by entry>"}))

		// A legacy scalar carrying a wikilink resolves its blocker like the list
		// shape: a completed blocker meets it, an open one does not.
		scalarMet := openqueue.BlockedByVerdict(
			pkg.VaultAPIRow{BlockedByScalar: true, BlockedByRaw: "[[Done Blocker]]"}, statuses)
		gomega.Expect(scalarMet.Blocked).To(gomega.BeFalse())
		gomega.Expect(scalarMet.Entries).To(gomega.Equal([]string{"Done Blocker"}))
		scalarUnmet := openqueue.BlockedByVerdict(
			pkg.VaultAPIRow{BlockedByScalar: true, BlockedByRaw: "[[Open Blocker]]"}, statuses)
		gomega.Expect(scalarUnmet.Blocked).To(gomega.BeTrue())
		gomega.Expect(scalarUnmet.Unmet).To(gomega.Equal([]string{"Open Blocker"}))
	})

	ginkgo.It("reads an explicit priority: 0 as a priority, not as absent", func() {
		rows, skipped, err := openqueue.Collect(context.Background(), tasksDir, openqueue.CollectDeps{
			Today: fixtureNow(),
			Inputs: openqueue.Inputs{
				Approved: func(context.Context, string) (openqueue.ApprovedPayload, error) {
					return openqueue.ApprovedPayload{Rows: []openqueue.ApprovedEntry{
						{Name: "Zero Priority", AgeSeconds: 60},
					}}, nil
				},
				Rows: func(context.Context, string) (openqueue.VaultRows, error) {
					return openqueue.VaultRows{Tasks: []pkg.VaultAPIRow{{
						Title: "Zero Priority", Path: "25 Tasks/Zero Priority.md",
						Status: "in_progress", Flag: true, FlagSetBy: "operator",
						Priority: 0, PrioritySet: true,
					}}}, nil
				},
				VaultName: func(context.Context, string) (string, error) { return "vault", nil },
			},
		})

		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(skipped).To(gomega.BeEmpty())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Priority).NotTo(gomega.BeNil(), "priority: 0 is a value")
		gomega.Expect(*rows[0].Priority).To(gomega.Equal(0))
	})

	ginkgo.It("reports blocked from the declaration alone when no statuses are given", func() {
		row := pkg.VaultAPIRow{
			Status: "in_progress", Flag: true, FlagSetBy: "operator",
			BlockedBy: []string{"[[Open Blocker]]"},
		}
		reason, err := openqueue.Guards(context.Background(), &row, openqueue.GuardEnv{
			Today: fixtureNow(),
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(reason).To(gomega.Equal("blocked"))
	})

	ginkgo.It("refuses an unreadable task row", func() {
		reason, err := openqueue.Guards(context.Background(), nil, openqueue.GuardEnv{Today: fixtureNow()})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(reason).To(gomega.Equal("unreadable task file"))
	})

	ginkgo.It("reports stopped only when the stop is newer than the re-flag", func() {
		stoppedAt := time.Date(2026, 11, 24, 18, 5, 33, 0, time.FixedZone("CET", 3600))
		flagBefore := time.Date(2026, 11, 24, 17, 10, 0, 0, time.FixedZone("CET", 3600))
		flagAfter := time.Date(2026, 11, 24, 19, 36, 58, 408271000, time.FixedZone("CET", 3600))
		stoppedAfterFlag := pkg.VaultAPIRow{
			Status: "in_progress", Flag: true, FlagSetBy: "operator",
			Stopped: true, StopDate: &stoppedAt, FlagSetAt: &flagBefore,
		}
		flagAfterStop := pkg.VaultAPIRow{
			Status: "in_progress", Flag: true, FlagSetBy: "operator",
			Stopped: true, StopDate: &stoppedAt, FlagSetAt: &flagAfter,
		}
		reason, err := openqueue.Guards(context.Background(), &stoppedAfterFlag, openqueue.GuardEnv{Today: fixtureNow()})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(reason).To(gomega.Equal("stopped"))
		reason, err = openqueue.Guards(context.Background(), &flagAfterStop, openqueue.GuardEnv{Today: fixtureNow()})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(reason).To(gomega.Equal(""))
	})

	ginkgo.It("keeps the flag gate ahead of rank in Select", func() {
		one := 1
		rows := []openqueue.Row{
			{Name: "flagged", Flagged: true, Priority: &one, AgeSeconds: 10},
			{Name: "plain", Flagged: false, Priority: &one, AgeSeconds: 999},
		}
		opened, selectSkipped := openqueue.Select(rows, 0, intPtr(10))
		gomega.Expect(opened).To(gomega.HaveLen(1))
		gomega.Expect(opened[0].Name).To(gomega.Equal("flagged"))
		gomega.Expect(selectSkipped).To(gomega.Equal([]openqueue.Skipped{
			{Name: "plain", Reason: "not flagged"},
		}))
	})
})

var _ = ginkgo.Describe("open-queue subject tier", func() {
	ginkgo.It("keys the stand-down marker by subject slug, never by task title", func() {
		root := ginkgo.GinkgoT().TempDir()
		vaultA := filepath.Join(root, "vault-a")
		vaultB := filepath.Join(root, "vault-b")
		state := filepath.Join(root, "state")
		attention := filepath.Join(root, "attention")
		for _, dir := range []string{
			filepath.Join(vaultA, "25 Tasks"), filepath.Join(vaultA, "24 Goals"),
			filepath.Join(vaultA, "23 Topics"), filepath.Join(vaultB, "25 Tasks"),
			filepath.Join(vaultB, "24 Goals"), filepath.Join(vaultB, "23 Topics"),
			state, attention,
		} {
			gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
		}
		write := func(path, body string) {
			gomega.Expect(os.WriteFile(path, []byte(body), 0o600)).To(gomega.Succeed())
		}
		write(filepath.Join(vaultA, "25 Tasks", "Shared Title.md"),
			"---\nstatus: in_progress\ngoals:\n    - '[[Stopped Goal]]'\n---\n")
		write(filepath.Join(vaultA, "24 Goals", "Stopped Goal.md"),
			"---\npage_type: goal\nrunning: false\n---\n")
		write(filepath.Join(vaultB, "25 Tasks", "Shared Title.md"),
			"---\nstatus: in_progress\nflag: true\nflag_set_by: operator\n"+
				"goals:\n    - '[[Open Goal]]'\n---\n")
		write(filepath.Join(vaultB, "24 Goals", "Open Goal.md"),
			"---\npage_type: goal\nrunning: true\n---\n")

		payload := openqueue.ApprovedPayload{Rows: []openqueue.ApprovedEntry{
			{Name: "Shared Title", AgeSeconds: 60},
		}}
		inputs := openqueue.Inputs{
			Approved: func(context.Context, string) (openqueue.ApprovedPayload, error) {
				return payload, nil
			},
			Rows: func(_ context.Context, vault string) (openqueue.VaultRows, error) {
				return fixtureVaultRows(filepath.Join(root, vault)), nil
			},
			VaultName: func(_ context.Context, vaultRoot string) (string, error) {
				return filepath.Base(vaultRoot), nil
			},
			Stopped: func(vault, subject, branch string) bool {
				return managerliveness.SubjectStopped(vault, subject, branch)
			},
			AttentionDir: attention,
		}
		rowsA, skippedA, err := openqueue.Collect(context.Background(), filepath.Join(vaultA, "25 Tasks"),
			openqueue.CollectDeps{Today: fixtureNow(), Inputs: inputs})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(rowsA).To(gomega.BeEmpty())
		gomega.Expect(skippedA).To(gomega.Equal([]openqueue.Skipped{
			{Name: "Shared Title", Reason: "subject stood down"},
		}))

		rowsB, skippedB, err := openqueue.Collect(context.Background(), filepath.Join(vaultB, "25 Tasks"),
			openqueue.CollectDeps{Today: fixtureNow(), Inputs: inputs})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(rowsB).To(gomega.HaveLen(1))
		gomega.Expect(rowsB[0].Name).To(gomega.Equal("Shared Title"))
		gomega.Expect(skippedB).To(gomega.BeEmpty())
	})
})

// fixtureVaultRows builds the typed vault-api rows from a fixture vault's pages.
// Test-only: production reads the rows from vault-api.
func fixtureVaultRows(vaultRoot string) openqueue.VaultRows {
	out := openqueue.VaultRows{}
	scan := func(subdirs []string, each func(rel, text string)) {
		for _, sub := range subdirs {
			entries, err := os.ReadDir(filepath.Join(vaultRoot, sub))
			if err != nil {
				continue
			}
			for _, entry := range entries {
				if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
					continue
				}
				raw, readErr := os.ReadFile(filepath.Join(vaultRoot, sub, entry.Name()))
				if readErr != nil {
					continue
				}
				each(sub+"/"+entry.Name(), string(raw))
			}
		}
	}
	scan([]string{"25 Tasks", "24 Tasks", "tasks"}, func(rel, text string) {
		out.Tasks = append(out.Tasks, fixtureRow(rel, text))
	})
	scan([]string{"24 Goals", "23 Goals"}, func(rel, text string) {
		out.Goals = append(out.Goals, fixtureRow(rel, text))
	})
	scan([]string{"23 Topics", "22 Topics"}, func(rel, text string) {
		out.Topics = append(out.Topics, openqueue.TopicMembers{
			Title:   strings.TrimSuffix(filepath.Base(rel), ".md"),
			Members: fixtureGoalsSection(text),
		})
	})
	return out
}

// fixtureRow parses one fixture page into the typed row the collect reads.
func fixtureRow(rel, text string) pkg.VaultAPIRow {
	row := pkg.VaultAPIRow{
		Path:  rel,
		Title: strings.TrimSuffix(filepath.Base(rel), ".md"),
	}
	block, _ := fixtureFrontmatter(text)
	lines := strings.Split(block, "\n")
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			continue
		}
		key, rawValue, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		rawValue = strings.TrimSpace(rawValue)
		value := strings.Trim(rawValue, `"'`)
		switch key {
		case "status":
			row.Status = value
		case "phase":
			row.Phase = value
			row.PhaseSet = true
		case "priority":
			if rawValue != "" && rawValue != "null" && rawValue != "~" {
				row.PrioritySet = true
				if n, err := strconv.Atoi(value); err == nil {
					row.Priority = n
				}
			}
		case "flag":
			row.Flag = value == "true" || value == "yes"
		case "flag_set_by":
			row.FlagSetBy = value
		case "flag_set_at":
			if t, err := time.Parse(time.RFC3339Nano, value); err == nil {
				row.FlagSetAt = &t
			}
		case "stopped":
			row.Stopped = value == "true" || value == "yes"
		case "stop_date":
			if t, err := time.Parse(time.RFC3339Nano, value); err == nil {
				row.StopDate = &t
			}
		case "approved_at":
			row.ApprovedAt = value
		case "managed_by":
			row.ManagedBy = value
		case "claude_session_id":
			if value != "" && value != "null" && value != "~" {
				row.SessionID = value
			}
		case "recurring":
			row.Recurring = value
		case "defer_date":
			row.DeferDateRaw = value
			if value != "" && !fixtureValidDefer(value) {
				row.DeferDateInvalid = true
			}
		case "goals":
			row.Goals = fixtureListValue(lines, i, rawValue)
		case "blocked_by":
			if rawValue == "" {
				row.BlockedBy = fixtureListValue(lines, i, rawValue)
			} else if strings.HasPrefix(rawValue, "[") {
				row.BlockedBy = fixtureListValue(lines, i, rawValue)
			} else {
				row.BlockedByScalar = true
				row.BlockedByRaw = value
			}
		case "metrics_sessions":
			for _, next := range lines[i+1:] {
				if !strings.HasPrefix(next, " ") && !strings.HasPrefix(next, "\t") {
					break
				}
				if _, sid, found := strings.Cut(strings.TrimSpace(next), "session_id:"); found {
					if trimmed := strings.Trim(strings.TrimSpace(sid), `"'`); trimmed != "" {
						row.MetricsSessions = append(row.MetricsSessions, trimmed)
					}
				}
			}
		}
	}
	return row
}

// fixtureFrontmatter returns the page's frontmatter block and body.
func fixtureFrontmatter(text string) (string, string) {
	if strings.HasPrefix(text, "---\n") {
		if end := strings.Index(text[4:], "\n---"); end >= 0 {
			return text[4 : 4+end], text[4+end+4:]
		}
	}
	return "", text
}

// fixtureListValue reads an inline `[a, b]` list or the indented `- item` block.
func fixtureListValue(lines []string, at int, inline string) []string {
	if inline != "" {
		trimmed := strings.Trim(inline, "[]")
		var out []string
		for _, part := range strings.Split(trimmed, ",") {
			if item := strings.Trim(strings.TrimSpace(part), `"'`); item != "" {
				out = append(out, item)
			}
		}
		return out
	}
	var out []string
	for _, next := range lines[at+1:] {
		if !strings.HasPrefix(next, " ") && !strings.HasPrefix(next, "\t") {
			break
		}
		item := strings.TrimSpace(next)
		if !strings.HasPrefix(item, "- ") {
			continue
		}
		if value := strings.Trim(strings.TrimSpace(strings.TrimPrefix(item, "- ")), `"'`); value != "" {
			out = append(out, value)
		}
	}
	return out
}

// fixtureGoalsSection returns the wikilinks under a topic page's `## Goals`.
func fixtureGoalsSection(text string) []string {
	_, body := fixtureFrontmatter(text)
	var out []string
	inside := false
	re := regexp.MustCompile(`\[\[([^\]|#]+)`)
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "#") {
			inside = strings.TrimSpace(strings.TrimLeft(strings.ToLower(line), "#")) == "goals"
			continue
		}
		if !inside {
			continue
		}
		if match := re.FindStringSubmatch(line); match != nil {
			out = append(out, match[1])
		}
	}
	return out
}

// fixtureValidDefer reports whether a defer_date value parses as a date/datetime.
func fixtureValidDefer(value string) bool {
	for _, layout := range []string{
		"2006-01-02", time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02 15:04:05",
	} {
		if _, err := time.Parse(layout, value); err == nil {
			return true
		}
	}
	return false
}

func intPtr(value int) *int { return &value }
