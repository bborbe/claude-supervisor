// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
)

// ⚠️ The defect this file guards: `KeepaliveLister.Advance` existed but was
// called from nowhere in production. The cursor file did not exist on
// 2026-11-24, so every tick loaded an EMPTY map and `RotatePages` started at
// index 0 again — measured 11:23, 11:38 and 11:53 all evaluating the SAME topic
// page, which means the fleet got exactly one manager decision per tick and
// every page past the per-vault cap was never examined at all.
//
// A fixture that only asserts "Select was called" passes identically on a tick
// that never rotates, so this asserts the SAVE.

var _ = ginkgo.Describe("the keep-alive rotation", func() {
	ctx := context.Background()

	vaults := []pkg.Vault{
		{Name: "private-personal", Path: "/Users/x/Obsidian/private-personal"},
	}

	var (
		saved     map[string]string
		saveCalls int
	)

	ginkgo.BeforeEach(func() {
		saved = nil
		saveCalls = 0
		// The topic tier decides in Go now; its two probes are stubbed and the
		// page it reads is written into a temp vault, so the fixture exercises the
		// REAL decider (page read → loop probe → verdict) without a live fleet.
		vaultDir := ginkgo.GinkgoT().TempDir()
		topicDir := filepath.Join(vaultDir, "23 Topics")
		gomega.Expect(os.MkdirAll(topicDir, 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(
			filepath.Join(topicDir, "Collaborative AI Workspace.md"),
			[]byte("---\nclaude_session_id: 94c5889a-4287-42b6-8eb5-59e803e93571\n---\n"),
			0o600,
		)).To(gomega.Succeed())

		originalDecide := newTopicKeepaliveDecide
		newTopicKeepaliveDecide = func(_, subject, branch, _ string) *pkg.TopicKeepaliveDecider {
			return &pkg.TopicKeepaliveDecider{
				VaultPath: vaultDir,
				Subject:   subject,
				Branch:    branch,
				Session: func(context.Context, string) (string, error) {
					return pkg.SessionVerdictLive, nil
				},
				Loop: func(context.Context, string, string, string) (string, string, error) {
					return pkg.LoopStateStopped, "", nil
				},
				Row: func(context.Context) (pkg.VaultAPIRow, bool, string, error) {
					return pkg.VaultAPIRow{
						Title:     subject,
						SessionID: "94c5889a-4287-42b6-8eb5-59e803e93571",
					}, true, "", nil
				},
				Store: pkg.NewTopicKeepaliveStore(vaultDir, subject, branch),
			}
		}
		ginkgo.DeferCleanup(func() { newTopicKeepaliveDecide = originalDecide })

		originalWorkerDecide := newWorkerDecide
		newWorkerDecide = func(vaultPath, task, _ string, session pkg.SessionLivenessProbe, owner pkg.OwnerContext) *pkg.WorkerKeepaliveDecider {
			return pkg.NewWorkerKeepaliveDecider(vaultPath, task, session, owner)
		}
		ginkgo.DeferCleanup(func() { newWorkerDecide = originalWorkerDecide })

		// The tick resolves a folder per vault through the in-process
		// resolve-folders runner; a fixture that answered with a verdict line
		// would hand the decide step a folder named after that word.
		originalFolders := resolveFoldersRunner
		resolveFoldersRunner = func() pkg.KeepaliveScriptRunner {
			return func(context.Context, ...string) (string, int, error) {
				return vaultDir + "/23 Topics|" + vaultDir + "/24 Goals|" + vaultDir + "/25 Tasks|private-personal", 0, nil
			}
		}
		ginkgo.DeferCleanup(func() { resolveFoldersRunner = originalFolders })
	})

	ginkgo.It("saves the evaluated topic page as the cursor, so the next tick starts after it", func() {
		cursor := &recordingCursor{save: func(m map[string]string) {
			saveCalls++
			saved = m
		}}
		lister := &pkg.KeepaliveLister{
			Source: func(context.Context) ([]pkg.KeepalivePage, error) {
				return []pkg.KeepalivePage{{
					Vault:     "private-personal",
					Name:      "Collaborative AI Workspace",
					SessionID: "94c5889a-4287-42b6-8eb5-59e803e93571",
				}}, nil
			},
			Cursor: cursor,
			Kind:   pkg.KeepaliveKindTopic,
			Cap:    20,
		}

		decision, err := newManagerDecide(lister, vaults, "topic", nil)(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("leave"))
		gomega.Expect(saveCalls).To(gomega.Equal(1), "a tick that never advances re-evaluates the same page forever")
		gomega.Expect(saved).To(gomega.Equal(map[string]string{
			"private-personal": "Collaborative AI Workspace",
		}))
	})

	ginkgo.It("saves the last evaluated task page per vault", func() {
		cursor := &recordingCursor{save: func(m map[string]string) {
			saveCalls++
			saved = m
		}}
		lister := &pkg.KeepaliveLister{
			Source: func(context.Context) ([]pkg.KeepalivePage, error) {
				return []pkg.KeepalivePage{
					{Vault: "private-personal", Name: "Task A", SessionID: "aaaaaaaa-1111", Status: "in_progress"},
					{Vault: "private-personal", Name: "Task B", SessionID: "bbbbbbbb-2222", Status: "in_progress"},
				}, nil
			},
			Cursor: cursor,
			Kind:   pkg.KeepaliveKindTask,
			Cap:    20,
		}

		_, err := newWorkerDecisions(lister, vaults, nil, nil)(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(saveCalls).To(gomega.Equal(1))
		gomega.Expect(saved).To(gomega.Equal(map[string]string{"private-personal": "Task B"}))
	})
})

// recordingCursor is an in-memory cursor store that reports its Save.
type recordingCursor struct {
	loaded map[string]string
	save   func(map[string]string)
}

func (c *recordingCursor) Load(context.Context) (map[string]string, error) {
	if c.loaded == nil {
		return map[string]string{}, nil
	}
	return c.loaded, nil
}

func (c *recordingCursor) Save(_ context.Context, m map[string]string) error {
	c.save(m)
	return nil
}
