// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost_test

import (
	"context"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/attentionaskpost"
)

var _ = ginkgo.Describe("FleetStateFromOutput", func() {
	ginkgo.It("returns the first tab field when exit is 0", func() {
		gomega.Expect(attentionaskpost.FleetStateFromOutput(0, "OK\trest")).To(gomega.Equal("OK"))
	})

	ginkgo.It("returns empty on a non-zero exit or empty stdout", func() {
		gomega.Expect(attentionaskpost.FleetStateFromOutput(1, "OK")).To(gomega.BeEmpty())
		gomega.Expect(attentionaskpost.FleetStateFromOutput(0, "  ")).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("FleetState", func() {
	writeWrapper := func(body string) string {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "wrapper")
		gomega.Expect(os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755)).To(gomega.Succeed())
		return path
	}

	ginkgo.It("returns the first field of the wrapper output", func() {
		path := writeWrapper(`printf 'OK\trest\n'`)
		gomega.Expect(os.Setenv("CLAUDE_WRAPPER_BIN", path)).To(gomega.Succeed())
		defer func() { _ = os.Unsetenv("CLAUDE_WRAPPER_BIN") }()
		gomega.Expect(attentionaskpost.FleetState(context.Background())).To(gomega.Equal("OK"))
	})

	ginkgo.It("returns empty on a non-zero exit", func() {
		path := writeWrapper(`printf 'OK\n'; exit 1`)
		gomega.Expect(os.Setenv("CLAUDE_WRAPPER_BIN", path)).To(gomega.Succeed())
		defer func() { _ = os.Unsetenv("CLAUDE_WRAPPER_BIN") }()
		gomega.Expect(attentionaskpost.FleetState(context.Background())).To(gomega.BeEmpty())
	})

	ginkgo.It("returns empty when the wrapper cannot run", func() {
		gomega.Expect(os.Setenv("CLAUDE_WRAPPER_BIN", "/nonexistent-wrapper")).To(gomega.Succeed())
		defer func() { _ = os.Unsetenv("CLAUDE_WRAPPER_BIN") }()
		gomega.Expect(attentionaskpost.FleetState(context.Background())).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("FleetManagerSID", func() {
	ginkgo.It("picks the newest fleet-branch registration", func() {
		dir := ginkgo.GinkgoT().TempDir()
		write := func(name, body string) {
			gomega.Expect(os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600)).To(gomega.Succeed())
		}
		write("aaa.json", `{"branch":"fleet","resolved_at":"2026-01-01T00:00:00Z"}`)
		write("bbb.json", `{"branch":"fleet","resolved_at":"2026-02-01T00:00:00Z"}`)
		write("ccc.json", `{"branch":"other","resolved_at":"2026-03-01T00:00:00Z"}`)
		gomega.Expect(os.Setenv("SUPERVISOR_WORKER_MANAGER_DIR", dir)).To(gomega.Succeed())
		defer func() { _ = os.Unsetenv("SUPERVISOR_WORKER_MANAGER_DIR") }()
		gomega.Expect(attentionaskpost.FleetManagerSID()).To(gomega.Equal("bbb"))
	})

	ginkgo.It("returns empty when the directory is unreadable", func() {
		gomega.Expect(os.Setenv("SUPERVISOR_WORKER_MANAGER_DIR", "/nonexistent-dir")).To(gomega.Succeed())
		defer func() { _ = os.Unsetenv("SUPERVISOR_WORKER_MANAGER_DIR") }()
		gomega.Expect(attentionaskpost.FleetManagerSID()).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("FleetManagerSIDLiveWith", func() {
	writeRegs := func() {
		dir := ginkgo.GinkgoT().TempDir()
		write := func(name, body string) {
			gomega.Expect(os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600)).To(gomega.Succeed())
		}
		write("aaa.json", `{"branch":"fleet","resolved_at":"2026-01-01T00:00:00Z"}`)
		write("bbb.json", `{"branch":"fleet","resolved_at":"2026-02-01T00:00:00Z"}`)
		write("ccc.json", `{"branch":"other","resolved_at":"2026-03-01T00:00:00Z"}`)
		gomega.Expect(os.Setenv("SUPERVISOR_WORKER_MANAGER_DIR", dir)).To(gomega.Succeed())
	}

	ginkgo.It("skips a registration the oracle reports absent", func() {
		writeRegs()
		defer func() { _ = os.Unsetenv("SUPERVISOR_WORKER_MANAGER_DIR") }()
		live := func(_ context.Context, sid string) *bool {
			alive := sid == "aaa"
			return &alive
		}
		gomega.Expect(attentionaskpost.FleetManagerSIDLiveWith(
			context.Background(), live)).To(gomega.Equal("aaa"))
	})

	ginkgo.It("keeps the newest candidate when liveness is unknown", func() {
		writeRegs()
		defer func() { _ = os.Unsetenv("SUPERVISOR_WORKER_MANAGER_DIR") }()
		live := func(_ context.Context, _ string) *bool { return nil }
		gomega.Expect(attentionaskpost.FleetManagerSIDLiveWith(
			context.Background(), live)).To(gomega.Equal("bbb"))
	})

	ginkgo.It("returns empty when every candidate is absent", func() {
		writeRegs()
		defer func() { _ = os.Unsetenv("SUPERVISOR_WORKER_MANAGER_DIR") }()
		live := func(_ context.Context, _ string) *bool {
			alive := false
			return &alive
		}
		gomega.Expect(attentionaskpost.FleetManagerSIDLiveWith(
			context.Background(), live)).To(gomega.BeEmpty())
	})
})
