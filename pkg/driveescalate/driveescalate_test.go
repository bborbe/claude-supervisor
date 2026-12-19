// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package driveescalate_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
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

func normalizeJSONValue(raw json.RawMessage) any {
	var out any
	gomega.Expect(json.Unmarshal(raw, &out)).To(gomega.Succeed())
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
			switch fn {
			case "observable_key":
				var record map[string]any
				gomega.Expect(json.Unmarshal(row["record"], &record)).To(gomega.Succeed())
				var want string
				gomega.Expect(json.Unmarshal(row["want"], &want)).To(gomega.Succeed())
				gomega.Expect(driveescalate.ObservableKey(record)).To(gomega.Equal(want), name)
			case "card_payload":
				var r map[string]any
				gomega.Expect(json.Unmarshal(row["row"], &r)).To(gomega.Succeed())
				var threshold int
				gomega.Expect(json.Unmarshal(row["threshold"], &threshold)).To(gomega.Succeed())
				var want string
				gomega.Expect(json.Unmarshal(row["want"], &want)).To(gomega.Succeed())
				gomega.Expect(driveescalate.CardPayload(r, threshold)).To(gomega.Equal(want), name)
			case "card_options":
				var want []string
				gomega.Expect(json.Unmarshal(row["want"], &want)).To(gomega.Succeed())
				gomega.Expect(driveescalate.CardOptions()).To(gomega.Equal(want), name)
			case "disposition":
				var record, store map[string]any
				gomega.Expect(json.Unmarshal(row["record"], &record)).To(gomega.Succeed())
				gomega.Expect(json.Unmarshal(row["store"], &store)).To(gomega.Succeed())
				var now float64
				gomega.Expect(json.Unmarshal(row["now"], &now)).To(gomega.Succeed())
				var threshold int
				gomega.Expect(json.Unmarshal(row["threshold"], &threshold)).To(gomega.Succeed())
				var alive *bool
				gomega.Expect(json.Unmarshal(row["alive"], &alive)).To(gomega.Succeed())
				got := driveescalate.Disposition(record, store, now, threshold, alive)
				gomega.Expect(normalizeJSON(got)).To(gomega.Equal(normalizeJSONValue(row["want"])), name)
			case "render_block":
				var rows []map[string]any
				gomega.Expect(json.Unmarshal(row["rows"], &rows)).To(gomega.Succeed())
				var threshold int
				gomega.Expect(json.Unmarshal(row["threshold"], &threshold)).To(gomega.Succeed())
				var want string
				gomega.Expect(json.Unmarshal(row["want"], &want)).To(gomega.Succeed())
				gomega.Expect(driveescalate.RenderBlock(rows, threshold)).To(gomega.Equal(want), name)
			default:
				ginkgo.Fail("unknown fixture fn: " + fn)
			}
		}
		gomega.Expect(scanner.Err()).NotTo(gomega.HaveOccurred())
		gomega.Expect(count).To(gomega.BeNumerically(">=", 25))
	})

	ginkgo.It("matches the captured Python CLI output", func() {
		saved := time.Local
		time.Local = time.UTC
		defer func() { time.Local = saved }()

		body, err := os.ReadFile(cliGoldenPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var cases []map[string]json.RawMessage
		gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
		gomega.Expect(cases).NotTo(gomega.BeEmpty())
		for _, raw := range cases {
			runCLICase(raw)
		}
	})
})

type cliCase struct {
	Name        string
	Argv        []string
	Records     []map[string]any
	Live        []string
	LiveReason  *string
	PostResults []string
	StoreText   *string
	JSONOut     bool
	RoundTag    *string
	Threshold   *int
	Want        map[string]json.RawMessage
}

