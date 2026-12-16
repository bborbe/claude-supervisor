// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

var _ = ginkgo.Describe("VaultCLIRunningClearer", func() {
	newScript := func(body string) (string, string) {
		dir := ginkgo.GinkgoT().TempDir()
		argvFile := filepath.Join(dir, "argv")
		script := filepath.Join(dir, "fake-vault-cli")
		gomega.Expect(os.WriteFile(
			script,
			[]byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > "+argvFile+"\n"+body+"\n"),
			0o755,
		)).To(gomega.Succeed())
		return script, argvFile
	}

	ginkgo.It("writes running false with the vault, kind, subject and field", func() {
		script, argvFile := newScript("")
		clearer := managerfleet.VaultCLIRunningClearer{Binary: script}
		gomega.Expect(clearer.ClearRunning(
			context.Background(), "goal", "private-personal", "A Goal",
		)).To(gomega.Succeed())
		raw, err := os.ReadFile(argvFile)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(strings.Split(strings.TrimSpace(string(raw)), "\n")).To(gomega.Equal(
			[]string{"--vault", "private-personal", "goal", "set", "--", "A Goal", "running", "false"},
		))
	})

	ginkgo.It("reports a failed write", func() {
		script, _ := newScript("echo 'vault not found' >&2\nexit 1")
		clearer := managerfleet.VaultCLIRunningClearer{Binary: script}
		gomega.Expect(clearer.ClearRunning(
			context.Background(), "goal", "private-personal", "A Goal",
		)).To(gomega.HaveOccurred())
	})

	ginkgo.It("skips the fleet tier, which has no page", func() {
		clearer := managerfleet.VaultCLIRunningClearer{Binary: "/nonexistent/vault-cli"}
		gomega.Expect(clearer.ClearRunning(
			context.Background(), "fleet", "private-personal", "Fleet Manager",
		)).To(gomega.Succeed())
	})

	ginkgo.It("refuses an empty or dash-prefixed subject and vault", func() {
		clearer := managerfleet.VaultCLIRunningClearer{Binary: "/nonexistent/vault-cli"}
		gomega.Expect(clearer.ClearRunning(
			context.Background(), "goal", "v", "",
		)).To(gomega.HaveOccurred())
		gomega.Expect(clearer.ClearRunning(
			context.Background(), "goal", "v", "-x",
		)).To(gomega.HaveOccurred())
		gomega.Expect(clearer.ClearRunning(
			context.Background(), "goal", "", "A Goal",
		)).To(gomega.HaveOccurred())
		gomega.Expect(clearer.ClearRunning(
			context.Background(), "goal", "-v", "A Goal",
		)).To(gomega.HaveOccurred())
	})
})
