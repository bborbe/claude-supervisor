// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/sessionactivity"
)

// Parity test for `session-activity`, asserted against the fixture captured from
// the Python (`testdata/cmdhelpers/capture_batch32.py`) before deletion. Never
// regenerate it.

type sessionActivityRegistryEntry struct {
	SessionID string `json:"sessionId"`
	Status    string `json:"status"`
	Name      string `json:"name"`
}

type sessionActivityTranscript struct {
	SID     string `json:"sid"`
	Mtime   int64  `json:"mtime"`
	Content string `json:"content"`
}

type sessionActivityCase struct {
	Name        string                         `json:"name"`
	Argv        []string                       `json:"argv"`
	Now         int64                          `json:"now"`
	Registry    []sessionActivityRegistryEntry `json:"registry"`
	Transcripts []sessionActivityTranscript    `json:"transcripts"`
	StatePath   *string                        `json:"state_path"`
	State       map[string]string              `json:"state"`
	Stdout      string                         `json:"stdout"`
	Stderr      string                         `json:"stderr"`
	Exit        int                            `json:"exit"`
	StateAfter  *string                        `json:"state_after"`
}

type fakeActivityRegistry struct {
	entries []pkg.RegistryEntry
	err     error
}

func (f fakeActivityRegistry) Live(context.Context) ([]pkg.RegistryEntry, error) {
	return f.entries, f.err
}

func loadSessionActivityCases() []sessionActivityCase {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "session_activity.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var document struct {
		Cases []sessionActivityCase `json:"cases"`
	}
	gomega.Expect(json.Unmarshal(body, &document)).To(gomega.Succeed())
	gomega.Expect(document.Cases).NotTo(gomega.BeEmpty())
	return document.Cases
}

var _ = ginkgo.Describe("session-activity parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		for _, test := range loadSessionActivityCases() {
			home := ginkgo.GinkgoT().TempDir()
			for _, transcript := range test.Transcripts {
				dir := filepath.Join(home, ".claude", "projects", "proj")
				gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
				path := filepath.Join(dir, transcript.SID+".jsonl")
				gomega.Expect(os.WriteFile(path, []byte(transcript.Content), 0o644)).To(gomega.Succeed())
				mtime := time.Unix(transcript.Mtime, 0)
				gomega.Expect(os.Chtimes(path, mtime, mtime)).To(gomega.Succeed())
			}
			statePath := ""
			if test.StatePath != nil {
				statePath = filepath.Join(home, *test.StatePath)
				gomega.Expect(os.MkdirAll(filepath.Dir(statePath), 0o755)).To(gomega.Succeed())
				if test.State != nil {
					encoded, err := json.Marshal(test.State)
					gomega.Expect(err).NotTo(gomega.HaveOccurred())
					gomega.Expect(os.WriteFile(statePath, encoded, 0o644)).To(gomega.Succeed())
				}
			}
			entries := make([]pkg.RegistryEntry, 0, len(test.Registry))
			for _, row := range test.Registry {
				entries = append(entries, pkg.RegistryEntry{
					SessionID: row.SessionID,
					Status:    row.Status,
					Name:      row.Name,
				})
			}
			var stdout, stderr bytes.Buffer
			cfg := sessionactivity.Config{
				Env: func(key string) string {
					if key == "SESSION_ACTIVITY_STATE" {
						return statePath
					}
					return ""
				},
				HomeDir:  func() (string, error) { return home, nil },
				Now:      func() time.Time { return time.Unix(test.Now, 0) },
				Registry: fakeActivityRegistry{entries: entries},
				Stdout:   &stdout,
				Stderr:   &stderr,
			}
			code := sessionactivity.Main(test.Argv, cfg)
			gomega.Expect(code).To(gomega.Equal(test.Exit), test.Name)
			gomega.Expect(stdout.String()).To(gomega.Equal(test.Stdout), test.Name)
			gomega.Expect(stderr.String()).To(gomega.Equal(test.Stderr), test.Name)

			effectiveState := statePath
			if effectiveState == "" {
				effectiveState = filepath.Join(
					home, ".claude", "state", "session-activity", "watching.json",
				)
			}
			if test.StateAfter == nil {
				_, statErr := os.Stat(effectiveState)
				gomega.Expect(os.IsNotExist(statErr)).To(gomega.BeTrue(), test.Name)
			} else {
				written, err := os.ReadFile(effectiveState)
				gomega.Expect(err).NotTo(gomega.HaveOccurred(), test.Name)
				gomega.Expect(string(written)).To(gomega.Equal(*test.StateAfter), test.Name)
			}
		}
	})

	ginkgo.It("reports an unreadable registry as UNKNOWN with exit 2, never a zero census", func() {
		var stdout, stderr bytes.Buffer
		cfg := sessionactivity.Config{
			Env:      func(string) string { return "" },
			HomeDir:  func() (string, error) { return ginkgo.GinkgoT().TempDir(), nil },
			Now:      time.Now,
			Registry: fakeActivityRegistry{err: errors.New("registry unreadable")},
			Stdout:   &stdout,
			Stderr:   &stderr,
		}
		code := sessionactivity.Main([]string{"--json"}, cfg)
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("registry unreadable"))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("unknown"))
	})

	ginkgo.It("registers the session-activity subcommand", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("session-activity"))
	})
})
