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

var _ = ginkgo.Describe("open-queue subcommand wiring", func() {
	ginkgo.It("registers the open-queue helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("open-queue"))
	})

	ginkgo.It("reads the target from a valid supervisor config", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "config.json")
		gomega.Expect(os.WriteFile(path, []byte(`{"spawn":{"maxWorkerSoft":12}}`), 0o600)).
			To(gomega.Succeed())
		ginkgo.GinkgoT().Setenv("SUPERVISOR_CONFIG", path)
		ginkgo.GinkgoT().Setenv(pkg.EnvMaxConcurrent, "")
		ginkgo.GinkgoT().Setenv(pkg.EnvMaxConcurrentHard, "")

		target, ok := openQueueTarget(context.Background())

		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(target).NotTo(gomega.BeNil())
		gomega.Expect(*target).To(gomega.Equal(12))
	})

	ginkgo.It("treats a malformed config as UNKNOWN, never the default", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "config.json")
		gomega.Expect(os.WriteFile(path, []byte(`{not json`), 0o600)).To(gomega.Succeed())
		ginkgo.GinkgoT().Setenv("SUPERVISOR_CONFIG", path)

		_, ok := openQueueTarget(context.Background())

		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("resolves the documented default when the config file is absent", func() {
		dir := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("SUPERVISOR_CONFIG", filepath.Join(dir, "absent.json"))
		ginkgo.GinkgoT().Setenv(pkg.EnvMaxConcurrent, "")
		ginkgo.GinkgoT().Setenv(pkg.EnvMaxConcurrentHard, "")

		target, ok := openQueueTarget(context.Background())

		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(target).NotTo(gomega.BeNil())
		gomega.Expect(*target).To(gomega.Equal(pkg.DefaultMaxConcurrent))
	})

	ginkgo.It("reads the subject stand-down from the page's running field", func() {
		vault := ginkgo.GinkgoT().TempDir()
		page := filepath.Join(vault, "24 Goals", "Some Goal.md")
		gomega.Expect(os.MkdirAll(filepath.Dir(page), 0o700)).To(gomega.Succeed())

		gomega.Expect(os.WriteFile(page, []byte("---\nrunning: false\n---\n"), 0o600)).To(gomega.Succeed())
		gomega.Expect(openQueueStopped(vault, "Some Goal", "goal")).To(gomega.BeTrue())

		stateDir := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("MANAGER_LIVENESS_STATE_DIR", stateDir)
		gomega.Expect(os.WriteFile(
			filepath.Join(stateDir, "goal--some-goal.stopped"), []byte(""), 0o600,
		)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(page, []byte("---\nrunning: true\n---\n"), 0o600)).To(gomega.Succeed())
		gomega.Expect(openQueueStopped(vault, "Some Goal", "goal")).To(gomega.BeFalse())

		gomega.Expect(os.WriteFile(page, []byte("---\nstatus: in_progress\n---\n"), 0o600)).To(gomega.Succeed())
		gomega.Expect(openQueueStopped(vault, "Some Goal", "goal")).To(gomega.BeFalse())
	})

	ginkgo.It("reports a missing approved-not-started script as an error, never an empty queue", func() {
		home := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("HOME", home)

		_, err := openQueueApproved(context.Background(), "unused-tasks-dir")

		gomega.Expect(err).To(gomega.HaveOccurred())
	})
})
