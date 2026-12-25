// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package driveescalate_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/driveescalate"
)

func TestDriveEscalate(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Drive Escalate Suite")
}

const (
	goldenPath    = "testdata/drive_escalate_golden.jsonl"
	cliGoldenPath = "testdata/drive_escalate_cli.json"
)

func normalizeJSON(value any) any {
	data, err := json.Marshal(value)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var out any
	gomega.Expect(json.Unmarshal(data, &out)).To(gomega.Succeed())
	return out
}

var parsedNowRe = regexp.MustCompile(`cannot be parsed \(.*\)`)

func normalizeStderr(text string) string {
	return parsedNowRe.ReplaceAllString(text, "cannot be parsed (<ERR>)")
}

var _ = ginkgo.Describe("drive-escalate parity", func() {
	ginkgo.It("matches the captured Python pure-function output", func() {
		saved := time.Local
		time.Local = time.UTC
		defer func() { time.Local = saved }()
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
			var row map[string]json.RawMessage
			gomega.Expect(json.Unmarshal([]byte(line), &row)).To(gomega.Succeed())
			var name, fn string
			gomega.Expect(json.Unmarshal(row["name"], &name)).To(gomega.Succeed())
			gomega.Expect(json.Unmarshal(row["fn"], &fn)).To(gomega.Succeed())
			raw := func(key string) json.RawMessage { return row[key] }
			switch fn {
			case "observable_key":
				var record map[string]any
				gomega.Expect(json.Unmarshal(raw("record"), &record)).To(gomega.Succeed())
				var want string
				gomega.Expect(json.Unmarshal(raw("want"), &want)).To(gomega.Succeed())
				gomega.Expect(driveescalate.ObservableKey(record)).To(gomega.Equal(want), name)
			case "card_payload":
				var r map[string]any
				gomega.Expect(json.Unmarshal(raw("row"), &r)).To(gomega.Succeed())
				var threshold int
				gomega.Expect(json.Unmarshal(raw("threshold"), &threshold)).To(gomega.Succeed())
				var want string
				gomega.Expect(json.Unmarshal(raw("want"), &want)).To(gomega.Succeed())
				gomega.Expect(driveescalate.CardPayload(r, threshold)).To(gomega.Equal(want), name)
			case "card_options":
				var want []string
				gomega.Expect(json.Unmarshal(raw("want"), &want)).To(gomega.Succeed())
				gomega.Expect(driveescalate.CardOptions()).To(gomega.Equal(want), name)
			case "disposition":
				var record, store map[string]any
				gomega.Expect(json.Unmarshal(raw("record"), &record)).To(gomega.Succeed())
				gomega.Expect(json.Unmarshal(raw("store"), &store)).To(gomega.Succeed())
				var now float64
				gomega.Expect(json.Unmarshal(raw("now"), &now)).To(gomega.Succeed())
				var threshold int
				gomega.Expect(json.Unmarshal(raw("threshold"), &threshold)).To(gomega.Succeed())
				var alive *bool
				gomega.Expect(json.Unmarshal(raw("alive"), &alive)).To(gomega.Succeed())
				got := driveescalate.Disposition(record, store, now, threshold, alive)
				var want any
				gomega.Expect(json.Unmarshal(raw("want"), &want)).To(gomega.Succeed())
				gomega.Expect(normalizeJSON(got)).To(gomega.Equal(want), name)
			case "render_block":
				var rows []map[string]any
				gomega.Expect(json.Unmarshal(raw("rows"), &rows)).To(gomega.Succeed())
				var threshold int
				gomega.Expect(json.Unmarshal(raw("threshold"), &threshold)).To(gomega.Succeed())
				var want string
				gomega.Expect(json.Unmarshal(raw("want"), &want)).To(gomega.Succeed())
				gomega.Expect(driveescalate.RenderBlock(rows, threshold)).To(gomega.Equal(want), name)
			default:
				ginkgo.Fail("unknown fixture fn: " + fn)
			}
		}
		gomega.Expect(scanner.Err()).NotTo(gomega.HaveOccurred())
		gomega.Expect(count).To(gomega.BeNumerically(">=", 28))
	})

	ginkgo.It("matches the captured Python CLI output", func() {
		saved := time.Local
		time.Local = time.UTC
		defer func() { time.Local = saved }()
		body, err := os.ReadFile(cliGoldenPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var cases []cliCase
		gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
		gomega.Expect(cases).NotTo(gomega.BeEmpty())
		for _, c := range cases {
			runCLICase(c)
		}
	})
})

