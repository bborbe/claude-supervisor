// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package driveretained_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/driveretained"
	"github.com/bborbe/claude-supervisor/pkg/observablereprobe"
)

func TestDriveRetained(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Drive Retained Suite")
}

const (
	goldenPath    = "testdata/drive_retained_golden.jsonl"
	cliGoldenPath = "testdata/drive_retained_cli.json"
)

type goldenWant struct {
	Status     string            `json:"status"`
	Phase      string            `json:"phase"`
	Boxes      int               `json:"boxes"`
	Verdict    string            `json:"verdict"`
	Probe      string            `json:"probe"`
	Row        driveretained.Row `json:"row"`
	SessionIDs []string          `json:"session_ids"`
	Block      string            `json:"block"`
}

type goldenRow struct {
	Name            string                    `json:"name"`
	Fn              string                    `json:"fn"`
	Content         *string                   `json:"content"`
	TaskFileMissing bool                      `json:"task_file_missing"`
	Alive           json.RawMessage           `json:"alive"`
	Entry           driveretained.Entry       `json:"entry"`
	ProbeResult     driveretained.ProbeResult `json:"probe_result"`
	Ledger          *driveretained.Ledger     `json:"ledger"`
	Rows            []driveretained.Row       `json:"rows"`
	RoundTag        string                    `json:"round_tag"`
	Want            goldenWant                `json:"want"`
}

type cliCase struct {
	Name         string                `json:"name"`
	Argv         []string              `json:"argv"`
	Ledger       *driveretained.Ledger `json:"ledger"`
	LedgerError  *string               `json:"ledger_error"`
	Alive        map[string]*bool      `json:"alive"`
	WaitsRecords []map[string]any      `json:"waits_records"`
	WaitsError   *string               `json:"waits_error"`
	Probe        string                `json:"probe"`
	Now          *int64                `json:"now"`
	Digest       map[string]string     `json:"digest"`
	DigestError  *string               `json:"digest_error"`
	Want         struct {
		Exit    int     `json:"exit"`
		Stdout  string  `json:"stdout"`
		Stderr  string  `json:"stderr"`
		JSONOut *string `json:"json_out"`
	} `json:"want"`
}

// cliFixtureMTime pins the task-file mtime the CLI fixture's change-signal
// fingerprints carry, so the probe-input string is deterministic.
const cliFixtureMTime int64 = 1700000000

// cliFixtureNow pins the clock the unchanged age is measured against.
const cliFixtureNow int64 = 1700000000

func probeFor(name string) observablereprobe.ProbeFunc {
	merged := map[string]any{"state": "MERGED", "reviewDecision": "APPROVED", "mergeStateStatus": "UNKNOWN"}
	open := map[string]any{"state": "OPEN", "reviewDecision": "REVIEW_REQUIRED", "mergeStateStatus": "BLOCKED"}
	switch name {
	case "open":
		return func(string, int) (map[string]any, error) { return open, nil }
	case "boom":
		return func(string, int) (map[string]any, error) { return nil, errors.New("gh: boom") }
	default:
		return func(string, int) (map[string]any, error) { return merged, nil }
	}
}

func materializeTask(path string, content string) {
	if dir := filepath.Dir(path); dir != "" {
		gomega.Expect(os.MkdirAll(dir, 0o700)).To(gomega.Succeed())
	}
	gomega.Expect(os.WriteFile(path, []byte(content), 0o600)).To(gomega.Succeed())
}