func decodeCLICase(raw map[string]json.RawMessage) cliCase {
	var c cliCase
	gomega.Expect(json.Unmarshal(raw["name"], &c.Name)).To(gomega.Succeed())
	gomega.Expect(json.Unmarshal(raw["argv"], &c.Argv)).To(gomega.Succeed())
	if string(raw["records"]) != "null" {
		gomega.Expect(json.Unmarshal(raw["records"], &c.Records)).To(gomega.Succeed())
	}
	if string(raw["live"]) != "null" {
		gomega.Expect(json.Unmarshal(raw["live"], &c.Live)).To(gomega.Succeed())
	}
	gomega.Expect(json.Unmarshal(raw["live_reason"], &c.LiveReason)).To(gomega.Succeed())
	if string(raw["post_results"]) != "null" {
		gomega.Expect(json.Unmarshal(raw["post_results"], &c.PostResults)).To(gomega.Succeed())
	}
	gomega.Expect(json.Unmarshal(raw["store_text"], &c.StoreText)).To(gomega.Succeed())
	gomega.Expect(json.Unmarshal(raw["json_out"], &c.JSONOut)).To(gomega.Succeed())
	gomega.Expect(json.Unmarshal(raw["round_tag"], &c.RoundTag)).To(gomega.Succeed())
	gomega.Expect(json.Unmarshal(raw["threshold"], &c.Threshold)).To(gomega.Succeed())
	gomega.Expect(json.Unmarshal(raw["want"], &c.Want)).To(gomega.Succeed())
	return c
}

func runCLICase(raw map[string]json.RawMessage) {
	c := decodeCLICase(raw)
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
		PostCard: func(row map[string]any, _ int) string {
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
	compareCLIResult(c, code, stdout.String(), stderr.String(), storePath, jsonPath, posts)
}

func compareCLIResult(
	c cliCase, code int, stdout, stderr, storePath, jsonPath string, posts []string,
) {
	var wantExit int
	gomega.Expect(json.Unmarshal(c.Want["exit"], &wantExit)).To(gomega.Succeed())
	var wantStdout, wantStderr string
	gomega.Expect(json.Unmarshal(c.Want["stdout"], &wantStdout)).To(gomega.Succeed())
	gomega.Expect(json.Unmarshal(c.Want["stderr"], &wantStderr)).To(gomega.Succeed())
	gomega.Expect(code).To(gomega.Equal(wantExit), c.Name+": exit")
	gomega.Expect(stdout).To(gomega.Equal(wantStdout), c.Name+": stdout")
	gotStderr := normalizeStderr(strings.ReplaceAll(stderr, storePath, "<STORE>"))
	gomega.Expect(gotStderr).To(gomega.Equal(normalizeStderr(wantStderr)), c.Name+": stderr")
	var wantPosts []string
	gomega.Expect(json.Unmarshal(c.Want["posts"], &wantPosts)).To(gomega.Succeed())
	gomega.Expect(posts).To(gomega.Equal(wantPosts), c.Name+": posts")
	if string(c.Want["store"]) != "null" {
		data, err := os.ReadFile(storePath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		wantStore := normalizeJSONValue(c.Want["store"])
		if text, ok := wantStore.(string); ok && text == "<unparseable>" {
			var discarded any
			gomega.Expect(json.Unmarshal(data, &discarded)).To(gomega.HaveOccurred(), c.Name+": store must stay unparseable")
		} else {
			var gotStore any
			gomega.Expect(json.Unmarshal(data, &gotStore)).To(gomega.Succeed())
			gomega.Expect(gotStore).To(gomega.Equal(wantStore), c.Name+": store")
		}
	}
	if string(c.Want["json"]) != "null" {
		data, err := os.ReadFile(jsonPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var gotJSON any
		gomega.Expect(json.Unmarshal(data, &gotJSON)).To(gomega.Succeed())
		gomega.Expect(gotJSON).To(gomega.Equal(normalizeJSONValue(c.Want["json"])), c.Name+": json")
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
		full = append(full, "--threshold-seconds", itoa(*flags.threshold))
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

func itoa(value int) string {
	data, _ := json.Marshal(value)
	return string(data)
}
