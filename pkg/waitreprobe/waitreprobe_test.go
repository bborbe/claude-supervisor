// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package waitreprobe_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/observablereprobe"
	"github.com/bborbe/claude-supervisor/pkg/waitreprobe"
)

func TestWaitReprobe(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Wait Reprobe Suite")
}

const (
	goldenPath    = "testdata/wait_reprobe_golden.jsonl"
	cliGoldenPath = "testdata/wait_reprobe_cli.json"
)

type wantRow struct {
	SessionID string  `json:"session_id"`
	Ends      string  `json:"ends"`
	Verdict   string  `json:"verdict"`
	Reason    string  `json:"reason"`
	Wait      string  `json:"wait"`
	Mechanism *string `json:"mechanism"`
}

type goldenRow struct {
	Name    string               `json:"name"`
	Fn      string               `json:"fn"`
	Records []waitreprobe.Record `json:"records"`
	Probe   string               `json:"probe"`
	Rows    []wantRow            `json:"rows"`
	Want    struct {
		Rows  []wantRow `json:"rows"`
		Block string    `json:"block"`
	} `json:"want"`
}

type cliCase struct {
	Name        string               `json:"name"`
	Argv        []string             `json:"argv"`
	ReaderError *string              `json:"reader_error"`
	Records     []waitreprobe.Record `json:"records"`
	Want        struct {
		Exit   int    `json:"exit"`
		Stdout string `json:"stdout"`
		Stderr string `json:"stderr"`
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

func normalizeRows(rows []waitreprobe.Row) []wantRow {
	out := make([]wantRow, 0, len(rows))
	for _, row := range rows {
		var mechanism *string
		if row.Mechanism != "" {
			value := row.Mechanism
			mechanism = &value
		}
		out = append(out, wantRow{
			SessionID: row.SessionID, Ends: row.Ends, Verdict: row.Verdict,
			Reason: row.Reason, Wait: row.Wait, Mechanism: mechanism,
		})
	}
	return out
}

var _ = ginkgo.Describe("wait-reprobe parity", func() {
	ginkgo.It("matches the captured Python reprobe and render_block output", func() {
		file, err := os.Open(goldenPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		defer file.Close()
		scanner := bufio.NewScanner(file)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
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
			case "reprobe":
				got := waitreprobe.Reprobe(row.Records, probeFor(row.Probe))
				gomega.Expect(normalizeRows(got)).To(gomega.Equal(row.Want.Rows), row.Name+": rows")
				gomega.Expect(waitreprobe.RenderBlock(got)).To(gomega.Equal(row.Want.Block), row.Name+": block")
			case "render_block":
				rows := make([]waitreprobe.Row, 0, len(row.Rows))
				for _, want := range row.Rows {
					mechanism := ""
					if want.Mechanism != nil {
						mechanism = *want.Mechanism
					}
					rows = append(rows, waitreprobe.Row{
						SessionID: want.SessionID, Ends: want.Ends, Verdict: want.Verdict,
						Reason: want.Reason, Wait: want.Wait, Mechanism: mechanism,
					})
				}
				gomega.Expect(waitreprobe.RenderBlock(rows)).To(gomega.Equal(row.Want.Block), row.Name+": block")
			default:
				ginkgo.Fail("unknown fixture fn: " + row.Fn)
			}
		}
		gomega.Expect(scanner.Err()).NotTo(gomega.HaveOccurred())
		gomega.Expect(count).To(gomega.BeNumerically(">=", 18))
	})

	ginkgo.It("matches the captured Python CLI output", func() {
		body, err := os.ReadFile(cliGoldenPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var cases []cliCase
		gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
		gomega.Expect(cases).NotTo(gomega.BeEmpty())
		for _, test := range cases {
			deps := waitreprobe.Deps{Probe: probeFor("merged")}
			switch {
			case test.ReaderError != nil:
				message := *test.ReaderError
				deps.Runner = func([]string) ([]byte, error) { return nil, errors.New(message) }
			case test.Records != nil:
				data, err := json.Marshal(test.Records)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				deps.Runner = func([]string) ([]byte, error) { return data, nil }
			default:
				deps.Runner = func([]string) ([]byte, error) { return nil, errors.New("no reader stubbed") }
			}
			var stdout, stderr bytes.Buffer
			code := waitreprobe.Run(test.Argv, &stdout, &stderr, deps)
			gomega.Expect(code).To(gomega.Equal(test.Want.Exit), test.Name+": exit")
			gomega.Expect(stdout.String()).To(gomega.Equal(test.Want.Stdout), test.Name+": stdout")
			gomega.Expect(stderr.String()).To(gomega.Equal(test.Want.Stderr), test.Name+": stderr")
		}
	})
})

var _ = ginkgo.Describe("no-python contract", func() {
	ginkgo.It("runs with python3 absent from PATH", func() {
		ginkgo.GinkgoT().Setenv("PATH", "")
		deps := waitreprobe.Deps{
			Runner: func([]string) ([]byte, error) { return []byte("[]"), nil },
			Probe:  probeFor("merged"),
		}
		var stdout, stderr bytes.Buffer
		code := waitreprobe.Run([]string{"render"}, &stdout, &stderr, deps)
		gomega.Expect(code).To(gomega.Equal(0), stderr.String())
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("REPROBED"))
	})
})

var _ = ginkgo.Describe("ReadWaits refusals", func() {
	ginkgo.It("refuses a non-list body", func() {
		_, err := waitreprobe.ReadWaits(func([]string) ([]byte, error) {
			return []byte(`{"not":"a list"}`), nil
		})
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("did not return a list"))
	})

	ginkgo.It("refuses a non-object element rather than shortening the block", func() {
		_, err := waitreprobe.ReadWaits(func([]string) ([]byte, error) {
			return []byte(`[{"session_id":"x"}, 7]`), nil
		})
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("non-object"))
	})

	ginkgo.It("refuses a non-zero reader", func() {
		_, err := waitreprobe.ReadWaits(func([]string) ([]byte, error) {
			return nil, errors.New("exit status 1")
		})
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("returns the records of a well-formed body", func() {
		records, err := waitreprobe.ReadWaits(func([]string) ([]byte, error) {
			return []byte(`[{"session_id":"x","ends":"y","verdict":"declared"}]`), nil
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(records).To(gomega.HaveLen(1))
		gomega.Expect(records[0].SessionID).To(gomega.Equal("x"))
		gomega.Expect(records[0].Ends).To(gomega.Equal("y"))
	})
})

var _ = ginkgo.Describe("expired waits are dropped before probing", func() {
	ginkgo.It("does not probe an expired record and keeps every declared one", func() {
		records := []waitreprobe.Record{
			{SessionID: "aaaa1111-0000-0000-0000-000000000001", Ends: "bborbe/nuke#1", Verdict: "expired"},
			{SessionID: "bbbb2222-0000-0000-0000-000000000002", Ends: "bborbe/nuke#2", Verdict: "expired"},
			{SessionID: "cccc3333-0000-0000-0000-000000000003", Ends: "bborbe/nuke#3", Verdict: "declared"},
		}
		probed := make([]int, 0)
		rows, dropped := waitreprobe.ReprobeWithDropped(records, func(repo string, pr int) (map[string]any, error) {
			probed = append(probed, pr)
			return map[string]any{"state": "MERGED", "reviewDecision": "APPROVED", "mergeStateStatus": "UNKNOWN"}, nil
		})
		gomega.Expect(dropped).To(gomega.Equal(2))
		gomega.Expect(probed).To(gomega.Equal([]int{3}), "expired records are not probed")
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].SessionID).To(gomega.Equal("cccc3333-0000-0000-0000-000000000003"))
		block := waitreprobe.RenderBlockWithDropped(rows, dropped)
		gomega.Expect(block).To(gomega.ContainSubstring("[cccc3333-000] declared · resumed"))
		gomega.Expect(block).NotTo(gomega.ContainSubstring(" expired · "))
		gomega.Expect(block).To(gomega.ContainSubstring("2 expired dropped"))
	})

	ginkgo.It("renders (none) with the dropped count when every record is expired", func() {
		rows, dropped := waitreprobe.ReprobeWithDropped([]waitreprobe.Record{
			{SessionID: "aaaa1111-0000-0000-0000-000000000001", Ends: "bborbe/nuke#1", Verdict: "expired"},
		}, probeFor("merged"))
		gomega.Expect(rows).To(gomega.BeEmpty())
		gomega.Expect(dropped).To(gomega.Equal(1))
		block := waitreprobe.RenderBlockWithDropped(rows, dropped)
		gomega.Expect(block).To(gomega.ContainSubstring("(none)"))
		gomega.Expect(block).To(gomega.ContainSubstring("1 expired dropped"))
		gomega.Expect(block).NotTo(gomega.ContainSubstring(" expired · "))
	})
})
