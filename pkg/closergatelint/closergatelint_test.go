// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package closergatelint_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/closergatelint"
)

// parityFixture is captured from `scripts/closer-gate-lint.py` by
// `testdata/cmdhelpers/capture_closer_gate_lint.py` before the Go port replaces
// the hook. The Python is the oracle: the two must not disagree about a row.
const parityFixture = "../../testdata/cmdhelpers/closer_gate_lint.json"

const fixtureDir = "../../scripts/tests/fixtures/closer-gate-lint"

type parityRecord struct {
	Decision *string `json:"decision"`
	Reason   *string `json:"reason"`
	Verb     *string `json:"verb"`
	Matched  *string `json:"matched"`
	Closer   *string `json:"closer"`
	Ends     *string `json:"ends"`
	Class    *string `json:"class"`
	Phrase   *string `json:"phrase"`
}

type parityVerdict struct {
	Exit   int          `json:"exit"`
	Stderr string       `json:"stderr"`
	Record parityRecord `json:"record"`
}

type parityFixtureRow struct {
	Fixture string `json:"fixture"`
	Env     string `json:"env"`
	parityVerdict
}

type parityCaseRow struct {
	Name      string            `json:"name"`
	Text      string            `json:"text"`
	Prefix    string            `json:"prefix"`
	Env       map[string]string `json:"env"`
	CardProbe *bool             `json:"card_probe"`
	parityVerdict
}

type parityStep struct {
	StopHookActive bool `json:"stop_hook_active"`
	parityVerdict
}

type paritySequenceRow struct {
	Name   string            `json:"name"`
	Text   string            `json:"text"`
	Prefix string            `json:"prefix"`
	Env    map[string]string `json:"env"`
	Steps  []parityStep      `json:"steps"`
}

type parityCorpus struct {
	Fixtures  []parityFixtureRow  `json:"fixtures"`
	Cases     []parityCaseRow     `json:"cases"`
	Sequences []paritySequenceRow `json:"sequences"`
}

func loadParityFixture() parityCorpus {
	body, err := os.ReadFile(parityFixture)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var fixture parityCorpus
	gomega.Expect(json.Unmarshal(body, &fixture)).To(gomega.Succeed())
	return fixture
}

func envGetter(env map[string]string) func(string) string {
	return func(key string) string { return env[key] }
}

func probeFor(spec *bool) func(string) *bool {
	if spec == nil {
		return func(string) *bool { return nil }
	}
	value := *spec
	return func(string) *bool { return &value }
}

func normalizeRecord(record map[string]any) parityRecord {
	data, err := json.Marshal(record)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var out parityRecord
	gomega.Expect(json.Unmarshal(data, &out)).To(gomega.Succeed())
	return out
}

func writeTranscript(text, prefix string) string {
	directory, err := os.MkdirTemp("", "closer-gate-lint-")
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	document := map[string]any{
		"type":      "assistant",
		"timestamp": "2026-11-05T20:00:00Z",
		"message": map[string]any{
			"role": "assistant",
			"content": []any{
				map[string]any{"type": "text", "text": prefix + "👤 You: " + text},
			},
		},
	}
	data, err := json.Marshal(document)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	path := filepath.Join(directory, "t.jsonl")
	gomega.Expect(os.WriteFile(path, append(data, '\n'), 0o600)).To(gomega.Succeed())
	return path
}

func payloadFor(transcript string, active bool) map[string]any {
	return map[string]any{
		"transcript_path":  transcript,
		"stop_hook_active": active,
		"session_id":       "test-session",
	}
}

func lastRecord(path string) parityRecord {
	data, err := os.ReadFile(path)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	gomega.Expect(lines).NotTo(gomega.BeEmpty())
	var record map[string]any
	gomega.Expect(json.Unmarshal([]byte(lines[len(lines)-1]), &record)).To(gomega.Succeed())
	return normalizeRecord(record)
}