var _ = ginkgo.Describe("drive-retained parity", func() {
	ginkgo.It("matches the captured Python golden rows", func() {
		file, err := os.Open(goldenPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		defer file.Close()
		tmpDir := ginkgo.GinkgoT().TempDir()
		scanner := bufio.NewScanner(file)
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		count := 0
		for scanner.Scan() {
			line := scanner.Text()
			if line == "" {
				continue
			}
			count++
			var row goldenRow
			gomega.Expect(json.Unmarshal([]byte(line), &row)).To(gomega.Succeed())
			switch row.Fn {
			case "read_task":
				path := filepath.Join(tmpDir, "read_task_"+row.Name+".md")
				content := ""
				if row.Content != nil {
					content = *row.Content
				}
				materializeTask(path, content)
				status, phase, boxes, err := driveretained.ReadTask(path)
				gomega.Expect(err).NotTo(gomega.HaveOccurred(), row.Name)
				gomega.Expect(status).To(gomega.Equal(row.Want.Status), row.Name+": status")
				gomega.Expect(phase).To(gomega.Equal(row.Want.Phase), row.Name+": phase")
				gomega.Expect(boxes).To(gomega.Equal(row.Want.Boxes), row.Name+": boxes")
			case "probe":
				entry := row.Entry
				entry.TaskFile = strings.ReplaceAll(entry.TaskFile, "__TMP__", tmpDir)
				if !row.TaskFileMissing && row.Content != nil {
					materializeTask(entry.TaskFile, *row.Content)
				}
				var aliveValue *bool
				if len(row.Alive) > 0 {
					gomega.Expect(json.Unmarshal(row.Alive, &aliveValue)).To(gomega.Succeed())
				}
				aliveFn := func(string) *bool { return aliveValue }
				got := driveretained.Probe(entry, driveretained.ReadTask, aliveFn)
				gomega.Expect(got.Verdict).To(gomega.Equal(row.Want.Verdict), row.Name+": verdict")
				gomega.Expect(got.Probe).To(gomega.Equal(row.Want.Probe), row.Name+": probe")
			case "disposition":
				probeResult := row.ProbeResult
				got := driveretained.Disposition(row.Entry, func(driveretained.Entry) driveretained.ProbeResult {
					return probeResult
				})
				gomega.Expect(got).To(gomega.Equal(row.Want.Row), row.Name+": row")
			case "retained_entries":
				var aliveMap map[string]*bool
				gomega.Expect(json.Unmarshal(row.Alive, &aliveMap)).To(gomega.Succeed())
				got := driveretained.RetainedEntries(row.Ledger, func(sid string) *bool {
					return aliveMap[sid]
				})
				ids := make([]string, 0, len(got))
				for _, entry := range got {
					ids = append(ids, entry.SessionID)
				}
				gomega.Expect(ids).To(gomega.Equal(row.Want.SessionIDs), row.Name+": session ids")
			case "render_retained":
				gomega.Expect(driveretained.RenderRetained(row.Rows, row.RoundTag)).
					To(gomega.Equal(row.Want.Block), row.Name+": block")
			case "render_parked":
				gomega.Expect(driveretained.RenderParked(row.Rows)).
					To(gomega.Equal(row.Want.Block), row.Name+": block")
			default:
				ginkgo.Fail("unknown fixture fn: " + row.Fn)
			}
		}
		gomega.Expect(scanner.Err()).NotTo(gomega.HaveOccurred())
		gomega.Expect(count).To(gomega.BeNumerically(">=", 43))
	})

	ginkgo.It("matches the captured Python CLI output", func() {
		file, err := os.Open(cliGoldenPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		defer file.Close()
		scanner := bufio.NewScanner(file)
		scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
		gomega.Expect(scanner.Scan()).To(gomega.BeTrue())
		var header struct {
			TaskFiles map[string]string `json:"task_files"`
		}
		gomega.Expect(json.Unmarshal(scanner.Bytes(), &header)).To(gomega.Succeed())
		cases := make([]cliCase, 0)
		for scanner.Scan() {
			if len(scanner.Bytes()) == 0 {
				continue
			}
			var test cliCase
			gomega.Expect(json.Unmarshal(scanner.Bytes(), &test)).To(gomega.Succeed())
			cases = append(cases, test)
		}
		gomega.Expect(scanner.Err()).NotTo(gomega.HaveOccurred())
		gomega.Expect(cases).NotTo(gomega.BeEmpty())
		for _, test := range cases {
			tmpDir := ginkgo.GinkgoT().TempDir()
			for name, content := range header.TaskFiles {
				materializeTask(filepath.Join(tmpDir, name), content)
			}
			ledger := test.Ledger
			if ledger != nil {
				entries := make([]driveretained.Entry, 0, len(ledger.Entries))
				for _, entry := range ledger.Entries {
					entry.TaskFile = strings.ReplaceAll(entry.TaskFile, "__TMP__", tmpDir)
					entries = append(entries, entry)
				}
				ledger = &driveretained.Ledger{Round: ledger.Round, Entries: entries}
			}
			jsonOutPath := filepath.Join(tmpDir, "payload.json")
			argv := make([]string, 0, len(test.Argv))
			for _, arg := range test.Argv {
				arg = strings.ReplaceAll(arg, "__JSON_OUT__", jsonOutPath)
				arg = strings.ReplaceAll(arg, "__DIGEST__", filepath.Join(tmpDir, "digest.render"))
				argv = append(argv, arg)
			}
			ledgerError := test.LedgerError
			alive := test.Alive
			waitsError := test.WaitsError
			waitsRecords := test.WaitsRecords
			now := time.Unix(cliFixtureNow, 0)
			if test.Now != nil {
				now = time.Unix(*test.Now, 0)
			}
			digest := test.Digest
			digestError := test.DigestError
			deps := driveretained.Deps{
				ReadLedger: func(string) (*driveretained.Ledger, string) {
					if ledgerError != nil {
						return nil, *ledgerError
					}
					return ledger, ""
				},
				Alive: func(sid string) *bool { return alive[sid] },
				TaskMTime: func(string) (int64, bool) {
					return cliFixtureMTime, true
				},
				ReadDigest: func(string) (map[string]string, error) {
					if digestError != nil {
						return nil, errors.New(*digestError)
					}
					return digest, nil
				},
				Now: func() time.Time { return now },
				WaitsRunner: func([]string) ([]byte, error) {
					if waitsError != nil {
						return nil, errors.New(*waitsError)
					}
					return json.Marshal(waitsRecords)
				},
				Probe: probeFor(test.Probe),
			}
			var stdout, stderr bytes.Buffer
			code := driveretained.Run(argv, &stdout, &stderr, deps)
			gomega.Expect(code).To(gomega.Equal(test.Want.Exit), test.Name+": exit")
			gomega.Expect(strings.ReplaceAll(stdout.String(), tmpDir, "__TMP__")).
				To(gomega.Equal(test.Want.Stdout), test.Name+": stdout")
			gomega.Expect(strings.ReplaceAll(stderr.String(), tmpDir, "__TMP__")).
				To(gomega.Equal(test.Want.Stderr), test.Name+": stderr")
			if test.Want.JSONOut != nil {
				payload, err := os.ReadFile(jsonOutPath)
				gomega.Expect(err).NotTo(gomega.HaveOccurred(), test.Name+": json_out exists")
				gomega.Expect(strings.ReplaceAll(string(payload), tmpDir, "__TMP__")).
					To(gomega.Equal(*test.Want.JSONOut), test.Name+": json_out")
			}
		}
	})
})

var _ = ginkgo.Describe("drive-retained behaviour", func() {
	ginkgo.It("probes each retained row exactly once per round", func() {
		ledger := &driveretained.Ledger{
			Entries: []driveretained.Entry{
				{SessionID: "aaaa", Verdict: "blocked", TaskFile: "/vault/aaaa.md"},
				{SessionID: "bbbb", Verdict: "unverifiable", TaskFile: "/vault/bbbb.md"},
				{SessionID: "cccc", Verdict: "revive", TaskFile: "/vault/cccc.md"},
				{SessionID: "dddd", Verdict: "finished", TaskFile: "/vault/dddd.md"},
			},
		}
		aliveFn := func(string) *bool { live := true; return &live }
		calls := make([]string, 0)
		retained := driveretained.RetainedEntries(ledger, aliveFn)
		rows := make([]driveretained.Row, 0, len(retained))
		for _, entry := range retained {
			rows = append(rows, driveretained.Disposition(entry, func(e driveretained.Entry) driveretained.ProbeResult {
				calls = append(calls, e.SessionID)
				return driveretained.ProbeResult{Verdict: "needs-step-4", Probe: "stub"}
			}))
		}
		gomega.Expect(calls).To(gomega.Equal([]string{"aaaa", "bbbb"}))
		gomega.Expect(rows).To(gomega.HaveLen(2))
	})

	ginkgo.It("runs with python3 absent from PATH", func() {
		ginkgo.GinkgoT().Setenv("PATH", "")
		alive := true
		round := "R-1"
		deps := driveretained.Deps{
			ReadLedger: func(string) (*driveretained.Ledger, string) {
				return &driveretained.Ledger{
					Round:   &round,
					Entries: []driveretained.Entry{},
				}, ""
			},
			Alive: func(string) *bool { return &alive },
			WaitsRunner: func([]string) ([]byte, error) {
				return []byte("[]"), nil
			},
			Probe: probeFor("merged"),
		}
		var stdout, stderr bytes.Buffer
		code := driveretained.Run([]string{"render"}, &stdout, &stderr, deps)
		gomega.Expect(code).To(gomega.Equal(0), stderr.String())
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("RETAINED"))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("REPROBED"))
	})

	ginkgo.It("never spawns python: the only python mention is the rendered probe constant", func() {
		entries, err := os.ReadDir(".")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
				continue
			}
			body, err := os.ReadFile(entry.Name())
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			for line := range strings.SplitSeq(string(body), "\n") {
				if strings.Contains(line, "python") && !strings.Contains(line, "ProbeCommand") {
					ginkgo.Fail("unexpected python reference in " + entry.Name() + ": " + line)
				}
			}
		}
	})
})

