// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("pass memos", func() {
	ctx := context.Background()

	Describe("managerMemo", func() {
		It("reads a producer's manager record once per pass", func() {
			dir := GinkgoT().TempDir()
			path := filepath.Join(dir, "m1.json")
			Expect(os.WriteFile(path, []byte(`{"subject":"alpha"}`), 0o600)).To(Succeed())
			cfg := Config{WorkerManagerDir: dir}
			cfg.manager = newManagerMemo()

			subject, ok := ManagerSubject(ctx, cfg, "m1")
			Expect(ok).To(BeTrue())
			Expect(subject).To(Equal("alpha"))

			// A rewrite inside the pass is not re-read: the memo answers.
			Expect(os.WriteFile(path, []byte(`{"subject":"beta"}`), 0o600)).To(Succeed())
			subject, ok = ManagerSubject(ctx, cfg, "m1")
			Expect(ok).To(BeTrue())
			Expect(subject).To(Equal("alpha"))
		})

		It("lists the manager directory once for every subject's lookup", func() {
			dir := GinkgoT().TempDir()
			Expect(os.WriteFile(filepath.Join(dir, "m1.json"), []byte(`{"subject":"alpha"}`), 0o600)).
				To(Succeed())
			cfg := Config{WorkerManagerDir: dir}
			cfg.manager = newManagerMemo()

			Expect(SubjectHasManager(ctx, cfg, "alpha")).To(BeTrue())
			Expect(SubjectHasManager(ctx, cfg, "beta")).To(BeFalse())

			// A manager record appearing mid-pass is not seen by this pass's memo.
			Expect(os.WriteFile(filepath.Join(dir, "m2.json"), []byte(`{"subject":"beta"}`), 0o600)).
				To(Succeed())
			Expect(SubjectHasManager(ctx, cfg, "beta")).To(BeFalse())
		})

		It("reads per call when no pass memo is set", func() {
			dir := GinkgoT().TempDir()
			path := filepath.Join(dir, "m1.json")
			Expect(os.WriteFile(path, []byte(`{"subject":"alpha"}`), 0o600)).To(Succeed())
			cfg := Config{WorkerManagerDir: dir}
			Expect(cfg.manager).To(BeNil())

			subject, ok := ManagerSubject(ctx, cfg, "m1")
			Expect(ok).To(BeTrue())
			Expect(subject).To(Equal("alpha"))

			Expect(os.WriteFile(path, []byte(`{"subject":"beta"}`), 0o600)).To(Succeed())
			subject, ok = ManagerSubject(ctx, cfg, "m1")
			Expect(ok).To(BeTrue())
			Expect(subject).To(Equal("beta"))
		})
	})

	Describe("storeItemsMemo", func() {
		It("fetches the attention store once per pass", func() {
			var requests atomic.Int64
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				_, _ = w.Write([]byte(`[{"item_id":"i1","answer_mechanism":"permission","state":"open","producer_id":"p1","payload":"{}"}]`))
			}))
			defer server.Close()
			cfg := Config{StoreURL: server.URL}
			cfg.store = newStoreItemsMemo()

			first, ok := storeItemsFor(ctx, cfg)
			Expect(ok).To(BeTrue())
			second, ok := storeItemsFor(ctx, cfg)
			Expect(ok).To(BeTrue())
			Expect(second).To(Equal(first))
			Expect(requests.Load()).To(Equal(int64(1)), "two readers of one pass share one store fetch")
		})

		It("fetches per call when no pass memo is set", func() {
			var requests atomic.Int64
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				_, _ = w.Write([]byte(`[]`))
			}))
			defer server.Close()
			cfg := Config{StoreURL: server.URL}

			_, _ = storeItemsFor(ctx, cfg)
			_, _ = storeItemsFor(ctx, cfg)
			Expect(requests.Load()).To(Equal(int64(2)))
		})
	})

	Describe("legacyNeedsMemo", func() {
		It("lists and parses the legacy needs files once per pass", func() {
			dir := GinkgoT().TempDir()
			path := filepath.Join(dir, "s1.needs.json")
			Expect(os.WriteFile(path, []byte(`{"session_id":"s1","kind":"permission","state":"open"}`), 0o600)).
				To(Succeed())
			cfg := Config{FeedDir: dir}
			cfg.legacyNeeds = newLegacyNeedsMemo()

			first := legacyNeedsFor(cfg)
			Expect(first).To(HaveLen(1))
			Expect(first[0].SessionID).To(Equal("s1"))

			// A file rewritten inside the pass is not re-read: the memo answers.
			Expect(os.WriteFile(path, []byte(`{"session_id":"s2","kind":"permission","state":"open"}`), 0o600)).
				To(Succeed())
			second := legacyNeedsFor(cfg)
			Expect(second).To(HaveLen(1))
			Expect(second[0].SessionID).To(Equal("s1"))
		})

		It("reads per call when no pass memo is set", func() {
			dir := GinkgoT().TempDir()
			path := filepath.Join(dir, "s1.needs.json")
			Expect(os.WriteFile(path, []byte(`{"session_id":"s1","kind":"permission","state":"open"}`), 0o600)).
				To(Succeed())
			cfg := Config{FeedDir: dir}

			Expect(legacyNeedsFor(cfg)).To(HaveLen(1))
			Expect(os.WriteFile(path, []byte(`{"session_id":"s2","kind":"permission","state":"open"}`), 0o600)).
				To(Succeed())
			second := legacyNeedsFor(cfg)
			Expect(second).To(HaveLen(1))
			Expect(second[0].SessionID).To(Equal("s2"))
		})
	})

	Describe("SharedReads tracked index", func() {
		It("admits tasks by name and by goal in name order", func() {
			vault := GinkgoT().TempDir()
			tasksDir := filepath.Join(vault, "25 Tasks")
			Expect(os.MkdirAll(tasksDir, 0o755)).To(Succeed())
			write := func(name, body string) {
				Expect(os.WriteFile(filepath.Join(tasksDir, name+".md"), []byte(body), 0o644)).
					To(Succeed())
			}
			write("A Task", "---\nstatus: next\nphase: todo\ngoals: ['[[Goal One]]', '[[Goal Two]]']\n---\n\nbody\n")
			write("B Task", "---\nstatus: next\nphase: todo\ngoals: ['[[Goal Two]]']\n---\n\nbody\n")
			write("C Task", "---\nstatus: next\nphase: todo\n---\n\nbody\n")

			reads := NewSharedReads(diskTaskSource{})
			scan, err := reads.scanVaultTasks(ctx, vault)
			Expect(err).To(BeNil())

			tracked, err := reads.tracked(ctx, vault, scan, []string{"Goal Two"})
			Expect(err).To(BeNil())
			Expect(tracked).To(HaveLen(2))
			Expect(tracked[0].Name).To(Equal("A Task"))
			Expect(tracked[1].Name).To(Equal("B Task"))

			byName, err := reads.tracked(ctx, vault, scan, []string{"C Task"})
			Expect(err).To(BeNil())
			Expect(byName).To(HaveLen(1))
			Expect(byName[0].Name).To(Equal("C Task"))

			// A task naming both members is listed once.
			both, err := reads.tracked(ctx, vault, scan, []string{"Goal One", "Goal Two"})
			Expect(err).To(BeNil())
			Expect(both).To(HaveLen(2))
		})
	})
})
