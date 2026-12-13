// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// topicPage writes a topic page into vault and returns it.
func topicPage(vault, frontmatter string) string {
	dir := filepath.Join(vault, "23 Topics")
	gomega.Expect(os.MkdirAll(dir, 0o750)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(
		filepath.Join(dir, "My Topic.md"), []byte(frontmatter), 0o600,
	)).To(gomega.Succeed())
	return vault
}

// renamedTopicPage writes a topic page into a NON-default folder, for the fixtures
// that exercise a vault which numbers its folders differently.
func renamedTopicPage(vault, folder string) string {
	dir := filepath.Join(vault, folder)
	gomega.Expect(os.MkdirAll(dir, 0o750)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(
		filepath.Join(dir, "My Topic.md"), []byte("---\nclaude_session_id: s1\n---\n"), 0o600,
	)).To(gomega.Succeed())
	return vault
}

// topicDecider builds a decider over the fixture vault with stubbed probes and a
// store rooted inside it, so no spec touches the real state dirs.
func topicDecider(
	vault, session, loop, loopDetail string,
	store *TopicKeepaliveStore,
) *TopicKeepaliveDecider {
	if store == nil {
		store = NewTopicKeepaliveStore(vault, "My Topic", "topic")
	}
	return &TopicKeepaliveDecider{
		VaultPath: vault,
		Subject:   "My Topic",
		Branch:    "topic",
		Session: func(context.Context, string) (string, error) {
			return session, nil
		},
		Loop: func(context.Context, string, string, string) (string, string, error) {
			return loop, loopDetail, nil
		},
		// An empty, READABLE roster: the no-session-id fixtures must reach their
		// open verdict, not the unreadable-roster cannot-tell.
		Names: func(context.Context) ([]string, bool, error) {
			return nil, true, nil
		},
		Store: store,
	}
}