var _ = ginkgo.Describe("closer-gate-lint parity", func() {
	ginkgo.It("matches the captured Python verdict on every committed fixture", func() {
		fixture := loadParityFixture()
		gomega.Expect(fixture.Fixtures).NotTo(gomega.BeEmpty())
		for _, row := range fixture.Fixtures {
			env := map[string]string{}
			if row.Env == "paneless" {
				env = map[string]string{"CLAUDE_CODE_ENTRYPOINT": "sdk-cli"}
			}
			payload := payloadFor(filepath.Join(fixtureDir, row.Fixture), false)
			code, text, record := closergatelint.Evaluate(
				payload, envGetter(env), func(string) *bool { return nil })
			gomega.Expect(code).To(gomega.Equal(row.Exit), row.Fixture+": exit")
			gomega.Expect(text).To(gomega.Equal(row.Stderr), row.Fixture+": stderr")
			gomega.Expect(normalizeRecord(record)).To(
				gomega.Equal(row.Record), row.Fixture+": record")
		}
	})

	ginkgo.It("matches the captured Python verdict on every case", func() {
		fixture := loadParityFixture()
		gomega.Expect(fixture.Cases).NotTo(gomega.BeEmpty())
		for _, row := range fixture.Cases {
			transcript := writeTranscript(row.Text, row.Prefix)
			code, text, record := closergatelint.Evaluate(
				payloadFor(transcript, false), envGetter(row.Env), probeFor(row.CardProbe))
			gomega.Expect(code).To(gomega.Equal(row.Exit), row.Name+": exit")
			gomega.Expect(text).To(gomega.Equal(row.Stderr), row.Name+": stderr")
			gomega.Expect(normalizeRecord(record)).To(gomega.Equal(row.Record), row.Name+": record")
		}
	})

	ginkgo.It("matches the captured Python retry sequence through Main", func() {
		fixture := loadParityFixture()
		gomega.Expect(fixture.Sequences).NotTo(gomega.BeEmpty())
		for _, row := range fixture.Sequences {
			transcript := writeTranscript(row.Text, row.Prefix)
			state := ginkgo.GinkgoT().TempDir()
			env := map[string]string{"SUPERVISOR_CLOSER_GATE_LINT_STATE_DIR": state}
			for key, value := range row.Env {
				env[key] = value
			}
			for _, step := range row.Steps {
				input, err := json.Marshal(payloadFor(transcript, step.StopHookActive))
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				var stderr bytes.Buffer
				code := closergatelint.Main(bytes.NewReader(input), &stderr, envGetter(env))
				gomega.Expect(code).To(gomega.Equal(step.Exit), row.Name+": exit")
				gomega.Expect(stderr.String()).To(gomega.Equal(step.Stderr), row.Name+": stderr")
				gomega.Expect(lastRecord(filepath.Join(state, "test-session.jsonl"))).To(
					gomega.Equal(step.Record), row.Name+": record")
			}
		}
	})
})

