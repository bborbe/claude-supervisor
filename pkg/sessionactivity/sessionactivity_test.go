// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessionactivity_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/sessionactivity"
)

func TestSessionActivity(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "sessionactivity suite")
}

type fakeRegistry struct {
	entries []pkg.RegistryEntry
	err     error
}

func (f fakeRegistry) Live(context.Context) ([]pkg.RegistryEntry, error) {
	return f.entries, f.err
}

func transcriptLine(timestamp, text string, outTok int) string {
	record := map[string]any{
		"type":      "assistant",
		"timestamp": timestamp,
		"message": map[string]any{
			"role":    "assistant",
			"content": []any{map[string]any{"type": "text", "text": text}},
			"usage":   map[string]any{"output_tokens": outTok},
		},
	}
	encoded, err := json.Marshal(record)
	Expect(err).NotTo(HaveOccurred())
	return string(encoded) + "\n"
}

var _ = Describe("sessionactivity", func() {
	Describe("IsTestSession", func() {
		It("matches the harness prefixes and the bare claude-XX form only", func() {
			Expect(sessionactivity.IsTestSession("drill-work-1")).To(BeTrue())
			Expect(sessionactivity.IsTestSession("claude-wrapper-52")).To(BeTrue())
			Expect(sessionactivity.IsTestSession("claude-supervisor-abc")).To(BeTrue())
			Expect(sessionactivity.IsTestSession("claude-7c")).To(BeTrue())
			Expect(sessionactivity.IsTestSession("claude-7")).To(BeFalse())
			Expect(sessionactivity.IsTestSession("claude-7c8")).To(BeFalse())
			Expect(sessionactivity.IsTestSession("claude-7C")).To(BeFalse())
			Expect(sessionactivity.IsTestSession("The Supervisor Runs in Go Inside claude-wrapper, and Keeps Working")).To(BeFalse())
			Expect(sessionactivity.IsTestSession("")).To(BeFalse())
		})
	})

	Describe("PanelState", func() {
		It("reads the last marker line of the tail", func() {
			Expect(sessionactivity.PanelState("body\n🟢 ACTIVE · 1 running\nmore")).To(Equal("working"))
			Expect(sessionactivity.PanelState("body\n🟡 WAITING\n👤 You: nothing")).To(Equal("watching"))
			Expect(sessionactivity.PanelState("body\n⚪ DONE")).To(Equal("done"))
			Expect(sessionactivity.PanelState("plain work turn")).To(Equal(""))
		})

		It("ignores a marker quoted far above the 800-rune panel tail", func() {
			text := "🟡 WAITING\n" + strings.Repeat("x", 1000) + "\nplain"
			Expect(sessionactivity.PanelState(text)).To(Equal(""))
		})
	})

	Describe("BucketFor", func() {
		It("applies the first matching bucket", func() {
			Expect(sessionactivity.BucketFor(5, "idle", "", false)).To(Equal("working"))
			Expect(sessionactivity.BucketFor(1, "idle", "", false)).To(Equal("light"))
			Expect(sessionactivity.BucketFor(0, "waiting", "", false)).To(Equal("gated"))
			Expect(sessionactivity.BucketFor(0, "shell", "", true)).To(Equal("gated"))
			Expect(sessionactivity.BucketFor(0, "shell", "PR watch", false)).To(Equal("watching"))
			Expect(sessionactivity.BucketFor(0, "shell", "", false)).To(Equal("unclassified"))
			Expect(sessionactivity.BucketFor(0, "idle", "PR watch", true)).To(Equal("idle"))
		})
	})

	Describe("WatchingMinutes", func() {
		now := time.Date(2026, 12, 17, 13, 0, 0, 0, time.UTC)
		It("returns nil for an unknown start and never 0 for a missing measurement", func() {
			Expect(sessionactivity.WatchingMinutes(nil, now)).To(BeNil())
			bad := "not-a-timestamp"
			Expect(sessionactivity.WatchingMinutes(&bad, now)).To(BeNil())
		})
		It("measures minutes since the first closer and clamps future values to 0", func() {
			first := "2026-12-17T12:30:00.000Z"
			Expect(sessionactivity.WatchingMinutes(&first, now)).To(Equal(pointerTo(30)))
			future := "2026-12-17T14:00:00.000Z"
			Expect(sessionactivity.WatchingMinutes(&future, now)).To(Equal(pointerTo(0)))
		})
	})

	Describe("Scan", func() {
		var dir string
		BeforeEach(func() {
			dir = GinkgoT().TempDir()
		})
		write := func(content string) string {
			path := filepath.Join(dir, "sess.jsonl")
			Expect(os.WriteFile(path, []byte(content), 0o644)).To(Succeed())
			return path
		}

		It("counts only assistant records at or after the cutoff and sums output tokens", func() {
			content := strings.Join([]string{
				`{"type":"user","timestamp":"2026-12-17T12:58:00.000Z","message":{"content":"hi"}}`,
				"not json at all\n",
				transcriptLine("2026-12-17T12:30:00.000Z", "old", 100),
				transcriptLine("2026-12-17T12:59:00.000Z", "new", 7),
			}, "")
			result, err := sessionactivity.Scan(context.Background(), write(content), "2026-12-17T12:45:00", nil)
			Expect(err).NotTo(HaveOccurred())
			Expect(result.Calls).To(Equal(1))
			Expect(result.OutTok).To(Equal(7))
		})

		It("keeps the episode start across a watcher re-arm and clears it on activity", func() {
			content := strings.Join([]string{
				transcriptLine("2026-12-17T12:30:00.000Z", "🟡 WAITING\n⏰ Ends: PR watch", 0),
				transcriptLine("2026-12-17T12:50:00.000Z", "🟡 WAITING\n⏰ Ends: PR watch", 0),
			}, "")
			result, err := sessionactivity.Scan(context.Background(), write(content), "2026-12-17T12:45:00", nil)
			Expect(err).NotTo(HaveOccurred())
			Expect(result.FirstWatching).NotTo(BeNil())
			Expect(*result.FirstWatching).To(Equal("2026-12-17T12:30:00.000Z"))
			Expect(result.EndedByActivity).To(BeFalse())
			Expect(result.LastEnds).To(Equal("PR watch"))

			content = strings.Join([]string{
				transcriptLine("2026-12-17T12:30:00.000Z", "🟡 WAITING\n⏰ Ends: PR watch", 0),
				transcriptLine("2026-12-17T12:50:00.000Z", "doing work", 0),
			}, "")
			result, err = sessionactivity.Scan(context.Background(), write(content), "2026-12-17T12:45:00", nil)
			Expect(err).NotTo(HaveOccurred())
			Expect(result.FirstWatching).To(BeNil())
			Expect(result.EndedByActivity).To(BeTrue())
		})

		It("seeds the episode from the persisted start when the tail rotated past the opening panel", func() {
			prior := "2026-12-17T11:00:00.000Z"
			content := transcriptLine("2026-12-17T12:50:00.000Z", "🟡 WAITING\n⏰ Ends: re-arm", 0)
			result, err := sessionactivity.Scan(context.Background(), write(content), "2026-12-17T12:45:00", &prior)
			Expect(err).NotTo(HaveOccurred())
			Expect(result.FirstWatching).NotTo(BeNil())
			Expect(*result.FirstWatching).To(Equal(prior))
		})

		It("records 👤 You: separately from ⏰ Ends: and caps the waits-on text at 90 runes", func() {
			content := transcriptLine(
				"2026-12-17T12:50:00.000Z",
				"🟡 WAITING\n⏰ Ends: "+strings.Repeat("e", 120),
				0,
			)
			result, err := sessionactivity.Scan(context.Background(), write(content), "2026-12-17T12:45:00", nil)
			Expect(err).NotTo(HaveOccurred())
			Expect(result.LastEnds).To(HaveLen(90))
			Expect(result.LastYou).To(BeFalse())

			content = transcriptLine("2026-12-17T12:50:00.000Z", "work\n👤 You: pick — 1. a · 2. b", 0)
			result, err = sessionactivity.Scan(context.Background(), write(content), "2026-12-17T12:45:00", nil)
			Expect(err).NotTo(HaveOccurred())
			Expect(result.LastYou).To(BeTrue())
			Expect(result.LastEnds).To(BeEmpty())
		})

		It("refuses a transcript it cannot read", func() {
			_, err := sessionactivity.Scan(context.Background(), filepath.Join(dir, "missing.jsonl"), "2026-12-17T12:45:00", nil)
			Expect(err).To(HaveOccurred())
		})

		It("stops the scan when the context is cancelled", func() {
			cancelled, cancel := context.WithCancel(context.Background())
			cancel()
			content := transcriptLine("2026-12-17T12:50:00.000Z", "work", 1)
			_, err := sessionactivity.Scan(cancelled, write(content), "2026-12-17T12:45:00", nil)
			Expect(err).To(MatchError(context.Canceled))
		})
	})

	Describe("Collect and the CLI", func() {
		now := time.Date(2026, 12, 17, 13, 0, 0, 0, time.UTC)
		var home string
		BeforeEach(func() {
			home = GinkgoT().TempDir()
		})

		It("writes the watching state sorted, and keeps a no-transcript session's persisted start", func() {
			statePath := filepath.Join(home, "state", "watching.json")
			cfg := sessionactivity.Config{
				Env:       func(string) string { return "" },
				HomeDir:   func() (string, error) { return home, nil },
				Now:       func() time.Time { return now },
				StatePath: statePath,
				Registry: fakeRegistry{entries: []pkg.RegistryEntry{
					{SessionID: "u1", Status: "idle", Name: "No Transcript"},
				}},
			}
			Expect(os.MkdirAll(filepath.Dir(statePath), 0o755)).To(Succeed())
			Expect(os.WriteFile(statePath, []byte(`{"u1":"2026-12-17T12:48:00.000Z"}`), 0o644)).To(Succeed())
			result, err := sessionactivity.Collect(context.Background(), 15, cfg)
			Expect(err).NotTo(HaveOccurred())
			Expect(result.Sessions).To(HaveLen(1))
			Expect(result.Sessions[0].Bucket).To(Equal("unknown"))
			Expect(result.Sessions[0].WatchingMin).To(Equal(pointerTo(12)))
			Expect(result.Sessions[0].QuietMin).To(BeNil())
			written, err := os.ReadFile(statePath)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(written)).To(Equal("{\n \"u1\": \"2026-12-17T12:48:00.000Z\"\n}"))
		})

		It("renders non-ASCII names as Python's ensure_ascii JSON does", func() {
			var stdout, stderr bytes.Buffer
			cfg := sessionactivity.Config{
				Env:     func(string) string { return "" },
				HomeDir: func() (string, error) { return home, nil },
				Now:     func() time.Time { return now },
				Registry: fakeRegistry{entries: []pkg.RegistryEntry{
					{SessionID: "n1", Status: "idle", Name: "⚙ Mänager — 🚀"},
				}},
				Stdout: &stdout,
				Stderr: &stderr,
			}
			Expect(sessionactivity.Main([]string{"--json"}, cfg)).To(Equal(0))
			Expect(stdout.String()).To(ContainSubstring("\\u2699 M\\u00e4nager \\u2014 \\ud83d\\ude80"))
		})

		It("refuses an unreadable registry with exit 2 and prints no census", func() {
			var stdout, stderr bytes.Buffer
			cfg := sessionactivity.Config{
				Env:      func(string) string { return "" },
				HomeDir:  func() (string, error) { return home, nil },
				Now:      func() time.Time { return now },
				Registry: fakeRegistry{err: errors.New("boom")},
				Stdout:   &stdout,
				Stderr:   &stderr,
			}
			Expect(sessionactivity.Main([]string{"--json"}, cfg)).To(Equal(2))
			Expect(stdout.String()).To(Equal("session activity: unknown — registry unreadable (registry)\n"))
		})

		It("refuses an unknown argument with exit 2", func() {
			var stdout, stderr bytes.Buffer
			cfg := sessionactivity.Config{Stdout: &stdout, Stderr: &stderr}
			Expect(sessionactivity.Main([]string{"--nope"}, cfg)).To(Equal(2))
			Expect(stderr.String()).To(ContainSubstring("unrecognized arguments: --nope"))
		})
	})
})

func pointerTo(value int) *int { return &value }