type cliCase struct {
	Name        string           `json:"name"`
	Argv        []string         `json:"argv"`
	Records     []map[string]any `json:"records"`
	Live        []string         `json:"live"`
	LiveReason  *string          `json:"live_reason"`
	PostResults []string         `json:"post_results"`
	StoreText   *string          `json:"store_text"`
	JSONOut     bool             `json:"json_out"`
	RoundTag    *string          `json:"round_tag"`
	Threshold   *int             `json:"threshold"`
	Want        struct {
		Exit   int      `json:"exit"`
		Stdout string   `json:"stdout"`
		Stderr string   `json:"stderr"`
		Store  any      `json:"store"`
		JSON   any      `json:"json"`
		Posts  []string `json:"posts"`
	} `json:"want"`
}

func runCLICase(c cliCase) {
	dir := ginkgo.GinkgoT().TempDir()
	storePath := filepath.Join(dir, "waits.json")
	if c.StoreText != nil {
		gomega.Expect(os.WriteFile(storePath, []byte(*c.StoreText), 0o600)).To(gomega.Succeed())
	}
	jsonPath := filepath.Join(dir, "rows.json")
	posts := make([]string, 0, 2)
	results := append([]string(nil), c.PostResults...)
	if c.PostResults == nil {
		results = []string{"ITEM1"}
	}
	deps := driveescalate.Deps{
		ReadWaits: func() ([]map[string]any, string) {
			if c.Records == nil {
				return nil, "store unreadable"
			}
			return c.Records, ""
		},
		LiveSessions: func() (map[string]bool, string) {
			if c.LiveReason != nil {
				return nil, *c.LiveReason
			}
			ids := map[string]bool{}
			for _, id := range c.Live {
				ids[id] = true
			}
			return ids, ""
		},
		PostCard: func(row map[string]any, _ int, _ string) string {
			sid, _ := row["session_id"].(string)
			posts = append(posts, sid)
			if len(results) == 0 {
				return ""
			}
			next := results[0]
			results = results[1:]
			return next
		},
	}
	full := appendRenderFlags(append([]string(nil), c.Argv...), renderFlags{
		storePath: storePath, jsonOut: c.JSONOut, jsonPath: jsonPath,
		roundTag: c.RoundTag, threshold: c.Threshold,
	})
	var stdout, stderr bytes.Buffer
	code := driveescalate.Run(full, &stdout, &stderr, deps)
	gomega.Expect(code).To(gomega.Equal(c.Want.Exit), c.Name+": exit")
	gomega.Expect(stdout.String()).To(gomega.Equal(c.Want.Stdout), c.Name+": stdout")
	gotStderr := normalizeStderr(strings.ReplaceAll(stderr.String(), storePath, "<STORE>"))
	gomega.Expect(gotStderr).To(gomega.Equal(normalizeStderr(c.Want.Stderr)), c.Name+": stderr")
	gomega.Expect(posts).To(gomega.Equal(c.Want.Posts), c.Name+": posts")
	if c.Want.Store != nil {
		data, err := os.ReadFile(storePath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		if text, ok := c.Want.Store.(string); ok && text == "<unparseable>" {
			var discarded any
			gomega.Expect(json.Unmarshal(data, &discarded)).To(gomega.HaveOccurred(), c.Name+": store")
		} else {
			var got any
			gomega.Expect(json.Unmarshal(data, &got)).To(gomega.Succeed())
			gomega.Expect(got).To(gomega.Equal(c.Want.Store), c.Name+": store")
		}
	}
	if c.Want.JSON != nil {
		data, err := os.ReadFile(jsonPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var got any
		gomega.Expect(json.Unmarshal(data, &got)).To(gomega.Succeed())
		gomega.Expect(got).To(gomega.Equal(c.Want.JSON), c.Name+": json")
	}
}

type renderFlags struct {
	storePath string
	jsonOut   bool
	jsonPath  string
	roundTag  *string
	threshold *int
}

func appendRenderFlags(full []string, flags renderFlags) []string {
	if len(full) == 0 || full[0] != "render" {
		return full
	}
	if !contains(full, "--store") {
		full = append(full, "--store", flags.storePath)
	}
	if flags.jsonOut && !contains(full, "--json-out") {
		full = append(full, "--json-out", flags.jsonPath)
	}
	if flags.roundTag != nil && !contains(full, "--round") {
		full = append(full, "--round", *flags.roundTag)
	}
	if flags.threshold != nil && !contains(full, "--threshold-seconds") {
		full = append(full, "--threshold-seconds", strconv.Itoa(*flags.threshold))
	}
	return full
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func writeScript(dir, name, body string) string {
	path := filepath.Join(dir, name)
	gomega.Expect(os.WriteFile(path, []byte(body), 0o700)).To(gomega.Succeed())
	return path
}

func runnerReturning(result driveescalate.RunnerResult) func([]string, time.Duration) driveescalate.RunnerResult {
	return func([]string, time.Duration) driveescalate.RunnerResult { return result }
}

var _ = ginkgo.Describe("drive-escalate seams", func() {
	ginkgo.It("ReadWaits refuses a non-zero reader, bad JSON and a non-list, and filters non-objects", func() {
		_, reason := driveescalate.ReadWaits(runnerReturning(driveescalate.RunnerResult{Exit: 1, Stderr: "boom"}))
		gomega.Expect(reason).To(gomega.Equal("boom"))
		_, reason = driveescalate.ReadWaits(runnerReturning(driveescalate.RunnerResult{Stdout: "{not json"}))
		gomega.Expect(reason).To(gomega.ContainSubstring("declared-wait emitted unparseable JSON:"))
		_, reason = driveescalate.ReadWaits(runnerReturning(driveescalate.RunnerResult{Stdout: `{"not":"a list"}`}))
		gomega.Expect(reason).To(gomega.Equal("declared-wait emitted dict, not a list"))
		records, reason := driveescalate.ReadWaits(runnerReturning(driveescalate.RunnerResult{Stdout: `[{"session_id":"x"}, 7, "s"]`}))
		gomega.Expect(reason).To(gomega.Equal(""))
		gomega.Expect(records).To(gomega.HaveLen(1))
	})

	ginkgo.It("LiveSessions skips the header, matches by 8-char prefix and refuses a failed list", func() {
		live, reason := driveescalate.LiveSessions(runnerReturning(driveescalate.RunnerResult{
			Stdout: "rows=1 registry_live=1 degraded=0\naaaaaaaa-0000-0000-0000-000000000001 DEGRADED\nshort\n"}))
		gomega.Expect(reason).To(gomega.Equal(""))
		gomega.Expect(live).To(gomega.HaveKey("aaaaaaaa-0000-0000-0000-000000000001"))
		gomega.Expect(live).NotTo(gomega.HaveKey("short"))
		_, reason = driveescalate.LiveSessions(runnerReturning(driveescalate.RunnerResult{Exit: 1, Stderr: "down"}))
		gomega.Expect(reason).To(gomega.Equal("down"))
		_, reason = driveescalate.LiveSessions(runnerReturning(driveescalate.RunnerResult{Err: errors.New("no binary")}))
		gomega.Expect(reason).To(gomega.ContainSubstring("liveness-oracle --list failed:"))
	})

	ginkgo.It("PostCard runs the ask script with the dedup key and parses ITEM_ID", func() {
		dir := ginkgo.GinkgoT().TempDir()
		argsFile := filepath.Join(dir, "args.txt")
		script := writeScript(dir, "ask.sh", "#!/bin/sh\nprintf '%s\\n' \"$@\" > "+argsFile+"\necho 'ITEM_ID: ITEM99'\n")
		row := map[string]any{
			"session_id":      "aaaaaaaa-0000-0000-0000-000000000001",
			"wait_observable": "PR #12 merged",
			"wait_since":      "2026-12-18T00:00:00+00:00",
			"key":             "1794246000.0|PR #12 merged",
		}
		gomega.Expect(driveescalate.PostCard(row, 86400, script)).To(gomega.Equal("ITEM99"))
		args, err := os.ReadFile(argsFile)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(string(args)).To(gomega.ContainSubstring("wait-escalation:aaaaaaaa:1794246000.0|PR #12 merged"))
		gomega.Expect(string(args)).To(gomega.ContainSubstring("keep waiting — the observable is still live"))
	})

	ginkgo.It("wires --declared-wait-script, --liveness-script and --attention-ask-script", func() {
		dir := ginkgo.GinkgoT().TempDir()
		reader := writeScript(dir, "reader.sh", "#!/bin/sh\n[ \"$1\" = \"--detail-json\" ] || exit 3\necho '[{\"session_id\":\"aaaaaaaa-0000-0000-0000-000000000001\",\"ts\":1794246000.0,\"ends\":\"PR #12 merged\"}]'\n")
		liveness := writeScript(dir, "liveness.sh", "#!/bin/sh\n[ \"$1\" = \"--list\" ] || exit 3\necho 'rows=1 registry_live=1 degraded=0'\necho 'aaaaaaaa-0000-0000-0000-000000000001'\n")
		ask := writeScript(dir, "ask.sh", "#!/bin/sh\necho 'ITEM_ID: ITEM7'\n")
		storePath := filepath.Join(dir, "waits.json")
		var stdout, stderr bytes.Buffer
		code := driveescalate.Run(
			[]string{"render", "--now", "1794336000", "--store", storePath,
				"--declared-wait-script", reader, "--liveness-script", liveness,
				"--attention-ask-script", ask},
			&stdout, &stderr, driveescalate.Deps{})
		gomega.Expect(code).To(gomega.Equal(0), stderr.String())
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("card: ITEM7"))
		var badOut, badErr bytes.Buffer
		gomega.Expect(driveescalate.Run([]string{"render", "--no-post=x"}, &badOut, &badErr, driveescalate.Deps{})).To(gomega.Equal(2))
		gomega.Expect(badErr.String()).To(gomega.ContainSubstring("argument --no-post: ignored explicit argument 'x'"))
	})

	ginkgo.It("cards a 25 h stale wait once and dedups the second run", func() {
		dir := ginkgo.GinkgoT().TempDir()
		storePath := filepath.Join(dir, "waits.json")
		const now = 1794336000.0
		records := []map[string]any{{
			"session_id": "aaaaaaaa-0000-0000-0000-000000000001",
			"ts":         now - 90000,
			"ends":       "PR #12 merged",
		}}
		posts := 0
		deps := driveescalate.Deps{
			ReadWaits: func() ([]map[string]any, string) { return records, "" },
			LiveSessions: func() (map[string]bool, string) {
				return map[string]bool{"aaaaaaaa-0000-0000-0000-000000000001": true}, ""
			},
			PostCard: func(map[string]any, int, string) string {
				posts++
				return "ITEM7"
			},
		}
		argv := []string{"render", "--now", "1794336000", "--store", storePath, "--round", "test"}

		var firstOut, firstErr bytes.Buffer
		code := driveescalate.Run(argv, &firstOut, &firstErr, deps)
		gomega.Expect(code).To(gomega.Equal(0), firstErr.String())
		gomega.Expect(posts).To(gomega.Equal(1))
		gomega.Expect(firstOut.String()).To(gomega.ContainSubstring("card: ITEM7"))
		newCardLines := func(out string) int {
			count := 0
			for _, line := range strings.Split(out, "\n") {
				if strings.Contains(line, "card: ") && !strings.Contains(line, "already carded") {
					count++
				}
			}
			return count
		}
		gomega.Expect(newCardLines(firstOut.String())).To(gomega.Equal(1), "the 25 h wait prints one stale-wait card line")

		var secondOut, secondErr bytes.Buffer
		code = driveescalate.Run(argv, &secondOut, &secondErr, deps)
		gomega.Expect(code).To(gomega.Equal(0), secondErr.String())
		gomega.Expect(posts).To(gomega.Equal(1), "the second run posts nothing")
		gomega.Expect(newCardLines(secondOut.String())).To(gomega.Equal(0), "dedup: no second card line")
		gomega.Expect(secondOut.String()).To(gomega.ContainSubstring("already carded"))
	})

})
