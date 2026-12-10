// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// storeFixture builds a store rooted inside a temp directory, so no spec touches
// the real `~/.claude/state` stores.
func storeFixture(vault string) *TopicKeepaliveStore {
	root := ginkgo.GinkgoT().TempDir()
	return &TopicKeepaliveStore{
		VaultPath:  vault,
		Subject:    "My Topic",
		Branch:     "topic",
		ResumesDir: filepath.Join(root, "resumes"),
		FlaggedDir: filepath.Join(root, "flagged"),
	}
}

var _ = ginkgo.Describe("TopicKeepaliveStore", func() {
	ctx := context.Background()

	ginkgo.It("derives the ledger and claim paths the script used", func() {
		store := storeFixture("/vaults/private-personal")

		gomega.Expect(store.ResumePath()).To(gomega.HaveSuffix(
			filepath.Join("private-personal", "topic--my-topic.json"),
		))
		gomega.Expect(store.ClaimPath("s1")).To(gomega.HaveSuffix("topic--my-topic.json.s1.claim"))
		gomega.Expect(store.FlaggedPath()).To(gomega.HaveSuffix(
			filepath.Join("private-personal", "topic--my-topic.flagged"),
		))
	})

	ginkgo.It("hashes a session id that is not a safe filename", func() {
		store := storeFixture("/vaults/private-personal")

		gomega.Expect(store.ClaimPath("../../settings")).To(gomega.HaveSuffix(".claim"))
		gomega.Expect(store.ClaimPath("../../settings")).To(gomega.ContainSubstring(".sha256-"))
		gomega.Expect(store.ClaimPath("../../settings")).NotTo(gomega.ContainSubstring(".."))
	})

	ginkgo.It("lets exactly one writer take a claim", func() {
		store := storeFixture("/vaults/private-personal")

		gomega.Expect(store.TakeClaim("s1")).To(gomega.BeEmpty())
		gomega.Expect(store.TakeClaim("s1")).To(gomega.ContainSubstring("another writer claimed it"))
		gomega.Expect(store.ClaimState("s1")).To(gomega.ContainSubstring("another writer claimed it"))
	})

	ginkgo.It("reclaims a claim older than its TTL", func() {
		store := storeFixture("/vaults/private-personal")
		gomega.Expect(store.TakeClaim("s1")).To(gomega.BeEmpty())
		old := time.Now().Add(-TopicClaimTTL - time.Minute)
		gomega.Expect(os.Chtimes(store.ClaimPath("s1"), old, old)).To(gomega.Succeed())

		gomega.Expect(store.ClaimState("s1")).To(gomega.BeEmpty(), "a stale claim must not block a retry")
		gomega.Expect(store.TakeClaim("s1")).To(gomega.BeEmpty())
	})

	ginkgo.It("releases a claim", func() {
		store := storeFixture("/vaults/private-personal")
		gomega.Expect(store.TakeClaim("s1")).To(gomega.BeEmpty())

		store.ReleaseClaim("s1")

		gomega.Expect(store.ClaimState("s1")).To(gomega.BeEmpty())
	})

	ginkgo.It("records a resume and counts it inside the window", func() {
		store := storeFixture("/vaults/private-personal")
		gomega.Expect(store.RecordResume(ctx, "s1")).To(gomega.Succeed())
		gomega.Expect(store.RecordResume(ctx, "s1")).To(gomega.Succeed())

		gomega.Expect(store.RecentResumes()).To(gomega.Equal(2))

		raw, err := os.ReadFile(store.ResumePath())
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		var doc topicResumeDoc
		gomega.Expect(json.Unmarshal(raw, &doc)).To(gomega.Succeed())
		gomega.Expect(doc.Resumes).To(gomega.HaveLen(2))
		gomega.Expect(doc.Sessions).To(gomega.HaveLen(2))
	})

	ginkgo.It("ignores a resume older than the window", func() {
		store := storeFixture("/vaults/private-personal")
		old := float64(time.Now().Add(-TopicResumeWindow-time.Minute).UnixNano()) / float64(time.Second)
		doc := map[string]any{"resumes": []float64{old}, "sessions": []any{}}
		raw, err := json.Marshal(doc)
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(os.MkdirAll(filepath.Dir(store.ResumePath()), 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(store.ResumePath(), raw, 0o600)).To(gomega.Succeed())

		gomega.Expect(store.RecentResumes()).To(gomega.Equal(0))
	})

	ginkgo.It("releases the claim when it records the resume", func() {
		store := storeFixture("/vaults/private-personal")
		gomega.Expect(store.TakeClaim("s1")).To(gomega.BeEmpty())

		gomega.Expect(store.RecordResume(ctx, "s1")).To(gomega.Succeed())

		gomega.Expect(store.ClaimState("s1")).To(gomega.BeEmpty())
	})

	ginkgo.It("writes and finds the flagged marker", func() {
		store := storeFixture("/vaults/private-personal")
		gomega.Expect(store.FlaggedMarkerExists()).To(gomega.BeFalse())

		gomega.Expect(store.RememberFlagged(ctx)).To(gomega.Succeed())

		gomega.Expect(store.FlaggedMarkerExists()).To(gomega.BeTrue())
	})
})

var _ = ginkgo.Describe("the Go claim and record adapters", func() {
	ctx := context.Background()

	// The adapters build the default store, so the spec redirects the two roots the
	// script itself honours.
	redirectState := func() {
		root := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.Setenv("MANAGER_RESUMES_STATE_DIR", filepath.Join(root, "resumes"))).To(gomega.Succeed())
		gomega.Expect(os.Setenv("MANAGER_FLAGGED_STATE_DIR", filepath.Join(root, "flagged"))).To(gomega.Succeed())
		ginkgo.DeferCleanup(func() {
			_ = os.Unsetenv("MANAGER_RESUMES_STATE_DIR")
			_ = os.Unsetenv("MANAGER_FLAGGED_STATE_DIR")
		})
	}

	ginkgo.It("takes a claim through the adapter, and refuses the second writer", func() {
		redirectState()
		claim := NewTopicKeepaliveClaim()
		vault := ginkgo.GinkgoT().TempDir()

		won, err := claim(ctx, vault, "My Topic", "topic", "s1")
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(won).To(gomega.BeTrue())

		won, err = claim(ctx, vault, "My Topic", "topic", "s1")
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(won).To(gomega.BeFalse())
	})

	ginkgo.It("refuses an incomplete claim without touching the store", func() {
		redirectState()
		claim := NewTopicKeepaliveClaim()

		_, err := claim(ctx, "/v", "My Topic", "topic", "")
		gomega.Expect(err).To(gomega.HaveOccurred())
		_, err = claim(ctx, "", "My Topic", "topic", "s1")
		gomega.Expect(err).To(gomega.HaveOccurred())
		_, err = claim(ctx, "/v", "", "topic", "s1")
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("records a LIVE resume and arms the cap", func() {
		redirectState()
		vault := ginkgo.GinkgoT().TempDir()
		record := NewTopicKeepaliveRecordResume(func(context.Context, string) (string, error) {
			return SessionVerdictLive, nil
		})

		gomega.Expect(record(ctx, vault, "My Topic", "topic", "s1")).To(gomega.Succeed())

		store := NewTopicKeepaliveStore(vault, "My Topic", "topic")
		gomega.Expect(store.RecentResumes()).To(gomega.Equal(1))
	})

	ginkgo.It("refuses to record a resume that did not take", func() {
		redirectState()
		vault := ginkgo.GinkgoT().TempDir()
		record := NewTopicKeepaliveRecordResume(func(context.Context, string) (string, error) {
			return SessionVerdictAbsent, nil
		})

		err := record(ctx, vault, "My Topic", "topic", "s1")

		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(strings.ToLower(err.Error())).To(gomega.ContainSubstring("not live"))
		gomega.Expect(NewTopicKeepaliveStore(vault, "My Topic", "topic").RecentResumes()).To(gomega.Equal(0))
	})

	ginkgo.It("refuses an incomplete record", func() {
		redirectState()
		record := NewTopicKeepaliveRecordResume(func(context.Context, string) (string, error) {
			return SessionVerdictLive, nil
		})

		gomega.Expect(record(ctx, "", "My Topic", "topic", "s1")).To(gomega.HaveOccurred())
		gomega.Expect(record(ctx, "/v", "", "topic", "s1")).To(gomega.HaveOccurred())
		gomega.Expect(record(ctx, "/v", "My Topic", "topic", "")).To(gomega.HaveOccurred())
	})

	ginkgo.It("refuses a record wired without a probe", func() {
		redirectState()

		gomega.Expect(NewTopicKeepaliveRecordResume(nil)(ctx, "/v", "My Topic", "topic", "s1")).
			To(gomega.HaveOccurred())
	})
})
