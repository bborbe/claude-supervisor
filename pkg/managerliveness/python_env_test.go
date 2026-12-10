// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness_test

import (
	"context"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/managerliveness"
)

var _ = ginkgo.Describe("MANAGER_LIVENESS_PYTHON", func() {
	ginkgo.It("selects the interpreter the live-worker count runs", func() {
		dir := ginkgo.GinkgoT().TempDir()
		fake := filepath.Join(dir, "fake-python")
		gomega.Expect(os.WriteFile(fake, []byte("#!/bin/sh\necho '[\"w1\", \"w2\"]'\n"), 0o755)).To(gomega.Succeed())
		ginkgo.GinkgoT().Setenv("MANAGER_LIVENESS_PYTHON", fake)

		workers, known := managerliveness.NewPythonLiveWorkers(dir).LiveWorkers(context.Background(), "manager")
		gomega.Expect(known).To(gomega.BeTrue())
		gomega.Expect(workers).To(gomega.Equal([]string{"w1", "w2"}))
	})

	ginkgo.It("is not resolved from PATH when unset and the homebrew python exists", func() {
		if _, err := os.Stat("/opt/homebrew/bin/python3"); err != nil {
			ginkgo.Skip("no /opt/homebrew/bin/python3 here; PATH is the documented fallback")
		}
		dir := ginkgo.GinkgoT().TempDir()
		pathPython := filepath.Join(dir, "python3")
		gomega.Expect(os.WriteFile(pathPython, []byte("#!/bin/sh\necho '[\"from-path\"]'\n"), 0o755)).To(gomega.Succeed())
		ginkgo.GinkgoT().Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
		ginkgo.GinkgoT().Setenv("MANAGER_LIVENESS_PYTHON", "")

		workers, _ := managerliveness.NewPythonLiveWorkers(dir).LiveWorkers(context.Background(), "manager")
		gomega.Expect(workers).NotTo(gomega.ContainElement("from-path"))
	})
})
