// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("TabInboxStore", func() {
	var (
		ctx   context.Context
		dir   string
		store TabInboxStore
		items []InboxItem
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		dir = filepath.Join(ginkgo.GinkgoT().TempDir(), "tab-inbox")
		store = NewTabInboxStore(dir)
		now := libtime.DateTime(time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC))
		offset := int64(0)
		items = []InboxItem{{
			ID: "one", Kind: MessageInboxItemKind, Text: "hi", State: AcceptedInboxItemState,
			AcceptedAt: now, ExpiresAt: now, WriteStartedAt: now.Ptr(), SubmittedAt: now.Ptr(),
			TranscriptOffset: &offset,
		}}
	})

	ginkgo.It("reads back what it saved, an offset of 0 included", func() {
		gomega.Expect(store.Save(ctx, tabSessionID, items)).To(gomega.Succeed())
		gomega.Expect(NewTabInboxStore(dir).Load(ctx, tabSessionID)).To(gomega.Equal(items))
		gomega.Expect(store.Sessions(ctx)).To(gomega.Equal([]string{tabSessionID}))
	})

	ginkgo.It("leaves nothing but the session's file, readable by its owner only", func() {
		gomega.Expect(store.Save(ctx, tabSessionID, items)).To(gomega.Succeed())
		gomega.Expect(store.Save(ctx, tabSessionID, items)).To(gomega.Succeed())
		entries, err := os.ReadDir(dir)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(entries).To(gomega.HaveLen(1))
		gomega.Expect(entries[0].Name()).To(gomega.Equal(tabSessionID + ".json"))
		info, err := entries[0].Info()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(info.Mode().Perm()).To(gomega.Equal(os.FileMode(0o600)))
	})

	ginkgo.It("has no items and no sessions before the first save", func() {
		gomega.Expect(store.Load(ctx, tabSessionID)).To(gomega.BeEmpty())
		gomega.Expect(store.Sessions(ctx)).To(gomega.BeEmpty())
	})

	ginkgo.It("removes a session's file, and removing it twice is fine", func() {
		gomega.Expect(store.Save(ctx, tabSessionID, items)).To(gomega.Succeed())
		gomega.Expect(store.Remove(ctx, tabSessionID)).To(gomega.Succeed())
		gomega.Expect(store.Remove(ctx, tabSessionID)).To(gomega.Succeed())
		gomega.Expect(store.Sessions(ctx)).To(gomega.BeEmpty())
	})

	ginkgo.It("reports a file it cannot parse instead of an empty inbox", func() {
		gomega.Expect(store.Save(ctx, tabSessionID, items)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(dir, tabSessionID+".json"), []byte("{"), 0o600)).To(gomega.Succeed())
		_, err := store.Load(ctx, tabSessionID)
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.DescribeTable("never turns an id that is no UUID into a path",
		func(id string) {
			_, err := store.Load(ctx, id)
			gomega.Expect(err).To(gomega.HaveOccurred())
			gomega.Expect(store.Save(ctx, id, items)).NotTo(gomega.Succeed())
			gomega.Expect(store.Remove(ctx, id)).NotTo(gomega.Succeed())
			gomega.Expect(filepath.Glob(filepath.Join(filepath.Dir(dir), "*.json"))).To(gomega.BeEmpty())
		},
		ginkgo.Entry("empty", ""),
		ginkgo.Entry("a parent directory", "../"+tabSessionID),
		ginkgo.Entry("a name", "session"),
		ginkgo.Entry("a UUID with more behind it", tabSessionID+"/x"),
		ginkgo.Entry("a UUID and a newline", tabSessionID+"\n"),
	)

	ginkgo.It("skips files that are not a session's", func() {
		gomega.Expect(store.Save(ctx, tabSessionID, items)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "notes.json"), []byte("{}"), 0o600)).To(gomega.Succeed())
		gomega.Expect(store.Sessions(ctx)).To(gomega.Equal([]string{tabSessionID}))
	})

	ginkgo.It("lives in the state directory", func() {
		gomega.Expect(TabInboxDir(ctx, "/state/sessions")).To(gomega.Equal("/state/tab-inbox"))
		ginkgo.GinkgoT().Setenv(StateDirEnv, "/env")
		gomega.Expect(TabInboxDir(ctx, "")).To(gomega.Equal("/env/tab-inbox"))
		ginkgo.GinkgoT().Setenv(StateDirEnv, "")
		ginkgo.GinkgoT().Setenv("HOME", "/home/me")
		gomega.Expect(TabInboxDir(ctx, "")).To(gomega.Equal("/home/me/.claude/state/claude-wrapper/tab-inbox"))
	})
})
