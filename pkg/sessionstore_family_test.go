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

// familySessionStoreSuite covers the one thing a consolidated daemon needs from
// the session store that a single-family one never did: a spawn bound to a
// family's vault must be created under that family's own root, while every
// session stays findable — by id, by list, and for removal — from the one store.
var _ = ginkgo.Describe("family-routed session store", func() {
	var (
		ctx         context.Context
		dir         string
		primary     string
		seibertRoot string
		store       SessionStore
	)

	// create makes a session and closes its handles, so the spec can assert on
	// the files it left behind.
	create := func(record SessionRecord) {
		files, err := store.Create(ctx, record)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		_ = files.Stdin.Close()
		_ = files.ChildStdin.Close()
		_ = files.EventsWriter.Close()
	}

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		dir = ginkgo.GinkgoT().TempDir()
		primary = filepath.Join(dir, "claude-wrapper", "sessions")
		seibertRoot = filepath.Join(dir, "claude-wrapper-brogrammers", "sessions")
		store = NewSessionStoreWithFamilies(primary, map[string]string{
			"seibert": seibertRoot,
		})
	})

	ginkgo.DescribeTable("creates a session under the root its vault resolves to",
		func(vault string, inFamilyRoot bool) {
			create(SessionRecord{ID: "s", Vault: vault})
			expected, other := primary, seibertRoot
			if inFamilyRoot {
				expected, other = seibertRoot, primary
			}
			_, statErr := os.Stat(filepath.Join(expected, "s", sessionRecordName))
			gomega.Expect(statErr).NotTo(gomega.HaveOccurred())
			_, statErr = os.Stat(filepath.Join(other, "s"))
			gomega.Expect(os.IsNotExist(statErr)).To(gomega.BeTrue())
		},
		ginkgo.Entry("a mapped family", "seibert-brogrammers", true),
		ginkgo.Entry("no vault", "", false),
		ginkgo.Entry("an unmapped family", "assistant-work", false),
	)

	ginkgo.It("loads a family session by id from either root", func() {
		create(SessionRecord{ID: "seibert-session", Vault: "seibert-brogrammers"})
		record, err := store.Load(ctx, "seibert-session")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(record.Vault).To(gomega.Equal("seibert-brogrammers"))
	})

	ginkgo.It("lists sessions from the primary root and every family root", func() {
		create(SessionRecord{ID: "private-session"})
		create(SessionRecord{ID: "seibert-session", Vault: "seibert-brogrammers"})
		records, err := store.List(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		ids := make([]string, 0, len(records))
		for _, record := range records {
			ids = append(ids, record.ID)
		}
		gomega.Expect(ids).To(gomega.ConsistOf("private-session", "seibert-session"))
	})

	ginkgo.It("removes a family session from its own root", func() {
		create(SessionRecord{ID: "seibert-session", Vault: "seibert-brogrammers"})
		gomega.Expect(store.Remove(ctx, "seibert-session")).To(gomega.Succeed())
		_, statErr := os.Stat(filepath.Join(seibertRoot, "seibert-session"))
		gomega.Expect(os.IsNotExist(statErr)).To(gomega.BeTrue())
	})

	ginkgo.It("updates a family session in place", func() {
		create(SessionRecord{ID: "seibert-session", Vault: "seibert-brogrammers"})
		gomega.Expect(store.Update(ctx, "seibert-session", func(record *SessionRecord) {
			record.Interrupted = "drain"
		})).To(gomega.Succeed())
		record, err := store.Load(ctx, "seibert-session")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(record.Interrupted).To(gomega.Equal("drain"))
		_, statErr := os.Stat(filepath.Join(seibertRoot, "seibert-session", sessionRecordName))
		gomega.Expect(statErr).NotTo(gomega.HaveOccurred())
	})

	ginkgo.It("keeps a session that already lies under the primary root there", func() {
		create(SessionRecord{ID: "legacy"})
		// A later save that learns the vault must not migrate the session.
		gomega.Expect(store.Save(ctx, SessionRecord{
			ID:    "legacy",
			Vault: "seibert-brogrammers",
		})).To(gomega.Succeed())
		_, statErr := os.Stat(filepath.Join(primary, "legacy", sessionRecordName))
		gomega.Expect(statErr).NotTo(gomega.HaveOccurred())
		_, statErr = os.Stat(filepath.Join(seibertRoot, "legacy"))
		gomega.Expect(os.IsNotExist(statErr)).To(gomega.BeTrue())
	})
})
