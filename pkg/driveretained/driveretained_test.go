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
	Want         struct {
		Exit    int     `json:"exit"`
		Stdout  string  `json:"stdout"`
		Stderr  string  `json:"stderr"`
		JSONOut *string `json:"json_out"`
	} `json:"want"`
}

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
				argv = append(argv, strings.ReplaceAll(arg, "__JSON_OUT__", jsonOutPath))
			}
			ledgerError := test.LedgerError
			alive := test.Alive
			waitsError := test.WaitsError
			waitsRecords := test.WaitsRecords
			deps := driveretained.Deps{
				ReadLedger: func(string) (*driveretained.Ledger, string) {
					if ledgerError != nil {
						return nil, *ledgerError
					}
					return ledger, ""
				},
				Alive: func(sid string) *bool { return alive[sid] },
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
