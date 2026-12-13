// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
)

// ⚠️ The defect this file guards: the page refs carry a vault NAME (the open
// surface validates a row against the configured names), while the keep-alive
// decision opens the vault DIRECTORY. A name there resolves against the daemon's
// cwd, the directory does not exist, and the decision is `cannot-tell` for every
// page. Measured 2026-11-24 in the live daemon log: 364
// `lapsed-topic-manager` and 363 `dead-worker` lines, EVERY one `cannot-tell`, so
// the tick had never acted on a manager or a worker.
//
// The fixture asserts the EXACT path the decision receives, because a name that
// does not exist also produces a plausible verdict word — only the argument
// distinguishes the two.

var _ = ginkgo.Describe("keepaliveVaultPath", func() {
	vaults := []pkg.Vault{
		{Name: "private-personal", Path: "/Users/x/Obsidian/private-personal"},
	}

	ginkgo.It("resolves a configured vault name to its path", func() {
		gomega.Expect(keepaliveVaultPath(vaults, "private-personal")).
			To(gomega.Equal("/Users/x/Obsidian/private-personal"))
	})

	// An unconfigured name is passed through unchanged rather than blanked: the
	// decision then reports its own `cannot-tell`, which is visible, where an empty
	// argument would be a different failure the caller could not read.
	ginkgo.It("passes an unconfigured name through unchanged", func() {
		gomega.Expect(keepaliveVaultPath(vaults, "elsewhere")).To(gomega.Equal("elsewhere"))
	})
})

