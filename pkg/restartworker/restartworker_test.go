// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package restartworker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const testSessionID = "aaaa1111-0000-0000-0000-000000000001"

type goldenCase struct {
	Name     string   `json:"name"`
	Argv     []string `json:"argv"`
	Registry struct {
		Readable bool             `json:"readable"`
		Records  []map[string]any `json:"records"`
	} `json:"registry"`
	Holds  map[string]any `json:"holds"`
	Expect struct {
		Stdout   string `json:"stdout"`
		ExitCode int    `json:"exit_code"`
	} `json:"expect"`
}

func writeJSONFile(path string, value any) {
	body, err := json.Marshal(value)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(os.WriteFile(path, body, 0o600)).To(gomega.Succeed())
}

// fixture writes the registry records and the hold store into a temp dir and points the
// env seams at them.
func fixture(records []map[string]any, readable bool, holds map[string]any) {
	dir := ginkgo.GinkgoT().TempDir()
	sessions := filepath.Join(dir, "sessions")
	if readable {
		gomega.Expect(os.MkdirAll(sessions, 0o755)).To(gomega.Succeed())
		for index, record := range records {
			writeJSONFile(filepath.Join(sessions, fmt.Sprintf("%d.json", index)), record)
		}
	} else {
		gomega.Expect(os.WriteFile(sessions, []byte("not a directory"), 0o600)).To(gomega.Succeed())
	}
	holdsPath := filepath.Join(dir, "holds.json")
	writeJSONFile(holdsPath, holds)
	ginkgo.GinkgoT().Setenv("SUPERVISOR_SESSIONS_DIR", sessions)
	ginkgo.GinkgoT().Setenv("SUPERVISOR_SESSION_HOLDS", holdsPath)
}

func run(argv ...string) (string, int) {
	var out bytes.Buffer
	code := Run(context.Background(), argv, &out, &bytes.Buffer{})
	return out.String(), code
}

func decode(stdout string) map[string]any {
	var payload map[string]any
	gomega.Expect(json.Unmarshal([]byte(stdout), &payload)).To(gomega.Succeed())
	return payload
}

