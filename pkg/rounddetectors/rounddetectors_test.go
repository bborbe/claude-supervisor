// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package rounddetectors

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

func TestRoundDetectors(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "rounddetectors suite")
}

var _ = ginkgo.Describe("helpers", func() {
	ginkgo.It("reads both document shapes", func() {
		gomega.Expect(sessionsOf(map[string]any{"s": map[string]any{}})).To(gomega.HaveKey("s"))
		gomega.Expect(sessionsOf(map[string]any{"sessions": map[string]any{"s": map[string]any{}}})).To(gomega.HaveKey("s"))
		gomega.Expect(sessionsOf(map[string]any{"sessions": []any{}})).To(gomega.BeNil())
		gomega.Expect(sessionsOf([]any{})).To(gomega.BeNil())
	})
	ginkgo.It("titles, clips and waiting verbs match the Python", func() {
		gomega.Expect(taskTitle("/v/25 Tasks/Some Subject.md")).To(gomega.Equal("Some Subject"))
		gomega.Expect(taskTitle("")).To(gomega.BeEmpty())
		gomega.Expect(clip("  a\n b  ", 60)).To(gomega.Equal("a b"))
		gomega.Expect(clip("abcdef", 4)).To(gomega.Equal("abc…"))
		gomega.Expect(isWaitingAsk("👤 You: pick — 1. x")).To(gomega.BeTrue())
		gomega.Expect(isWaitingAsk("👤 You: &nbsp;approve: go")).To(gomega.BeTrue())
		gomega.Expect(isWaitingAsk("👤 You: nothing — done")).To(gomega.BeFalse())
	})
	ginkgo.It("refuses unknown flags and missing values", func() {
		var out, errOut bytes.Buffer
		exit := RunWithDeps(context.Background(), []string{"--nope"}, strings.NewReader("{}"), &out, &errOut, DefaultDeps())
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("round-detectors.py: error: unrecognized arguments: --nope"))
		out.Reset()
		errOut.Reset()
		exit = RunWithDeps(context.Background(), []string{"--document"}, strings.NewReader("{}"), &out, &errOut, DefaultDeps())
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("argument --document: expected one argument"))
	})
})

func writeTranscript(dir, sid, text string) string {
	path := filepath.Join(dir, sid+".jsonl")
	record, _ := json.Marshal(map[string]any{
		"type": "assistant", "timestamp": "2026-11-12T12:00:00Z",
		"message": map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}},
	})
	if err := os.WriteFile(path, append(record, '\n'), 0o600); err != nil {
		panic(err)
	}
	return path
}

var _ = ginkgo.Describe("detect contracts", func() {
	ginkgo.It("keeps the held-out Ends observable out of routing", func() {
		rows := []Row{{Session: "s", Name: "n", Task: "T", Body: "waiting", Message: strPtr("🔴 BLOCKED · x\nwaiting\n⏰ Ends: CI green")}}
		gomega.Expect(routingTitles(rows)).To(gomega.BeEmpty())
	})
	ginkgo.It("builds the manager chain once for duplicate titles", func() {
		pathA := writeTranscript(ginkgo.GinkgoT().TempDir(), "aaaaaaaa", "🔴 BLOCKED · x\n👤 You: waiting on the build")
		pathB := writeTranscript(ginkgo.GinkgoT().TempDir(), "bbbbbbbb", "🔴 BLOCKED · y\n👤 You: waiting on the build")
		paths := map[string]string{"aaaaaaaa": pathA, "bbbbbbbb": pathB}
		calls := [][]string{}
		deps := Deps{
			TranscriptPath: func(sid string) string { return paths[sid] },
			AskCard:        func(context.Context, string, string, string, string) (string, string, bool) { return "", "", false },
			ResolveMany: func(_ context.Context, titles []string) (map[string]ManagerResult, error) {
				calls = append(calls, append([]string{}, titles...))
				return map[string]ManagerResult{"T": {Manager: "Topic Manager", Source: "chain"}}, nil
			},
		}
		block := Detect(context.Background(), map[string]any{
			"aaaaaaaa": map[string]any{"name": "A", "task_file": "/v/25 Tasks/T.md"},
			"bbbbbbbb": map[string]any{"name": "B", "task_file": "/v/25 Tasks/T.md"},
		}, "", "", deps)
		gomega.Expect(calls).To(gomega.Equal([][]string{{"T"}}))
		gomega.Expect(block).To(gomega.ContainSubstring("routing=2"))
	})
	ginkgo.It("passes fixture/store to the ask-card check and surfaces its failure", func() {
		path := writeTranscript(ginkgo.GinkgoT().TempDir(), "cccccccc", "👤 You: pick — 1. wait")
		var gotFixture, gotStore string
		deps := Deps{
			TranscriptPath: func(string) string { return path },
			ResolveMany:    func(context.Context, []string) (map[string]ManagerResult, error) { return nil, nil },
			AskCard: func(_ context.Context, _, _, fixture, store string) (string, string, bool) {
				gotFixture, gotStore = fixture, store
				return "", "", false
			},
		}
		block := Detect(context.Background(), map[string]any{"cccccccc": map[string]any{"name": "C"}}, "/tmp/items.json", "http://store", deps)
		gomega.Expect(gotFixture).To(gomega.Equal("/tmp/items.json"))
		gomega.Expect(gotStore).To(gomega.Equal("http://store"))
		gomega.Expect(block).To(gomega.ContainSubstring("operator-ask-card unavailable"))
	})
	ginkgo.It("reports an unreadable transcript instead of dropping the row", func() {
		dir := ginkgo.GinkgoT().TempDir()
		deps := Deps{
			TranscriptPath: func(string) string { return dir },
			ResolveMany:    func(context.Context, []string) (map[string]ManagerResult, error) { return nil, nil },
			AskCard:        func(context.Context, string, string, string, string) (string, string, bool) { return "", "", false },
		}
		block := Detect(context.Background(), map[string]any{"dddddddd": map[string]any{"name": "D"}}, "", "", deps)
		gomega.Expect(block).To(gomega.ContainSubstring("unknown=1"))
		gomega.Expect(block).To(gomega.ContainSubstring("transcript unreadable"))
	})
})

func strPtr(s string) *string { return &s }
