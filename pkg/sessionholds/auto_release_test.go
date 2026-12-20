// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessionholds

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("ClassifyHold", func() {
	const sid = "aaaaaaaa-1111-2222-3333-444444444444"
	live := map[string]bool{sid: true}

	ginkgo.DescribeTable("the auto-release rules",
		func(taskStatus map[string]string, liveSet map[string]bool, wantRelease bool, wantReason string) {
			got := ClassifyHold(sid, liveSet, taskStatus)
			gomega.Expect(got.Release).To(gomega.Equal(wantRelease))
			gomega.Expect(got.Reason).To(gomega.Equal(wantReason))
		},
		ginkgo.Entry("completed task releases",
			map[string]string{sid: "completed"}, live,
			true, "auto-release: task completed"),
		ginkgo.Entry("aborted task releases",
			map[string]string{sid: "aborted"}, live,
			true, "auto-release: task aborted"),
		ginkgo.Entry("terminal status is trimmed and case-folded",
			map[string]string{sid: " Completed "}, live,
			true, "auto-release: task completed"),
		ginkgo.Entry("in_progress task is kept",
			map[string]string{sid: "in_progress"}, live,
			false, ""),
		ginkgo.Entry("next task is kept",
			map[string]string{sid: "next"}, live,
			false, ""),
		ginkgo.Entry("todo task is kept",
			map[string]string{sid: "todo"}, live,
			false, ""),
		ginkgo.Entry("backlog task is kept",
			map[string]string{sid: "backlog"}, live,
			false, ""),
		ginkgo.Entry("hold task is kept",
			map[string]string{sid: "hold"}, live,
			false, ""),
		ginkgo.Entry("unknown task is kept",
			map[string]string{}, live,
			false, ""),
		ginkgo.Entry("unreadable task status is kept",
			map[string]string{sid: ""}, live,
			false, ""),
		ginkgo.Entry("gone session releases",
			map[string]string{sid: "in_progress"}, map[string]bool{},
			true, "auto-release: session gone from registry"),
		ginkgo.Entry("gone session with unknown task releases",
			map[string]string{}, map[string]bool{},
			true, "auto-release: session gone from registry"),
		ginkgo.Entry("registry read failure keeps an open task",
			map[string]string{sid: "in_progress"}, nil,
			false, ""),
		ginkgo.Entry("registry read failure keeps an unknown task",
			map[string]string{}, nil,
			false, ""),
	)
})

