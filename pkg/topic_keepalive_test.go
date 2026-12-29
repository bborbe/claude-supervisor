// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// topicFixture is one fixture subject: the vault root its store is rooted in
// and the page markdown the vault-api row probe answers with.
type topicFixture struct {
	vault string
	page  string
}

// topicPage builds a fixture subject from the page markdown.
func topicPage(vault, frontmatter string) topicFixture {
	return topicFixture{vault: vault, page: frontmatter}
}

// topicDecider builds a decider over the fixture subject with stubbed probes and
// a store rooted inside its vault, so no spec touches the real state dirs.
func topicDecider(
	fx topicFixture, session, loop, loopDetail string,
	store *TopicKeepaliveStore,
) *TopicKeepaliveDecider {
	if store == nil {
		store = NewTopicKeepaliveStore(fx.vault, "My Topic", "topic")
	}
	return &TopicKeepaliveDecider{
		VaultPath: fx.vault,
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
		Row:   fixtureTopicRowProbe(fx.page),
		Store: store,
	}
}

var _ = ginkgo.Describe("TopicKeepaliveDecider", func() {
	ctx := context.Background()

	ginkgo.It("answers cannot-tell when no page resolves", func() {
		decider := topicDecider(topicPage(ginkgo.GinkgoT().TempDir(), ""), SessionVerdictLive, LoopStateOK, "", nil)
		decider.Row = func(context.Context) (VaultAPIRow, bool, string, error) {
			return VaultAPIRow{}, false, "no goal page at My Topic", nil
		}

		decision, err := decider.Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("cannot-tell"))
		gomega.Expect(decision.Detail).To(gomega.ContainSubstring("no goal page at"))
	})

	ginkgo.It("fails closed when the vault-api row probe reports an outage", func() {
		decider := topicDecider(topicPage(ginkgo.GinkgoT().TempDir(), ""), SessionVerdictLive, LoopStateOK, "", nil)
		decider.Row = func(context.Context) (VaultAPIRow, bool, string, error) {
			return VaultAPIRow{}, false, "", ErrVaultAPIUnavailable
		}

		decision, err := decider.Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("cannot-tell"),
			"an outage must never read as no session recorded (an open) or absent (a resume)")
	})

	ginkgo.It("takes the row's session and flag even when a disk page disagrees", func() {
		decider := topicDecider(topicPage(ginkgo.GinkgoT().TempDir(), "---\nclaude_session_id: s1\n---\n"), SessionVerdictAbsent, LoopStateOK, "", nil)
		decider.Row = func(context.Context) (VaultAPIRow, bool, string, error) {
			return VaultAPIRow{
				Title:     "My Topic",
				SessionID: "row-session",
				Flag:      true,
				FlagSetBy: "operator",
			}, true, "", nil
		}

		decision, err := decider.Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.SessionID).To(gomega.Equal("row-session"),
			"the vault-api row's session id wins over the page fixture")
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
		store := NewTopicKeepaliveStore(vault.vault, "My Topic", "topic")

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

	// Every other fact says "act": the session is absent or its loop is stale, and the
	// operator's flag is on. Only the page's status holds the keep-alive back.
	ginkgo.DescribeTable("leaves a finished subject alone",
		func(status, session, loop, sessionLine string) {
			fx := topicPage(ginkgo.GinkgoT().TempDir(),
				"---\nstatus: "+status+"\nflag: true\nflag_set_by: operator\n"+sessionLine+"---\n")

			decision, err := topicDecider(fx, session, loop, "", nil).Decide(ctx)

			gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
			gomega.Expect(decision.Verdict).To(gomega.Equal("leave"))
			gomega.Expect(decision.Detail).To(gomega.ContainSubstring("page is " + status))
		},
		ginkgo.Entry("completed, session absent", "completed", SessionVerdictAbsent, LoopStateOK, "claude_session_id: s1\n"),
		ginkgo.Entry("aborted, session absent", "aborted", SessionVerdictAbsent, LoopStateOK, "claude_session_id: s1\n"),
		ginkgo.Entry("completed, loop stale", "completed", SessionVerdictLive, LoopStateStale, "claude_session_id: s1\n"),
		ginkgo.Entry("completed, no session recorded", "completed", SessionVerdictNone, LoopStateOK, ""),
	)

	ginkgo.It("still resumes an in_progress subject whose session is absent", func() {
		fx := topicPage(ginkgo.GinkgoT().TempDir(),
			"---\nstatus: in_progress\nclaude_session_id: s1\n---\n")

		decision, err := topicDecider(fx, SessionVerdictAbsent, LoopStateOK, "", nil).Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("resume"))
		gomega.Expect(decision.SessionID).To(gomega.Equal("s1"))
	})

	ginkgo.It("stops restarting a crash-looping subject", func() {
		vault := topicPage(ginkgo.GinkgoT().TempDir(), "---\nclaude_session_id: s1\n---\n")
		store := NewTopicKeepaliveStore(vault.vault, "My Topic", "topic")
		for range TopicResumeCap {
			gomega.Expect(store.RecordResume(ctx, "s1")).To(gomega.Succeed())
		}

		decision, err := topicDecider(vault, SessionVerdictAbsent, LoopStateOK, "", store).Decide(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(decision.Verdict).To(gomega.Equal("crash-loop"))
	})

	ginkgo.It("skips a resume another writer already claimed", func() {
		vault := topicPage(ginkgo.GinkgoT().TempDir(), "---\nclaude_session_id: s1\n---\n")
		store := NewTopicKeepaliveStore(vault.vault, "My Topic", "topic")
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
		store := NewTopicKeepaliveStore(vault.vault, "My Topic", "topic")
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
