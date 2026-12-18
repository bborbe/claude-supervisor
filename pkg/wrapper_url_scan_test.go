// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("ScanWrapperURLs", func() {
	writeRecord := func(root, id string, record SessionRecord) {
		dir := filepath.Join(root, id)
		gomega.Expect(os.MkdirAll(dir, 0o700)).To(gomega.Succeed())
		raw, err := json.Marshal(record)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "record.json"), raw, 0o600)).To(gomega.Succeed())
	}

	ginkgo.It("flags a live private-family row with a non-18090 target", func() {
		root := ginkgo.GinkgoT().TempDir()
		writeRecord(root, "flagged", SessionRecord{
			ID:         "flagged",
			ChildPID:   os.Getpid(),
			Cwd:        "/tmp",
			Options:    SpawnOptions{Vault: "private-personal"},
			WrapperURL: "http://127.0.0.1:18091",
		})
		rows, err := ScanWrapperURLs(context.Background(), []string{root})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Flagged).To(gomega.BeTrue())
	})

	ginkgo.It("does not flag a live private-family row on loopback 18090", func() {
		root := ginkgo.GinkgoT().TempDir()
		writeRecord(root, "normal", SessionRecord{
			ID:         "normal",
			ChildPID:   os.Getpid(),
			Options:    SpawnOptions{Vault: "private-personal"},
			WrapperURL: "http://localhost:18090",
		})
		writeRecord(root, "normal127", SessionRecord{
			ID:         "normal127",
			ChildPID:   os.Getpid(),
			Options:    SpawnOptions{Vault: "private-personal"},
			WrapperURL: "http://127.0.0.1:18090",
		})
		rows, err := ScanWrapperURLs(context.Background(), []string{root})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(rows).To(gomega.HaveLen(2))
		for _, row := range rows {
			gomega.Expect(row.Flagged).To(gomega.BeFalse())
		}
	})

	ginkgo.It("does not flag a non-private-family row on a non-18090 target", func() {
		root := ginkgo.GinkgoT().TempDir()
		writeRecord(root, "seibert", SessionRecord{
			ID:         "seibert",
			ChildPID:   os.Getpid(),
			Options:    SpawnOptions{Vault: "seibert-personal"},
			WrapperURL: "http://127.0.0.1:18091",
		})
		rows, err := ScanWrapperURLs(context.Background(), []string{root})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Flagged).To(gomega.BeFalse())
	})

	ginkgo.It("omits a dead child_pid and reports a pre-change record as unknown", func() {
		root := ginkgo.GinkgoT().TempDir()
		writeRecord(root, "dead", SessionRecord{
			ID:         "dead",
			ChildPID:   999999,
			Options:    SpawnOptions{Vault: "private-personal"},
			WrapperURL: "http://127.0.0.1:18091",
		})
		writeRecord(root, "prechange", SessionRecord{
			ID:       "prechange",
			ChildPID: os.Getpid(),
			Options:  SpawnOptions{Vault: "private-personal"},
		})
		rows, err := ScanWrapperURLs(context.Background(), []string{root})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].SessionID).To(gomega.Equal("prechange"))
		gomega.Expect(rows[0].WrapperURL).To(gomega.BeEmpty())
		gomega.Expect(rows[0].Flagged).To(gomega.BeFalse())
	})

	ginkgo.It("treats a reused pid as dead when ChildStartedAt does not match", func() {
		root := ginkgo.GinkgoT().TempDir()
		writeRecord(root, "reused", SessionRecord{
			ID:             "reused",
			ChildPID:       os.Getpid(),
			ChildStartedAt: time.Unix(0, 0),
			Options:        SpawnOptions{Vault: "private-personal"},
			WrapperURL:     "http://127.0.0.1:18091",
		})
		rows, err := ScanWrapperURLs(context.Background(), []string{root})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(rows).To(gomega.BeEmpty())
	})

	ginkgo.It("rejects https, query and userinfo in IsLoopbackWrapperOrigin", func() {
		gomega.Expect(IsLoopbackWrapperOrigin("http://127.0.0.1:18090")).To(gomega.BeTrue())
		gomega.Expect(IsLoopbackWrapperOrigin("http://localhost:18090")).To(gomega.BeTrue())
		gomega.Expect(IsLoopbackWrapperOrigin("https://127.0.0.1:18090")).To(gomega.BeFalse())
		gomega.Expect(IsLoopbackWrapperOrigin("http://127.0.0.1:18090?x=1")).To(gomega.BeFalse())
		gomega.Expect(IsLoopbackWrapperOrigin("http://u:p@127.0.0.1:18090")).To(gomega.BeFalse())
		gomega.Expect(IsLoopbackWrapperOrigin("http://127.0.0.1:18091")).To(gomega.BeFalse())
		gomega.Expect(IsLoopbackWrapperOrigin("http://[::1]:18090")).To(gomega.BeTrue())
		gomega.Expect(IsLoopbackWrapperOrigin("http://LOCALHOST:18090")).To(gomega.BeTrue())
		gomega.Expect(IsLoopbackWrapperOrigin("http://localhost.:18090")).To(gomega.BeTrue())
	})

	ginkgo.It("skips a missing root without erroring", func() {
		rows, err := ScanWrapperURLs(
			context.Background(),
			[]string{filepath.Join(ginkgo.GinkgoT().TempDir(), "missing")},
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(rows).To(gomega.BeEmpty())
	})
})