var _ = ginkgo.Describe("AutoRelease", func() {
	ctx := context.Background()

	const (
		completedSID = "aaaaaaaa-1111-2222-3333-444444444444"
		openSID      = "bbbbbbbb-1111-2222-3333-444444444444"
		goneSID      = "cccccccc-1111-2222-3333-444444444444"
	)

	depsFor := func(dir string) Deps {
		return Deps{
			StorePath:   filepath.Join(dir, "session-holds.json"),
			LockPath:    filepath.Join(dir, "session-holds.json.lock"),
			RoleMapPath: filepath.Join(dir, "role-map.json"),
			RegistryDir: filepath.Join(dir, "sessions"),
			Now:         func() time.Time { return time.Date(2026, 12, 20, 23, 0, 0, 0, time.UTC) },
			Environ:     func(string) string { return "" },
			Panes:       func(context.Context) ([]Pane, error) { return []Pane{}, nil },
		}
	}

	writeHolds := func(deps Deps, holds map[string]map[string]string) {
		document := map[string]any{"version": 1, "holds": map[string]any{}}
		out := document["holds"].(map[string]any)
		for sid, entry := range holds {
			out[sid] = map[string]any{
				"reason":  entry["reason"],
				"held_at": entry["held_at"],
				"held_by": entry["held_by"],
			}
		}
		raw, err := json.MarshalIndent(document, "", "  ")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(deps.StorePath, append(raw, '\n'), 0o600)).To(gomega.Succeed())
	}

	ginkgo.It("releases only the holds the decision accepts and leaves the rest untouched", func() {
		dir := ginkgo.GinkgoT().TempDir()
		deps := depsFor(dir)
		writeHolds(deps, map[string]map[string]string{
			completedSID: {"reason": "operator hand-resume", "held_at": "2026-12-20T21:00:00Z", "held_by": "operator"},
			openSID:      {"reason": "operator hand-resume", "held_at": "2026-12-20T21:05:00Z", "held_by": "operator"},
			goneSID:      {"reason": "operator hand-resume", "held_at": "2026-12-20T21:10:00Z", "held_by": "operator"},
		})
		live := map[string]bool{completedSID: true, openSID: true}
		statuses := map[string]string{completedSID: "completed", openSID: "in_progress"}

		released, err := AutoRelease(ctx, deps, func(sessionID string) (bool, string) {
			decision := ClassifyHold(sessionID, live, statuses)
			return decision.Release, decision.Reason
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(released).To(gomega.Equal([]Released{
			{SessionID: completedSID, Reason: "auto-release: task completed"},
			{SessionID: goneSID, Reason: "auto-release: session gone from registry"},
		}))

		stored := readStore(deps)
		holds := holdsOf(stored)
		gomega.Expect(holds).To(gomega.HaveLen(1))
		gomega.Expect(holds).To(gomega.HaveKey(openSID))
		entry := entryOf(holds[openSID])
		gomega.Expect(entry.Reason).To(gomega.Equal("operator hand-resume"))
		gomega.Expect(entry.HeldAt).To(gomega.Equal("2026-12-20T21:05:00Z"))
		gomega.Expect(entry.HeldBy).To(gomega.Equal("operator"))
	})

	ginkgo.It("writes nothing when the decision keeps every hold", func() {
		dir := ginkgo.GinkgoT().TempDir()
		deps := depsFor(dir)
		writeHolds(deps, map[string]map[string]string{
			openSID: {"reason": "operator hand-resume", "held_at": "2026-12-20T21:05:00Z", "held_by": "operator"},
		})
		before, err := os.ReadFile(deps.StorePath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		released, err := AutoRelease(ctx, deps, func(string) (bool, string) { return false, "" })
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(released).To(gomega.BeEmpty())

		after, err := os.ReadFile(deps.StorePath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(after).To(gomega.Equal(before))
	})

	ginkgo.It("refuses a sweep with no decision", func() {
		dir := ginkgo.GinkgoT().TempDir()
		deps := depsFor(dir)
		_, err := AutoRelease(ctx, deps, nil)
		gomega.Expect(err).To(gomega.HaveOccurred())
	})
})

var _ = ginkgo.Describe("LiveSessions", func() {
	ctx := context.Background()

	ginkgo.It("returns the registry's live session ids", func() {
		dir := ginkgo.GinkgoT().TempDir()
		registryDir := filepath.Join(dir, "sessions")
		gomega.Expect(os.MkdirAll(registryDir, 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(
			filepath.Join(registryDir, "1.json"),
			[]byte(`{"sessionId": "aaaaaaaa-1111-2222-3333-444444444444", "name": "claude-1"}`),
			0o600,
		)).To(gomega.Succeed())
		deps := Deps{
			StorePath:   filepath.Join(dir, "session-holds.json"),
			RegistryDir: registryDir,
			Environ:     func(string) string { return "" },
		}
		live, err := LiveSessions(ctx, deps)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(live).To(gomega.Equal(map[string]bool{
			"aaaaaaaa-1111-2222-3333-444444444444": true,
		}))
	})

	ginkgo.It("fails closed when the registry directory is missing", func() {
		dir := ginkgo.GinkgoT().TempDir()
		deps := Deps{
			StorePath:   filepath.Join(dir, "session-holds.json"),
			RegistryDir: filepath.Join(dir, "does-not-exist"),
			Environ:     func(string) string { return "" },
		}
		_, err := LiveSessions(ctx, deps)
		gomega.Expect(err).To(gomega.HaveOccurred())
	})
})
