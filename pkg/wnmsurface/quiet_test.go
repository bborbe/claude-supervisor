// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package wnmsurface_test

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/closerstatus"
	"github.com/bborbe/claude-supervisor/pkg/wnmsurface"
)

// maxAge is the Python's `inf` for an absent transcript: nothing has been written,
// so it reads as stale.
const maxAge = time.Duration(1<<62 - 1)

var _ = ginkgo.Describe("QuietSessionIDs", func() {
	ginkgo.It("matches every captured case", func() {
		names := caseDirs("quiet_session_ids")
		gomega.Expect(names).NotTo(gomega.BeEmpty())
		for _, name := range names {
			var input struct {
				Records     []wnmsurface.Record `json:"records"`
				LiveIDs     []string            `json:"live_ids"`
				AgesSeconds map[string]*int64   `json:"ages_seconds"`
				LiveWindow  int64               `json:"live_window_seconds"`
			}
			readJSON(filepath.Join(goldenRoot, "quiet_session_ids", name, "input.json"), &input)
			var want []string
			readJSON(filepath.Join(goldenRoot, "quiet_session_ids", name, "golden.json"), &want)

			// A nil live_ids is an unreadable registry — not an empty one.
			var liveIDs map[string]struct{}
			if input.LiveIDs != nil {
				liveIDs = setOf(input.LiveIDs)
			}
			age := func(sessionID string) time.Duration {
				if seconds, ok := input.AgesSeconds[sessionID]; ok && seconds != nil {
					return time.Duration(*seconds) * time.Second
				}
				return maxAge
			}

			got := wnmsurface.QuietSessionIDs(
				input.Records, liveIDs, age, time.Duration(input.LiveWindow)*time.Second)

			ids := make([]string, 0, len(got))
			for id := range got {
				ids = append(ids, id)
			}
			sort.Strings(ids)
			gomega.Expect(ids).To(gomega.Equal(want), "case %s", name)
		}
	})
})

var _ = ginkgo.Describe("TaskStatusFromCloser", func() {
	// The vault-api task projection the capture's fixture vault held.
	fixtureRows := []closerstatus.Row{
		{Vault: "private-personal", Path: "25 Tasks/Fixture Task.md", Title: "Fixture Task", Status: "completed"},
	}
	closer := "📌 Task: [Fixture Task](obsidian://open?vault=private-personal&file=25%20Tasks%2FFixture%20Task)"

	writeTranscript := func(blocks []string) string {
		projects := ginkgo.GinkgoT().TempDir()
		dir := filepath.Join(projects, "proj")
		gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(
			filepath.Join(dir, "session.jsonl"),
			[]byte(transcriptJSONL(blocks)), 0o600)).To(gomega.Succeed())
		return projects
	}

	ginkgo.It("matches every captured case", func() {
		names := caseDirs("task_status_from_closer")
		gomega.Expect(names).NotTo(gomega.BeEmpty())
		for _, name := range names {
			var input struct {
				Blocks []string `json:"blocks"`
			}
			readJSON(filepath.Join(goldenRoot, "task_status_from_closer", name, "input.json"), &input)
			var want *string
			readJSON(filepath.Join(goldenRoot, "task_status_from_closer", name, "golden.json"), &want)

			projects := writeTranscript(input.Blocks)
			cfg := wnmsurface.Config{
				ProjectsDir: projects,
				TaskStatusFetcher: func(context.Context, []string) ([]closerstatus.Row, error) {
					return fixtureRows, nil
				},
			}
			got, found, err := wnmsurface.TaskStatusFromCloser(
				context.Background(), cfg, wnmsurface.Record{SessionID: "session"})
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			if want == nil {
				gomega.Expect(found).To(gomega.BeFalse(), "case %s", name)
				continue
			}
			gomega.Expect(found).To(gomega.BeTrue(), "case %s", name)
			gomega.Expect(got).To(gomega.Equal(*want), "case %s", name)
		}
	})

	ginkgo.It("takes the client's rows over a disagreeing page on disk", func() {
		projects := writeTranscript([]string{closer})
		obsidian := ginkgo.GinkgoT().TempDir()
		taskDir := filepath.Join(obsidian, "private-personal", "25 Tasks")
		gomega.Expect(os.MkdirAll(taskDir, 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(
			filepath.Join(taskDir, "Fixture Task.md"),
			[]byte("---\nstatus: in_progress\n---\n"), 0o600)).To(gomega.Succeed())
		cfg := wnmsurface.Config{
			ProjectsDir:  projects,
			ObsidianRoot: obsidian,
			TaskStatusFetcher: func(context.Context, []string) ([]closerstatus.Row, error) {
				return fixtureRows, nil
			},
		}
		got, found, err := wnmsurface.TaskStatusFromCloser(
			context.Background(), cfg, wnmsurface.Record{SessionID: "session"})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(got).To(gomega.Equal("completed"))
	})

	ginkgo.It("keeps the gate open when vault-api is unavailable", func() {
		projects := writeTranscript([]string{closer})
		cfg := wnmsurface.Config{
			ProjectsDir: projects,
			TaskStatusFetcher: func(context.Context, []string) ([]closerstatus.Row, error) {
				return nil, pkg.ErrVaultAPIUnavailable
			},
		}
		got, found, err := wnmsurface.TaskStatusFromCloser(
			context.Background(), cfg, wnmsurface.Record{SessionID: "session"})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeFalse())
		gomega.Expect(got).To(gomega.BeEmpty())
	})

	ginkgo.It("answers not found on an empty row set", func() {
		projects := writeTranscript([]string{closer})
		cfg := wnmsurface.Config{
			ProjectsDir: projects,
			TaskStatusFetcher: func(context.Context, []string) ([]closerstatus.Row, error) {
				return nil, nil
			},
		}
		got, found, err := wnmsurface.TaskStatusFromCloser(
			context.Background(), cfg, wnmsurface.Record{SessionID: "session"})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeFalse())
		gomega.Expect(got).To(gomega.BeEmpty())
	})

	ginkgo.It("skips the rows read when the closer names no task", func() {
		projects := writeTranscript([]string{"👤 You: nothing"})
		calls := 0
		cfg := wnmsurface.Config{
			ProjectsDir: projects,
			TaskStatusFetcher: func(context.Context, []string) ([]closerstatus.Row, error) {
				calls++
				return fixtureRows, nil
			},
		}
		_, found, err := wnmsurface.TaskStatusFromCloser(
			context.Background(), cfg, wnmsurface.Record{SessionID: "session"})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeFalse())
		gomega.Expect(calls).To(gomega.Equal(0))
	})
})