var _ = ginkgo.Describe("change-signal gate", func() {
	const (
		pinnedMTime = int64(1700000000)
		pinnedNow   = int64(1700100000)
		inProgBody  = "---\nstatus: in_progress\nphase: execution\n---\n\n# Success Criteria\n\n- [ ] a\n- [ ] b\n- [ ] c\n"
		liveProbe   = "status=in_progress phase=execution open_boxes=3, session live"
	)

	writeTask := func(dir, name, body string) string {
		path := filepath.Join(dir, name)
		gomega.Expect(os.WriteFile(path, []byte(body), 0o600)).To(gomega.Succeed())
		return path
	}

	newEntry := func(taskFile, fingerprint string, unchangedSince int64) driveretained.Entry {
		return driveretained.Entry{
			SessionID:      "aaaa1111-0000-0000-0000-000000000001",
			Name:           "Task A",
			Verdict:        "blocked",
			TaskFile:       taskFile,
			ReprobeVerdict: "needs-step-4",
			ReprobeProbe:   liveProbe,
			ProbeInputs:    fingerprint,
			ProbeRound:     "R-1",
			UnchangedSince: unchangedSince,
		}
	}

	ginkgo.It("carries an unchanged row forward without re-probing", func() {
		dir := ginkgo.GinkgoT().TempDir()
		taskFile := writeTask(dir, "task.md", inProgBody)
		now := time.Unix(pinnedNow, 0)
		fingerprint := "mtime=1700000000 status=in_progress phase=execution open_boxes=3 bucket=parked"
		ledger := &driveretained.Ledger{
			Entries: []driveretained.Entry{newEntry(taskFile, fingerprint, now.Unix()-2*3600)},
		}
		aliveCalls := 0
		deps := driveretained.Deps{
			TaskMTime: func(string) (int64, bool) { return pinnedMTime, true },
			Alive: func(string) *bool {
				aliveCalls++
				live := true
				return &live
			},
		}
		rows := driveretained.EvaluateRetained(ledger, "R-2", now, func(string) string { return "parked" }, deps)
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(aliveCalls).To(gomega.Equal(1), "a carried row still gets one liveness check")
		gomega.Expect(rows[0].Carried).To(gomega.BeTrue())
		gomega.Expect(rows[0].Verdict).To(gomega.Equal("needs-step-4"))
		gomega.Expect(rows[0].ProbeRound).To(gomega.Equal("R-1"))
		gomega.Expect(rows[0].UnchangedSince).To(gomega.Equal(now.Unix() - 2*3600))
		gomega.Expect(rows[0].AgeSeconds).To(gomega.Equal(int64(2 * 3600)))
		gomega.Expect(rows[0].Suppression).To(gomega.Equal("already signalled"))

		rendered := driveretained.RenderRetained(rows, "R-2")
		gomega.Expect(rendered).To(gomega.ContainSubstring("round R-1"))
		gomega.Expect(rendered).To(gomega.ContainSubstring("carried: inputs unchanged for 2h — not re-probed"))
		gomega.Expect(rendered).NotTo(gomega.ContainSubstring("probe:"))
		gomega.Expect(driveretained.RenderAged(rows)).To(gomega.ContainSubstring("(none)"))
	})

	ginkgo.It("surfaces the orphan verdict on an unchanged row whose session died", func() {
		dir := ginkgo.GinkgoT().TempDir()
		taskFile := writeTask(dir, "task.md", inProgBody)
		now := time.Unix(pinnedNow, 0)
		fingerprint := "mtime=1700000000 status=in_progress phase=execution open_boxes=3 bucket=parked"
		entry := newEntry(taskFile, fingerprint, now.Unix()-2*3600)
		ledger := &driveretained.Ledger{Entries: []driveretained.Entry{entry}}
		dead := false
		deps := driveretained.Deps{
			TaskMTime: func(string) (int64, bool) { return pinnedMTime, true },
			Alive:     func(string) *bool { return &dead },
		}
		rows := driveretained.EvaluateRetained(ledger, "R-2", now, func(string) string { return "parked" }, deps)
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Carried).To(gomega.BeFalse())
		gomega.Expect(rows[0].Verdict).To(gomega.Equal("blocked"))
		gomega.Expect(rows[0].Probe).To(gomega.ContainSubstring("orphan: task in_progress with open boxes, session absent from registry"))
		gomega.Expect(rows[0].Suppression).To(gomega.Equal("signalled"))
		gomega.Expect(rows[0].ProbeRound).To(gomega.Equal("R-2"))
		gomega.Expect(rows[0].UnchangedSince).To(gomega.Equal(entry.UnchangedSince))

		// The next round with the same observation carries it instead of re-signalling.
		next := entry
		next.ReprobeVerdict = rows[0].ReprobeVerdict
		next.ReprobeProbe = rows[0].ReprobeProbe
		next.ProbeInputs = rows[0].ProbeInputs
		next.ProbeRound = rows[0].ProbeRound
		next.UnchangedSince = rows[0].UnchangedSince
		rows = driveretained.EvaluateRetained(&driveretained.Ledger{Entries: []driveretained.Entry{next}},
			"R-3", now, func(string) string { return "parked" }, deps)
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Carried).To(gomega.BeTrue())
		gomega.Expect(rows[0].Verdict).To(gomega.Equal("blocked"))
		gomega.Expect(rows[0].Suppression).To(gomega.Equal("already signalled"))
	})

	ginkgo.It("re-probes a row whose mtime changed, and its probe line carries the new inputs", func() {
		dir := ginkgo.GinkgoT().TempDir()
		taskFile := writeTask(dir, "task.md", inProgBody)
		now := time.Unix(pinnedNow, 0)
		fingerprint := "mtime=1700000000 status=in_progress phase=execution open_boxes=3 bucket=parked"
		ledger := &driveretained.Ledger{
			Entries: []driveretained.Entry{newEntry(taskFile, fingerprint, now.Unix()-2*3600)},
		}
		aliveCalls := 0
		deps := driveretained.Deps{
			TaskMTime: func(string) (int64, bool) { return pinnedMTime + 99, true },
			Alive: func(string) *bool {
				aliveCalls++
				live := true
				return &live
			},
		}
		rows := driveretained.EvaluateRetained(ledger, "R-2", now, func(string) string { return "parked" }, deps)
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(aliveCalls).To(gomega.Equal(1), "the changed row is probed once")
		gomega.Expect(rows[0].Carried).To(gomega.BeFalse())
		gomega.Expect(rows[0].ProbeRound).To(gomega.Equal("R-2"))
		gomega.Expect(rows[0].UnchangedSince).To(gomega.Equal(now.Unix()))
		gomega.Expect(rows[0].ProbeInputs).To(gomega.Equal(
			"mtime=1700000099 status=in_progress phase=execution open_boxes=3 bucket=parked"))
		rendered := driveretained.RenderRetained(rows, "R-2")
		gomega.Expect(rendered).To(gomega.ContainSubstring(
			"probe: claude-wrapper drive-retained reprobe → " + liveProbe +
				" · inputs: mtime=1700000099 status=in_progress phase=execution open_boxes=3 bucket=parked · round R-2"))
	})

	ginkgo.It("re-probes a row whose digest bucket changed", func() {
		dir := ginkgo.GinkgoT().TempDir()
		taskFile := writeTask(dir, "task.md", inProgBody)
		now := time.Unix(pinnedNow, 0)
		fingerprint := "mtime=1700000000 status=in_progress phase=execution open_boxes=3 bucket=parked"
		ledger := &driveretained.Ledger{
			Entries: []driveretained.Entry{newEntry(taskFile, fingerprint, now.Unix()-2*3600)},
		}
		deps := driveretained.Deps{
			TaskMTime: func(string) (int64, bool) { return pinnedMTime, true },
			Alive:     func(string) *bool { live := true; return &live },
		}
		rows := driveretained.EvaluateRetained(ledger, "R-2", now, func(string) string { return "absent" }, deps)
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Carried).To(gomega.BeFalse())
		gomega.Expect(rows[0].ProbeInputs).To(gomega.ContainSubstring("bucket=absent"))
	})

	ginkgo.It("surfaces a 25 h unchanged row by age and not a 1 h row", func() {
		raw, err := os.ReadFile("testdata/aged_ledger.json")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var ledger driveretained.Ledger
		gomega.Expect(json.Unmarshal(raw, &ledger)).To(gomega.Succeed())
		tmpDir := ginkgo.GinkgoT().TempDir()
		entries := make([]driveretained.Entry, 0, len(ledger.Entries))
		for _, entry := range ledger.Entries {
			entry.TaskFile = strings.ReplaceAll(entry.TaskFile, "__TMP__", tmpDir)
			writeTask(tmpDir, filepath.Base(entry.TaskFile),
				"---\nstatus: in_progress\nphase: execution\n---\n\n# Success Criteria\n\n- [ ] a\n- [ ] b\n")
			entries = append(entries, entry)
		}
		ledger.Entries = entries
		now := time.Unix(pinnedNow, 0)
		jsonOut := filepath.Join(tmpDir, "drive-retained.json")
		deps := driveretained.Deps{
			ReadLedger: func(string) (*driveretained.Ledger, string) { return &ledger, "" },
			TaskMTime:  func(string) (int64, bool) { return pinnedMTime, true },
			Alive:      func(string) *bool { live := true; return &live },
			Now:        func() time.Time { return now },
			WaitsRunner: func([]string) ([]byte, error) {
				return []byte("[]"), nil
			},
			Probe: probeFor("merged"),
		}
		var stdout, stderr bytes.Buffer
		code := driveretained.Run([]string{"render", "--json-out", jsonOut}, &stdout, &stderr, deps)
		gomega.Expect(code).To(gomega.Equal(0), stderr.String())
		out := stdout.String()
		agedStart := strings.Index(out, "AGED —")
		gomega.Expect(agedStart).NotTo(gomega.Equal(-1))
		reprobedStart := strings.Index(out, "REPROBED —")
		gomega.Expect(reprobedStart).To(gomega.BeNumerically(">", agedStart))
		agedBlock := out[agedStart:reprobedStart]
		agedLines := make([]string, 0)
		for _, line := range strings.Split(agedBlock, "\n") {
			if strings.HasPrefix(line, "  ") && strings.TrimSpace(line) != "(none)" {
				agedLines = append(agedLines, line)
			}
		}
		gomega.Expect(agedLines).To(gomega.HaveLen(1))
		gomega.Expect(agedLines[0]).To(gomega.ContainSubstring("Aged Twenty Five Hours"))
		gomega.Expect(agedLines[0]).To(gomega.ContainSubstring("unchanged 25h"))
		gomega.Expect(agedLines[0]).To(gomega.ContainSubstring("last verdict blocked → needs-step-4"))
		gomega.Expect(agedBlock).NotTo(gomega.ContainSubstring("Aged One Hour"))
		gomega.Expect(out).To(gomega.ContainSubstring("carried: inputs unchanged for 25h — not re-probed"))
		payload, err := os.ReadFile(jsonOut)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(strings.Count(string(payload), `"carried": true`)).To(gomega.Equal(2))
	})

	ginkgo.It("still probes a changed row to finished so step 1b reaps it", func() {
		dir := ginkgo.GinkgoT().TempDir()
		taskFile := writeTask(dir, "task.md", "---\nstatus: completed\nphase: done\n---\n\n# Success Criteria\n\n- [x] a\n")
		now := time.Unix(pinnedNow, 0)
		entry := newEntry(taskFile, "", 0)
		entry.UnchangedSince = 0
		ledger := &driveretained.Ledger{Entries: []driveretained.Entry{entry}}
		deps := driveretained.Deps{
			TaskMTime: func(string) (int64, bool) { return pinnedMTime, true },
			Alive:     func(string) *bool { live := true; return &live },
		}
		rows := driveretained.EvaluateRetained(ledger, "R-2", now, func(string) string { return "none" }, deps)
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Carried).To(gomega.BeFalse())
		gomega.Expect(rows[0].Verdict).To(gomega.Equal("finished"))
		gomega.Expect(driveretained.RenderRetained(rows, "R-2")).To(gomega.ContainSubstring("→ finished"))
	})

	ginkgo.It("reads the digest bucket from --digest and re-probes when the digest is unreadable", func() {
		dir := ginkgo.GinkgoT().TempDir()
		taskFile := writeTask(dir, "task.md", inProgBody)
		now := time.Unix(pinnedNow, 0)
		fingerprint := "mtime=1700000000 status=in_progress phase=execution open_boxes=3 bucket=parked"
		round := "R-1"
		ledger := &driveretained.Ledger{
			Round:   &round,
			Entries: []driveretained.Entry{newEntry(taskFile, fingerprint, now.Unix()-600)},
		}
		digestPath := filepath.Join(dir, "round.render")
		gomega.Expect(os.WriteFile(digestPath, []byte(
			"CLASSIFICATION  1 classified · parked=1\n  Task A [aaaa1111] · parked\n"), 0o600)).To(gomega.Succeed())
		deps := driveretained.Deps{
			ReadLedger:  func(string) (*driveretained.Ledger, string) { return ledger, "" },
			TaskMTime:   func(string) (int64, bool) { return pinnedMTime, true },
			Alive:       func(string) *bool { live := true; return &live },
			Now:         func() time.Time { return now },
			WaitsRunner: func([]string) ([]byte, error) { return []byte("[]"), nil },
			Probe:       probeFor("merged"),
		}
		var stdout, stderr bytes.Buffer
		code := driveretained.Run([]string{"render", "--round", "R-2", "--digest", digestPath}, &stdout, &stderr, deps)
		gomega.Expect(code).To(gomega.Equal(0), stderr.String())
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("carried: inputs unchanged for 10m — not re-probed"))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("round R-1"))

		// A digest without CLASSIFICATION is unreadable, so the bucket is not
		// silently treated as unchanged: the row is re-probed with bucket=unreadable.
		badDigest := filepath.Join(dir, "bad.render")
		gomega.Expect(os.WriteFile(badDigest, []byte("DIGEST x · 0 sessions\n"), 0o600)).To(gomega.Succeed())
		aliveCalls := 0
		deps.Alive = func(string) *bool {
			aliveCalls++
			live := true
			return &live
		}
		stdout.Reset()
		stderr.Reset()
		code = driveretained.Run([]string{"render", "--round", "R-2", "--digest", badDigest}, &stdout, &stderr, deps)
		gomega.Expect(code).To(gomega.Equal(0), stderr.String())
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("digest unreadable"))
		gomega.Expect(aliveCalls).To(gomega.Equal(1))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("bucket=unreadable"))

		// A persisted bucket=unreadable fingerprint must not become a stable
		// carried state on the next round: it is re-probed again.
		persisted := newEntry(taskFile,
			"mtime=1700000000 status=in_progress phase=execution open_boxes=3 bucket=unreadable",
			now.Unix()-600)
		persisted.ProbeRound = "R-2"
		ledger.Entries = []driveretained.Entry{persisted}
		stdout.Reset()
		stderr.Reset()
		code = driveretained.Run([]string{"render", "--round", "R-3", "--digest", badDigest}, &stdout, &stderr, deps)
		gomega.Expect(code).To(gomega.Equal(0), stderr.String())
		gomega.Expect(aliveCalls).To(gomega.Equal(2))
		gomega.Expect(stdout.String()).NotTo(gomega.ContainSubstring("carried:"))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("bucket=unreadable · round R-3"))
	})

	ginkgo.It("renders UNKNOWN on an unreadable wait-reprobe input, never (none) or a zero count", func() {
		block := driveretained.RenderReprobed(
			func([]string) ([]byte, error) { return nil, errors.New("store unreadable") },
			probeFor("merged"),
		)
		gomega.Expect(block).To(gomega.ContainSubstring("UNKNOWN (wait-reprobe refused: store unreadable)"))
		gomega.Expect(block).NotTo(gomega.ContainSubstring("(none)"))
		gomega.Expect(block).NotTo(gomega.ContainSubstring("0 declared"))
	})
})
