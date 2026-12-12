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

			projects := ginkgo.GinkgoT().TempDir()
			dir := filepath.Join(projects, "proj")
			gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
			gomega.Expect(os.WriteFile(
				filepath.Join(dir, "session.jsonl"),
				[]byte(transcriptJSONL(input.Blocks)), 0o600)).To(gomega.Succeed())
			// The same fixture vault the capture built.
			obsidian := ginkgo.GinkgoT().TempDir()
			taskDir := filepath.Join(obsidian, "private-personal", "25 Tasks")
			gomega.Expect(os.MkdirAll(taskDir, 0o755)).To(gomega.Succeed())
			gomega.Expect(os.WriteFile(
				filepath.Join(taskDir, "Fixture Task.md"),
				[]byte("---\nstatus: completed\n---\n\n# Body\n"), 0o600)).To(gomega.Succeed())

			got, found, err := wnmsurface.TaskStatusFromCloser(
				context.Background(),
				wnmsurface.Config{ProjectsDir: projects, ObsidianRoot: obsidian},
				wnmsurface.Record{SessionID: "session"})
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			if want == nil {
				gomega.Expect(found).To(gomega.BeFalse(), "case %s", name)
				continue
			}
			gomega.Expect(found).To(gomega.BeTrue(), "case %s", name)
			gomega.Expect(got).To(gomega.Equal(*want), "case %s", name)
		}
	})
})