var _ = ginkgo.Describe("closer-gate-lint Main", func() {
	ginkgo.It("writes a malformed-stdin record and exits 0 on unparseable input", func() {
		state := ginkgo.GinkgoT().TempDir()
		var stderr bytes.Buffer
		code := closergatelint.Main(
			strings.NewReader("{not json"), &stderr,
			envGetter(map[string]string{"SUPERVISOR_CLOSER_GATE_LINT_STATE_DIR": state}))
		gomega.Expect(code).To(gomega.Equal(0))
		record := lastRecord(filepath.Join(state, "unknown-session.jsonl"))
		gomega.Expect(record.Reason).NotTo(gomega.BeNil())
		gomega.Expect(*record.Reason).To(gomega.Equal("malformed-stdin"))
		gomega.Expect(record.Decision).NotTo(gomega.BeNil())
		gomega.Expect(*record.Decision).To(gomega.Equal("allow"))
		gomega.Expect(record.Ends).To(gomega.BeNil())
	})

	ginkgo.It("writes a non-object record and exits 0 on a non-object payload", func() {
		state := ginkgo.GinkgoT().TempDir()
		var stderr bytes.Buffer
		code := closergatelint.Main(
			strings.NewReader("[]"), &stderr,
			envGetter(map[string]string{"SUPERVISOR_CLOSER_GATE_LINT_STATE_DIR": state}))
		gomega.Expect(code).To(gomega.Equal(0))
		record := lastRecord(filepath.Join(state, "unknown-session.jsonl"))
		gomega.Expect(record.Reason).NotTo(gomega.BeNil())
		gomega.Expect(*record.Reason).To(gomega.Equal("non-object"))
	})

	ginkgo.It("writes the record on allow and block alike and trims past the cap", func() {
		transcript := writeTranscript(
			"approve: reply `watch` — I run /github-pr-watch on bborbe/x#1", "done\n")
		state := ginkgo.GinkgoT().TempDir()
		env := envGetter(map[string]string{"SUPERVISOR_CLOSER_GATE_LINT_STATE_DIR": state})
		input, err := json.Marshal(payloadFor(transcript, false))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		for range 1200 {
			var stderr bytes.Buffer
			gomega.Expect(closergatelint.Main(bytes.NewReader(input), &stderr, env)).To(
				gomega.Equal(2))
		}
		data, err := os.ReadFile(filepath.Join(state, "test-session.jsonl"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		lines := strings.Split(strings.TrimSpace(string(data)), "\n")
		gomega.Expect(len(lines)).To(gomega.BeNumerically(">=", closergatelint.RecordKeep))
		gomega.Expect(len(lines)).To(gomega.BeNumerically("<", 1200))
	})
})

var _ = ginkgo.Describe("absent-card store probe", func() {
	const cardID = "7e55adaf7e55adaf7e55adaf7e55adaf"

	newTranscript := func() string {
		return writeTranscript("review: card "+cardID+" — reply `seen`", "done\n")
	}

	ginkgo.It("blocks a full card id the store answers 404 for", func() {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			writer.WriteHeader(http.StatusNotFound)
		}))
		defer server.Close()
		env := map[string]string{"ATTENTION_STORE_URL": server.URL}
		code, _, record := closergatelint.Evaluate(
			payloadFor(newTranscript(), false), envGetter(env), nil)
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(record["reason"]).To(gomega.Equal("absent-card"))
	})

	ginkgo.It("allows a full card id the store answers 200 for", func() {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			writer.WriteHeader(http.StatusOK)
		}))
		defer server.Close()
		env := map[string]string{"ATTENTION_STORE_URL": server.URL}
		code, _, record := closergatelint.Evaluate(
			payloadFor(newTranscript(), false), envGetter(env), nil)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(record["reason"]).NotTo(gomega.Equal("absent-card"))
	})

	ginkgo.It("fails open when the store answers neither 2xx nor 404", func() {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			writer.WriteHeader(http.StatusInternalServerError)
		}))
		defer server.Close()
		env := map[string]string{"ATTENTION_STORE_URL": server.URL}
		code, _, record := closergatelint.Evaluate(
			payloadFor(newTranscript(), false), envGetter(env), nil)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(record["reason"]).NotTo(gomega.Equal("absent-card"))
	})

	ginkgo.It("fails open when the probe is switched off", func() {
		env := map[string]string{
			"ATTENTION_STORE_URL":               "http://127.0.0.1:1",
			"SUPERVISOR_CLOSER_GATE_LINT_STORE": "off",
		}
		code, _, record := closergatelint.Evaluate(
			payloadFor(newTranscript(), false), envGetter(env), nil)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(record["reason"]).NotTo(gomega.Equal("absent-card"))
	})

	ginkgo.It("caps the probes at three distinct handles", func() {
		var seen []string
		transcript := writeTranscript(
			fmt.Sprintf("review: cards %s %s %s %s — reply `seen`",
				strings.Repeat("a", 32), strings.Repeat("b", 32),
				strings.Repeat("c", 32), strings.Repeat("d", 32)),
			"done\n")
		probe := func(id string) *bool {
			seen = append(seen, id)
			value := false
			return &value
		}
		code, _, record := closergatelint.Evaluate(
			payloadFor(transcript, false), envGetter(map[string]string{}), probe)
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(record["reason"]).To(gomega.Equal("absent-card"))
		gomega.Expect(seen).To(gomega.HaveLen(3))
	})
})

var _ = ginkgo.Describe("hooks.json wiring", func() {
	ginkgo.It("pins the Stop hook to claude-wrapper closer-gate-lint", func() {
		data, err := os.ReadFile(filepath.Join("..", "..", "hooks", "hooks.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var manifest struct {
			Hooks map[string][]struct {
				Hooks []struct {
					Command string   `json:"command"`
					Args    []string `json:"args"`
					Timeout int      `json:"timeout"`
				} `json:"hooks"`
			} `json:"hooks"`
		}
		gomega.Expect(json.Unmarshal(data, &manifest)).To(gomega.Succeed())
		found := false
		for _, group := range manifest.Hooks["Stop"] {
			for _, hook := range group.Hooks {
				if hook.Command == "claude-wrapper" && len(hook.Args) == 1 &&
					hook.Args[0] == "closer-gate-lint" {
					found = true
					gomega.Expect(hook.Timeout).To(gomega.Equal(5))
				}
			}
		}
		gomega.Expect(found).To(gomega.BeTrue(),
			"hooks.json must wire claude-wrapper closer-gate-lint on Stop")
		gomega.Expect(string(data)).NotTo(gomega.ContainSubstring("closer-gate-lint" + ".py"))
	})
})