var _ = ginkgo.Describe("TopicKeepaliveDecider", func() {
	ctx := context.Background()

	ginkgo.It("answers cannot-tell when no page resolves", func() {
		vault := ginkgo.GinkgoT().TempDir()

		decision, err := topicDecider(vault, SessionVerdictLive, LoopStateOK, "", nil).Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("cannot-tell"))
		gomega.Expect(decision.Detail).To(gomega.ContainSubstring("no goal page at"))
	})

	// ⚠️ `Dir` arrives ABSOLUTE from the keep-alive tick: it is `resolve-folders.py`'s
	// output, which is `filepath.Join(vaultRoot, folder)`. Joining it again would
	// nest it (`/vault/vault/22 Topics`), `os.ReadDir` would fail, and the verdict
	// would be `cannot-tell` for a page that exists — the silent wrong answer this
	// field exists to remove.
	ginkgo.It("accepts an ABSOLUTE Dir and finds a page in a renamed folder", func() {
		vault := renamedTopicPage(ginkgo.GinkgoT().TempDir(), "22 Topics")

		decider := topicDecider(vault, SessionVerdictLive, LoopStateStopped, "", nil)
		decider.Dir = filepath.Join(vault, "22 Topics")

		decision, err := decider.Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("leave"))
		gomega.Expect(decision.SessionID).To(gomega.Equal("s1"))
	})

	ginkgo.It("keeps a RELATIVE Dir relative to the vault", func() {
		vault := renamedTopicPage(ginkgo.GinkgoT().TempDir(), "22 Topics")

		decider := topicDecider(vault, SessionVerdictLive, LoopStateStopped, "", nil)
		decider.Dir = "22 Topics"

		decision, err := decider.Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("leave"))
		gomega.Expect(decision.SessionID).To(gomega.Equal("s1"))
	})

	ginkgo.It("leaves a stopped manager alone", func() {
		vault := topicPage(ginkgo.GinkgoT().TempDir(), "---\nclaude_session_id: s1\n---\n")

		decision, err := topicDecider(vault, SessionVerdictLive, LoopStateStopped, "", nil).Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("leave"))
		gomega.Expect(decision.SessionID).To(gomega.Equal("s1"))
	})

	ginkgo.It("leaves a date-gated manager alone and names its instant", func() {
		vault := topicPage(ginkgo.GinkgoT().TempDir(), "---\nclaude_session_id: s1\n---\n")

		decision, err := topicDecider(
			vault, SessionVerdictLive, LoopStateSleeping, "until 2026-12-09T10:00:00+01:00 (3600s remaining)", nil,
		).Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("leave"))
		gomega.Expect(decision.Detail).To(gomega.ContainSubstring("until 2026-12-09T10:00:00+01:00"))
	})

	ginkgo.It("opens a flagged subject with no session", func() {
		vault := topicPage(ginkgo.GinkgoT().TempDir(), "---\nflag: true\nflag_set_by: operator\n---\n")
		store := NewTopicKeepaliveStore(vault, "My Topic", "topic")

		decision, err := topicDecider(vault, SessionVerdictLive, LoopStateOK, "", store).Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("open"))
		gomega.Expect(decision.Detail).To(gomega.ContainSubstring("/supervisor:open --topic"))
		gomega.Expect(store.FlaggedMarkerExists()).To(gomega.BeTrue(),
			"an admitted flag must write the marker the later stand-down reads")
	})

	ginkgo.It("holds an unflagged subject with no session", func() {
		vault := topicPage(ginkgo.GinkgoT().TempDir(), "---\nstatus: in_progress\n---\n")

		decision, err := topicDecider(vault, SessionVerdictLive, LoopStateOK, "", nil).Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("open-unflagged"))
	})

	ginkgo.It("refuses to open a subject an agent flagged", func() {
		vault := topicPage(ginkgo.GinkgoT().TempDir(), "---\nflag: true\nflag_set_by: agent\n---\n")

		decision, err := topicDecider(vault, SessionVerdictLive, LoopStateOK, "", nil).Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("open-unflagged"))
	})

	ginkgo.It("reports a page defect when a live manager serves a page that lost its id", func() {
		vault := topicPage(ginkgo.GinkgoT().TempDir(), "---\nstatus: in_progress\n---\n")
		decider := topicDecider(vault, SessionVerdictLive, LoopStateOK, "", nil)
		decider.Names = func(context.Context) ([]string, bool, error) {
			return []string{"⚙ My Topic Topic Manager"}, true, nil
		}

		decision, err := decider.Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("page-defect"))
	})

	ginkgo.It("refuses to open when the live roster cannot be read", func() {
		vault := topicPage(ginkgo.GinkgoT().TempDir(), "---\nflag: true\nflag_set_by: operator\n---\n")
		decider := topicDecider(vault, SessionVerdictLive, LoopStateOK, "", nil)
		decider.Names = func(context.Context) ([]string, bool, error) {
			return nil, false, nil
		}

		decision, err := decider.Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("cannot-tell"))
		gomega.Expect(decision.Detail).To(gomega.ContainSubstring("live roster could not be read"))
	})

	ginkgo.It("treats every spelling of no id as no session", func() {
		vault := topicPage(ginkgo.GinkgoT().TempDir(), "---\nclaude_session_id: null\n---\n")

		decision, err := topicDecider(vault, SessionVerdictLive, LoopStateOK, "", nil).Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("open-unflagged"))
		gomega.Expect(decision.SessionID).To(gomega.BeEmpty())
	})

	ginkgo.It("jumps to a live, armed manager", func() {
		vault := topicPage(ginkgo.GinkgoT().TempDir(), "---\nclaude_session_id: s1\n---\n")

		decision, err := topicDecider(vault, SessionVerdictLive, LoopStateOK, "", nil).Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("jump"))
	})

	ginkgo.It("restarts a live manager whose loop is stale", func() {
		vault := topicPage(ginkgo.GinkgoT().TempDir(), "---\nclaude_session_id: s1\n---\n")

		decision, err := topicDecider(vault, SessionVerdictLive, LoopStateStale, "", nil).Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("restart"))
	})

	ginkgo.It("resumes an absent session with an unspent cap", func() {
		vault := topicPage(ginkgo.GinkgoT().TempDir(), "---\nclaude_session_id: s1\n---\n")

		decision, err := topicDecider(vault, SessionVerdictAbsent, LoopStateOK, "", nil).Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("resume"))
		gomega.Expect(decision.Detail).To(gomega.ContainSubstring("attempt 1 of 3"))
	})

	ginkgo.It("stops restarting a crash-looping subject", func() {
		vault := topicPage(ginkgo.GinkgoT().TempDir(), "---\nclaude_session_id: s1\n---\n")
		store := NewTopicKeepaliveStore(vault, "My Topic", "topic")
		for range TopicResumeCap {
			gomega.Expect(store.RecordResume(ctx, "s1")).To(gomega.Succeed())
		}

		decision, err := topicDecider(vault, SessionVerdictAbsent, LoopStateOK, "", store).Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("crash-loop"))
	})

	ginkgo.It("skips a resume another writer already claimed", func() {
		vault := topicPage(ginkgo.GinkgoT().TempDir(), "---\nclaude_session_id: s1\n---\n")
		store := NewTopicKeepaliveStore(vault, "My Topic", "topic")
		gomega.Expect(store.TakeClaim("s1")).To(gomega.BeEmpty())

		decision, err := topicDecider(vault, SessionVerdictAbsent, LoopStateOK, "", store).Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("claimed"))
	})

	ginkgo.It("answers cannot-tell when the session probe cannot decide", func() {
		vault := topicPage(ginkgo.GinkgoT().TempDir(), "---\nclaude_session_id: s1\n---\n")

		decision, err := topicDecider(vault, SessionVerdictUnknown, LoopStateOK, "", nil).Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("cannot-tell"))
	})

	ginkgo.It("prints the stand-down when the flag was cleared on a running manager", func() {
		vault := topicPage(ginkgo.GinkgoT().TempDir(), "---\nclaude_session_id: s1\n---\n")
		store := NewTopicKeepaliveStore(vault, "My Topic", "topic")
		gomega.Expect(store.RememberFlagged(ctx)).To(gomega.Succeed())

		decision, err := topicDecider(vault, SessionVerdictLive, LoopStateOK, "", store).Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("stand-down"))
		gomega.Expect(decision.Detail).To(gomega.ContainSubstring("--stop"))
	})

	ginkgo.It("reads an unknown loop word as unreadable, never invalid", func() {
		vault := topicPage(ginkgo.GinkgoT().TempDir(), "---\nclaude_session_id: s1\n---\n")

		decision, err := topicDecider(vault, SessionVerdictLive, "MADE-UP", "", nil).Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("jump"),
			"an unknown probe word must not restart a live manager")
	})
})