var _ = ginkgo.Describe("the keep-alive decide steps", func() {
	ctx := context.Background()

	vaults := []pkg.Vault{
		{Name: "private-personal", Path: "/Users/x/Obsidian/private-personal"},
	}

	var (
		capturedVaultPath string
		capturedSubject   string
		capturedBranch    string
		capturedDir       string
		resolvedFolders   string
		logLines          []string
		workerDeciders    []*pkg.WorkerKeepaliveDecider
	)

	ginkgo.BeforeEach(func() {
		capturedVaultPath = ""
		capturedSubject = ""
		capturedBranch = ""
		capturedDir = ""
		logLines = nil
		workerDeciders = nil
		// `resolve-folders.py` prints `TOPICS_DIR|GOALS_DIR|TASKS_DIR|VAULT_NAME`.
		resolvedFolders = "/Users/x/Obsidian/private-personal/23 Topics|" +
			"/Users/x/Obsidian/private-personal/24 Goals|" +
			"/Users/x/Obsidian/private-personal/25 Tasks|private-personal"

		originalDecide := newTopicKeepaliveDecide
		newTopicKeepaliveDecide = func(vaultPath, subject, branch, dir string) *pkg.TopicKeepaliveDecider {
			capturedVaultPath = vaultPath
			capturedSubject = subject
			capturedBranch = branch
			capturedDir = dir
			return &pkg.TopicKeepaliveDecider{
				VaultPath: vaultPath,
				Subject:   subject,
				Branch:    branch,
				Dir:       dir,
				Session: func(context.Context, string) (string, error) {
					return pkg.SessionVerdictLive, nil
				},
				Loop: func(context.Context, string, string, string) (string, string, error) {
					return pkg.LoopStateStopped, "", nil
				},
				Store: pkg.NewTopicKeepaliveStore(vaultPath, subject, branch),
			}
		}
		ginkgo.DeferCleanup(func() { newTopicKeepaliveDecide = originalDecide })

		originalWorkerDecide := newWorkerDecide
		newWorkerDecide = func(vaultPath, task string, session pkg.SessionLivenessProbe, owner pkg.OwnerContext) *pkg.WorkerKeepaliveDecider {
			decider := pkg.NewWorkerKeepaliveDecider(vaultPath, task, session, owner)
			workerDeciders = append(workerDeciders, decider)
			return decider
		}
		ginkgo.DeferCleanup(func() { newWorkerDecide = originalWorkerDecide })

		originalScript := keepaliveScript
		keepaliveScript = func(name string) pkg.KeepaliveScriptRunner {
			return func(ctx context.Context, args ...string) (string, int, error) {
				return "leave\nSTOPPED — a deliberate stand-down is not a lapse", 0, nil
			}
		}
		ginkgo.DeferCleanup(func() { keepaliveScript = originalScript })

		// The decide steps resolve a folder per vault through the in-process
		// resolve-folders runner. A fixture that answered it with a verdict line
		// would hand the decide step a folder named after that word, so the two
		// answers are distinct.
		originalFolders := resolveFoldersRunner
		resolveFoldersRunner = func() pkg.KeepaliveScriptRunner {
			return func(context.Context, ...string) (string, int, error) {
				return resolvedFolders, 0, nil
			}
		}
		ginkgo.DeferCleanup(func() { resolveFoldersRunner = originalFolders })
	})

	ginkgo.It("hands the topic decision the vault PATH, never its name", func() {
		lister := &pkg.KeepaliveLister{
			Source: func(context.Context) ([]pkg.KeepalivePage, error) {
				return []pkg.KeepalivePage{{
					Vault:     "private-personal",
					Name:      "Collaborative AI Workspace",
					SessionID: "94c5889a-4287-42b6-8eb5-59e803e93571",
					Status:    "in_progress",
				}}, nil
			},
			Cursor: fakeCursor{},
			Kind:   pkg.KeepaliveKindTopic,
			Cap:    20,
		}

		decision, err := newManagerDecide(lister, vaults, "topic", nil)(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		// The claim and the record take the PATH, so the decision must carry it.
		gomega.Expect(decision.VaultPath).To(gomega.Equal("/Users/x/Obsidian/private-personal"))
		gomega.Expect(capturedVaultPath).To(gomega.Equal("/Users/x/Obsidian/private-personal"))
		gomega.Expect(capturedVaultPath).NotTo(gomega.Equal("private-personal"))
		gomega.Expect(capturedSubject).To(gomega.Equal("Collaborative AI Workspace"))
		gomega.Expect(capturedBranch).To(gomega.Equal("topic"))
	})

	ginkgo.It("carries the vault PATH on the worker decision, never its name", func() {
		lister := &pkg.KeepaliveLister{
			Source: func(context.Context) ([]pkg.KeepalivePage, error) {
				return []pkg.KeepalivePage{{
					Vault:     "private-personal",
					Name:      "Some Task",
					SessionID: "aaaaaaaa-1111-2222-3333-444444444444",
					Status:    "in_progress",
				}}, nil
			},
			Cursor: fakeCursor{},
			Kind:   pkg.KeepaliveKindTask,
			Cap:    20,
		}

		// A nil registry folds to an unanswerable owner probe, which keeps the row
		// and never resumes — the safe direction for a fixture with no fleet.
		decisions, err := newWorkerDecisions(lister, vaults, nil, nil)(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decisions).To(gomega.HaveLen(1))
		// The claim and the pending record take the PATH, so the decision must carry it.
		gomega.Expect(decisions[0].VaultPath).To(gomega.Equal("/Users/x/Obsidian/private-personal"))
		gomega.Expect(decisions[0].VaultPath).NotTo(gomega.Equal("private-personal"))
	})

	// ⚠️ The defect this fixture guards: a vault that renames its folders was
	// decided against the DEFAULT names, so every page came back `cannot-tell` —
	// and on the worker leg the ownership walk also read the wrong goals folder,
	// which hands a row to the fleet leg that its own goal manager owns.
	//
	// The assertion is on the EXACT forwarded value, because a dropped argument and
	// a wrong one both still produce a plausible verdict word; only the argument
	// distinguishes them. `private-starcitizen` renames both (`23 Goals`,
	// `24 Tasks`), and `private-personal` below carries the default names, so a
	// hardcoded constant fails one of the two.
	ginkgo.It("hands the worker decider the resolved tasks folder for a renamed vault", func() {
		resolvedFolders = "/Users/x/Obsidian/private-starcitizen/23 Goals|" +
			"/Users/x/Obsidian/private-starcitizen/23 Goals|" +
			"/Users/x/Obsidian/private-starcitizen/24 Tasks|private-starcitizen"
		lister := &pkg.KeepaliveLister{
			Source: func(context.Context) ([]pkg.KeepalivePage, error) {
				return []pkg.KeepalivePage{{
					Vault:     "private-starcitizen",
					Name:      "Build sc-loadout Slash Command",
					SessionID: "bbbbbbbb-1111-2222-3333-444444444444",
					Status:    "in_progress",
				}}, nil
			},
			Cursor: fakeCursor{},
			Kind:   pkg.KeepaliveKindTask,
			Cap:    20,
		}

		_, err := newWorkerDecisions(lister, []pkg.Vault{
			{Name: "private-starcitizen", Path: "/Users/x/Obsidian/private-starcitizen"},
		}, nil, nil)(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(workerDeciders).To(gomega.HaveLen(1))
		gomega.Expect(workerDeciders[0].Dir).
			To(gomega.Equal("/Users/x/Obsidian/private-starcitizen/24 Tasks"))
	})

	ginkgo.It("forwards the default tasks folder unchanged, so a hardcoded constant fails", func() {
		lister := &pkg.KeepaliveLister{
			Source: func(context.Context) ([]pkg.KeepalivePage, error) {
				return []pkg.KeepalivePage{{
					Vault:     "private-personal",
					Name:      "Some Task",
					SessionID: "cccccccc-1111-2222-3333-444444444444",
					Status:    "in_progress",
				}}, nil
			},
			Cursor: fakeCursor{},
			Kind:   pkg.KeepaliveKindTask,
			Cap:    20,
		}

		_, err := newWorkerDecisions(lister, vaults, nil, nil)(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(workerDeciders).To(gomega.HaveLen(1))
		gomega.Expect(workerDeciders[0].Dir).
			To(gomega.Equal("/Users/x/Obsidian/private-personal/25 Tasks"))
	})

	ginkgo.It("hands the topic decider the resolved topics folder", func() {
		lister := &pkg.KeepaliveLister{
			Source: func(context.Context) ([]pkg.KeepalivePage, error) {
				return []pkg.KeepalivePage{{
					Vault:     "private-personal",
					Name:      "Collaborative AI Workspace",
					SessionID: "94c5889a-4287-42b6-8eb5-59e803e93571",
					Status:    "in_progress",
				}}, nil
			},
			Cursor: fakeCursor{},
			Kind:   pkg.KeepaliveKindTopic,
			Cap:    20,
		}

		_, err := newManagerDecide(lister, vaults, "topic", nil)(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(capturedDir).To(gomega.Equal("/Users/x/Obsidian/private-personal/23 Topics"))
	})

	ginkgo.It("forwards a RENAMED topics folder to the decider, not the default", func() {
		resolvedFolders = "/Users/x/Obsidian/private-family/22 Topics|" +
			"/Users/x/Obsidian/private-family/23 Goals|" +
			"/Users/x/Obsidian/private-family/24 Tasks|private-family"
		lister := &pkg.KeepaliveLister{
			Source: func(context.Context) ([]pkg.KeepalivePage, error) {
				return []pkg.KeepalivePage{{
					Vault:     "private-family",
					Name:      "Household",
					SessionID: "dddddddd-1111-2222-3333-444444444444",
					Status:    "in_progress",
				}}, nil
			},
			Cursor: fakeCursor{},
			Kind:   pkg.KeepaliveKindTopic,
			Cap:    20,
		}

		_, err := newManagerDecide(lister, []pkg.Vault{
			{Name: "private-family", Path: "/Users/x/Obsidian/private-family"},
		}, "topic", nil)(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(capturedDir).To(gomega.Equal("/Users/x/Obsidian/private-family/22 Topics"))
		gomega.Expect(capturedDir).NotTo(gomega.Equal("23 Topics"))
	})

	// The forwarded folder is otherwise unreadable from the tick's log: the
	// `dead-worker` line names only a session id and fires at most once per tick for
	// the whole fleet. This line is what makes the decide step's input attributable.
	ginkgo.It("logs one attributable decide line per page, carrying no result word", func() {
		lister := &pkg.KeepaliveLister{
			Source: func(context.Context) ([]pkg.KeepalivePage, error) {
				return []pkg.KeepalivePage{{
					Vault:     "private-personal",
					Name:      "Some Task",
					SessionID: "eeeeeeee-1111-2222-3333-444444444444",
					Status:    "in_progress",
				}}, nil
			},
			Cursor: fakeCursor{},
			Kind:   pkg.KeepaliveKindTask,
			Cap:    20,
		}

		_, err := newWorkerDecisions(lister, vaults, nil, func(line string) {
			logLines = append(logLines, line)
		})(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(logLines).To(gomega.HaveLen(1))
		gomega.Expect(logLines[0]).To(gomega.ContainSubstring("action=worker-decide"))
		gomega.Expect(logLines[0]).To(gomega.ContainSubstring("vault=private-personal"))
		gomega.Expect(logLines[0]).To(gomega.ContainSubstring("task=Some Task"))
		gomega.Expect(logLines[0]).To(gomega.ContainSubstring("dir=25 Tasks"))
		gomega.Expect(logLines[0]).NotTo(gomega.ContainSubstring("result="),
			"a per-page diagnostic must not wear the tick's outcome shape")
	})
})

// fakeCursor is an empty, in-memory cursor so a fixture never touches the disk.
type fakeCursor struct{}

func (fakeCursor) Load(context.Context) (map[string]string, error) { return map[string]string{}, nil }

func (fakeCursor) Save(context.Context, map[string]string) error { return nil }

// argValue returns the argument following flag, or "" when it is absent.
func argValue(args []string, flag string) string {
	for i, arg := range args {
		if arg == flag && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}
