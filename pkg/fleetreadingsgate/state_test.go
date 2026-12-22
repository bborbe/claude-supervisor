// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreadingsgate

import (
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("the digest store", func() {
	ginkgo.It("writes a pending digest and reads it back while fresh", func() {
		dir := ginkgo.GinkgoT().TempDir()
		state := filepath.Join(dir, "state.json")
		gomega.Expect(writePending(state, "abc123")).To(gomega.Succeed())
		gomega.Expect(pendingDigest(state)).NotTo(gomega.BeNil())
		gomega.Expect(*pendingDigest(state)).To(gomega.Equal("abc123"))
		_, err := os.Stat(pendingPath(state))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
	})

	ginkgo.It("ignores a stale pending", func() {
		dir := ginkgo.GinkgoT().TempDir()
		state := filepath.Join(dir, "state.json")
		gomega.Expect(os.WriteFile(
			pendingPath(state),
			[]byte(`{"checked_at": "2020-01-01T00:00:00+00:00", "digest": "deadbeef"}`+"\n"),
			0o600,
		)).To(gomega.Succeed())
		gomega.Expect(pendingDigest(state)).To(gomega.BeNil())
	})

	ginkgo.It("saves and reads the stored digest, ignoring non-object JSON", func() {
		dir := ginkgo.GinkgoT().TempDir()
		state := filepath.Join(dir, "state.json")
		gomega.Expect(saveState(state, "abc123", "3 terms")).To(gomega.Succeed())
		gomega.Expect(storedDigest(state)).NotTo(gomega.BeNil())
		gomega.Expect(*storedDigest(state)).To(gomega.Equal("abc123"))
		gomega.Expect(os.WriteFile(state, []byte("[]"), 0o600)).To(gomega.Succeed())
		gomega.Expect(storedDigest(state)).To(gomega.BeNil())
	})

	ginkgo.It("clears the pending file", func() {
		dir := ginkgo.GinkgoT().TempDir()
		state := filepath.Join(dir, "state.json")
		gomega.Expect(writePending(state, "abc123")).To(gomega.Succeed())
		clearPending(state)
		_, err := os.Stat(pendingPath(state))
		gomega.Expect(os.IsNotExist(err)).To(gomega.BeTrue())
	})

	ginkgo.It("keys the default store by session, unkeyed when empty", func() {
		dir := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("XDG_STATE_HOME", dir)
		gomega.Expect(defaultStatePath("aaaa")).To(gomega.HaveSuffix("fleet-aaaa.json"))
		gomega.Expect(defaultStatePath("bbbb")).To(gomega.HaveSuffix("fleet-bbbb.json"))
		gomega.Expect(defaultStatePath("")).To(gomega.HaveSuffix("fleet-unkeyed.json"))
		gomega.Expect(defaultStatePath("  ")).To(gomega.HaveSuffix("fleet-unkeyed.json"))
		gomega.Expect(legacyStatePath("aaaa")).To(gomega.HaveSuffix("fleet-aaaa.json"))
		gomega.Expect(legacyStatePath("")).To(gomega.HaveSuffix("fleet-unkeyed.json"))
	})
})
