// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main_test

import (
	"io"
	"os/exec"
	"syscall"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gexec"
)

func TestMain(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Main Suite")
}

var _ = AfterSuite(func() {
	gexec.CleanupBuildArtifacts()
})

var _ = Describe("Main", func() {
	// The binary's behaviour is covered in pkg/hook: Run, EncodeDecision and the
	// guards are all tested there against a buffer, so this spec only proves the
	// command compiles and links.
	It("compiles", func() {
		_, err := gexec.Build(".", "-mod=mod", "-buildvcs=false")
		Expect(err).NotTo(HaveOccurred())
	})

	// Run by hand the hook waits for a payload that never comes, so Ctrl+C has to
	// end it. The status must stay non-zero: `hook || exit 2` is what refuses the
	// tool call.
	DescribeTable("a signal ends a hook that is waiting on stdin",
		func(sig syscall.Signal) {
			// The import path, not ".": gexec names the binary after the path's base,
			// and "." yields the directory that holds it.
			path, err := gexec.Build(
				"github.com/bborbe/claude-supervisor/cmd/hook", "-mod=mod", "-buildvcs=false",
			)
			Expect(err).NotTo(HaveOccurred())

			command := exec.Command(path) // #nosec G204 -- path is the binary built above
			stdin, err := command.StdinPipe()
			Expect(err).NotTo(HaveOccurred())
			defer func() { _ = stdin.Close() }()

			session, err := gexec.Start(command, GinkgoWriter, GinkgoWriter)
			Expect(err).NotTo(HaveOccurred())
			defer session.Kill()

			// A partial payload keeps the read open, as a terminal does.
			_, err = io.WriteString(stdin, "{")
			Expect(err).NotTo(HaveOccurred())
			Consistently(session, 500*time.Millisecond).ShouldNot(gexec.Exit())

			session.Signal(sig)
			Eventually(session, 5*time.Second).Should(gexec.Exit())
			Expect(session.ExitCode()).NotTo(Equal(0))
		},
		Entry("SIGINT", syscall.SIGINT),
		Entry("SIGTERM", syscall.SIGTERM),
	)
})
