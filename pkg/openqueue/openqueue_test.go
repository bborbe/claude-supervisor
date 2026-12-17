// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package openqueue_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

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
	rows, skipped, err := openqueue.Collect(context.Background(), tasksDir, openqueue.CollectDeps{
		Today:  fixtureNow(),
		Stderr: &stderr,
		Inputs: fixtureInputs(payload),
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

	ginkgo.It("reads both blocked_by frontmatter shapes", func() {
		gomega.Expect(openqueue.HasBlockedBy("blocked_by: '[[X]]'")).To(gomega.BeTrue())
		gomega.Expect(openqueue.HasBlockedBy("blocked_by:\n    - '[[X]]'")).To(gomega.BeTrue())
		gomega.Expect(openqueue.HasBlockedBy("blocked_by:\n")).To(gomega.BeFalse())
		gomega.Expect(openqueue.HasBlockedBy("blocked_by: []")).To(gomega.BeFalse())
		gomega.Expect(openqueue.HasBlockedBy("blocked_by: [ ]")).To(gomega.BeFalse())
		gomega.Expect(openqueue.HasBlockedBy("status: in_progress")).To(gomega.BeFalse())
	})

	ginkgo.It("computes the blocker verdict against the tasks directory", func() {
		index := map[string]string{}
		entries, err := os.ReadDir(tasksDir)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		for _, entry := range entries {
			index[strings.ToLower(entry.Name())] = entry.Name()
		}
		met := openqueue.BlockedByVerdict(
			"blocked_by:\n    - '[[Done Blocker]]'", tasksDir, index)
		gomega.Expect(met.Blocked).To(gomega.BeFalse())
		unmet := openqueue.BlockedByVerdict("blocked_by: '[[Open Blocker]]'", tasksDir, index)
		gomega.Expect(unmet.Blocked).To(gomega.BeTrue())
		gomega.Expect(unmet.Unmet).To(gomega.Equal([]string{"Open Blocker"}))
		aborted := openqueue.BlockedByVerdict("blocked_by: '[[Aborted Blocker]]'", tasksDir, index)
		gomega.Expect(aborted.Blocked).To(gomega.BeTrue())
		missing := openqueue.BlockedByVerdict("blocked_by: '[[No Such Blocker]]'", tasksDir, index)
		gomega.Expect(missing.Blocked).To(gomega.BeTrue())
		unparsed := openqueue.BlockedByVerdict("blocked_by: 'just a name'", tasksDir, index)
		gomega.Expect(unparsed.Blocked).To(gomega.BeTrue())
		gomega.Expect(unparsed.Unmet).To(gomega.Equal([]string{"<unparsed blocked_by entry>"}))
	})

	ginkgo.It("reports blocked from the declaration alone when no tasks dir is given", func() {
		block := "status: in_progress\nflag: true\nflag_set_by: operator\nblocked_by: '[[Open Blocker]]'"
		reason, err := openqueue.Guards(context.Background(), &block, openqueue.GuardEnv{
			Today: fixtureNow(),
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(reason).To(gomega.Equal("blocked"))
	})

	ginkgo.It("refuses an unreadable task file", func() {
		reason, err := openqueue.Guards(context.Background(), nil, openqueue.GuardEnv{Today: fixtureNow()})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(reason).To(gomega.Equal("unreadable task file"))
	})

	ginkgo.It("reports stopped only when the stop is newer than the re-flag", func() {
		stoppedAfterFlag := "status: in_progress\nflag: true\nflag_set_by: operator\n" +
			"stopped: true\nstop_date: 2026-11-24T18:05:33+01:00\n" +
			"flag_set_at: 2026-11-24T17:10:00+01:00"
		flagAfterStop := "status: in_progress\nflag: true\nflag_set_by: operator\n" +
			"stopped: true\nstop_date: 2026-11-24T18:05:33+01:00\n" +
			"flag_set_at: 2026-11-24T19:36:58.408271+01:00"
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

func intPtr(value int) *int { return &value }