var _ = ginkgo.Describe("Run — Python parity", func() {
	ginkgo.It("replays every captured Python invocation verbatim", func() {
		body, err := os.ReadFile(filepath.Join("testdata", "golden.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var cases []goldenCase
		gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
		gomega.Expect(cases).NotTo(gomega.BeEmpty())
		for _, tc := range cases {
			fixture(tc.Registry.Records, tc.Registry.Readable, tc.Holds)
			stdout, code := run(tc.Argv...)
			gomega.Expect(code).To(gomega.Equal(tc.Expect.ExitCode), tc.Name)
			gomega.Expect(stdout).To(gomega.Equal(tc.Expect.Stdout), tc.Name)
		}
	})

	ginkgo.It("covers every refusal token the entry point can print", func() {
		body, err := os.ReadFile(filepath.Join("testdata", "golden.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var cases []goldenCase
		gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
		tokens := map[string]bool{}
		for _, tc := range cases {
			tokens[tc.Name] = true
		}
		for _, token := range []string{
			"would-restart",
			"unknown-session-id",
			"ambiguous-pid",
			"busy-target",
			"held-session",
			"cannot-tell",
			"restart-not-here",
			"missing-session-id",
		} {
			gomega.Expect(tokens).To(gomega.HaveKey(token))
		}
	})
})

var _ = ginkgo.Describe("Run — consumer queries", func() {
	ginkgo.It("--entries returns the registry records", func() {
		fixture([]map[string]any{
			{"sessionId": testSessionID, "status": "idle", "pid": 999999999},
		}, true, map[string]any{"holds": map[string]any{}})
		stdout, code := run("--entries")
		gomega.Expect(code).To(gomega.Equal(0))
		payload := decode(stdout)
		gomega.Expect(payload["ok"]).To(gomega.BeTrue())
		entries, ok := payload["entries"].([]any)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(entries).To(gomega.HaveLen(1))
		row, ok := entries[0].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(row["path"]).To(gomega.HaveSuffix("0.json"))
		record, ok := row["record"].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(record["sessionId"]).To(gomega.Equal(testSessionID))
	})

	ginkgo.It("--entries answers ok=false on an unreadable registry", func() {
		fixture(nil, false, map[string]any{"holds": map[string]any{}})
		stdout, code := run("--entries")
		gomega.Expect(code).To(gomega.Equal(0))
		payload := decode(stdout)
		gomega.Expect(payload["ok"]).To(gomega.BeFalse())
	})

	ginkgo.It("--resolve-owned returns the single claimant as owned", func() {
		fixture([]map[string]any{
			{"sessionId": testSessionID, "status": "idle", "pid": 999999999},
		}, true, map[string]any{"holds": map[string]any{}})
		stdout, code := run("--resolve-owned", testSessionID)
		gomega.Expect(code).To(gomega.Equal(0))
		payload := decode(stdout)
		gomega.Expect(payload["ok"]).To(gomega.BeTrue())
		gomega.Expect(payload["kind"]).To(gomega.Equal("owned"))
		gomega.Expect(payload["path"]).To(gomega.HaveSuffix("0.json"))
	})

	ginkgo.It("--resolve-owned returns ambiguous for two dead claimants", func() {
		fixture([]map[string]any{
			{"sessionId": testSessionID, "status": "idle", "pid": 999999999},
			{"sessionId": testSessionID, "status": "idle", "pid": 999999998},
		}, true, map[string]any{"holds": map[string]any{}})
		stdout, code := run("--resolve-owned", testSessionID)
		gomega.Expect(code).To(gomega.Equal(0))
		payload := decode(stdout)
		gomega.Expect(payload["kind"]).To(gomega.Equal("ambiguous"))
		matches, ok := payload["matches"].([]any)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(matches).To(gomega.HaveLen(2))
	})

	ginkgo.It("--resolve-owned returns none when no entry claims the id", func() {
		fixture([]map[string]any{
			{"sessionId": "another-id", "status": "idle", "pid": 999999999},
		}, true, map[string]any{"holds": map[string]any{}})
		stdout, code := run("--resolve-owned", testSessionID)
		gomega.Expect(code).To(gomega.Equal(0))
		payload := decode(stdout)
		gomega.Expect(payload["kind"]).To(gomega.Equal("none"))
	})

	ginkgo.It("--find-target returns found, ambiguous and none", func() {
		fixture([]map[string]any{
			{"sessionId": testSessionID, "status": "idle", "pid": 999999999},
		}, true, map[string]any{"holds": map[string]any{}})
		stdout, _ := run("--find-target", testSessionID)
		gomega.Expect(decode(stdout)["kind"]).To(gomega.Equal("found"))

		fixture([]map[string]any{
			{"sessionId": testSessionID, "status": "idle", "pid": 999999999},
			{"sessionId": testSessionID, "status": "idle", "pid": 999999998},
		}, true, map[string]any{"holds": map[string]any{}})
		stdout, _ = run("--find-target", testSessionID)
		payload := decode(stdout)
		gomega.Expect(payload["kind"]).To(gomega.Equal("ambiguous"))
		matches, ok := payload["matches"].([]any)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(matches).To(gomega.HaveLen(2))

		fixture([]map[string]any{
			{"sessionId": "another-id", "status": "idle", "pid": 999999999},
		}, true, map[string]any{"holds": map[string]any{}})
		stdout, _ = run("--find-target", testSessionID)
		gomega.Expect(decode(stdout)["kind"]).To(gomega.Equal("none"))
	})

	ginkgo.It("--held-reason answers held with the reason, and not-held otherwise", func() {
		fixture(nil, true, map[string]any{
			"holds": map[string]any{testSessionID: map[string]any{"reason": "operator parked"}},
		})
		stdout, code := run("--held-reason", testSessionID)
		gomega.Expect(code).To(gomega.Equal(0))
		payload := decode(stdout)
		gomega.Expect(payload["held"]).To(gomega.BeTrue())
		gomega.Expect(payload["reason"]).To(gomega.Equal("operator parked"))

		fixture(nil, true, map[string]any{"holds": map[string]any{}})
		stdout, code = run("--held-reason", testSessionID)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(decode(stdout)["held"]).To(gomega.BeFalse())
	})

	ginkgo.It("accepts --sessions-dir=DIR as well as the separate form", func() {
		fixture([]map[string]any{
			{"sessionId": testSessionID, "status": "idle", "pid": 999999999},
		}, true, map[string]any{"holds": map[string]any{}})
		dir := os.Getenv("SUPERVISOR_SESSIONS_DIR")
		for _, argv := range [][]string{
			{"--find-target", testSessionID, "--sessions-dir=" + dir},
			{"--find-target", testSessionID, "--sessions-dir", dir},
			{"--resolve-owned", testSessionID, "--sessions-dir", dir},
			{"--entries", "--sessions-dir", dir},
		} {
			stdout, code := run(argv...)
			gomega.Expect(code).To(gomega.Equal(0), argv)
			payload := decode(stdout)
			gomega.Expect(payload["ok"]).To(gomega.BeTrue(), argv)
			gomega.Expect(payload["kind"] == "found" || payload["kind"] == "owned" ||
				payload["entries"] != nil).To(gomega.BeTrue(), argv)
		}
	})
})
