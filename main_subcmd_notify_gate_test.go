// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var (
	notifyGateBinaryOnce     sync.Once
	notifyGateBinaryResolved string
	notifyGateBinaryErr      error
)

// notifyGateBinaryFromEnv is CLAUDE_WRAPPER_BIN as the test process started. It is read at
// package init so a spec that mutates the variable mid-run cannot redirect this spec to
// another binary: a bare `claude-wrapper` is not on PATH in CI, and on a machine with the
// cask installed it would test the installed binary instead of this tree's.
var notifyGateBinaryFromEnv = os.Getenv("CLAUDE_WRAPPER_BIN")

// notifyGateBinaryPath resolves the claude-wrapper binary under test: CLAUDE_WRAPPER_BIN wins
// (`make go-test` builds it from this tree), else the root package is built once.
func notifyGateBinaryPath() (string, error) {
	notifyGateBinaryOnce.Do(func() {
		if notifyGateBinaryFromEnv != "" {
			notifyGateBinaryResolved = notifyGateBinaryFromEnv
			return
		}
		dir, err := os.MkdirTemp("", "notify-gate-wrapper-")
		if err != nil {
			notifyGateBinaryErr = err
			return
		}
		notifyGateBinaryResolved = filepath.Join(dir, "claude-wrapper")
		build := exec.Command("go", "build", "-o", notifyGateBinaryResolved, ".")
		build.Stdout = os.Stderr
		build.Stderr = os.Stderr
		notifyGateBinaryErr = build.Run()
	})
	return notifyGateBinaryResolved, notifyGateBinaryErr
}

// waitBlockedOnStdin waits until the child is sleeping on the stdin read, so the 1s
// deadline is measured from a ready process instead of from spawn — under a loaded
// `go test ./...` the start-up alone can otherwise eat the whole second.
func waitBlockedOnStdin(pid int) bool {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		out, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output() // #nosec G204 -- the pid is the child this test started
		if err == nil && strings.Contains(string(out), "S") {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

var _ = ginkgo.Describe("notify-gate subcommand", func() {
	// Run by hand the command waits on a sweep that never arrives; Ctrl+C must end it
	// non-zero within 1s instead of hanging until stdin closes.
	ginkgo.DescribeTable("a signal ends notify-gate while it waits on stdin",
		func(sig syscall.Signal) {
			binary, err := notifyGateBinaryPath()
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			command := exec.Command(binary, "notify-gate", "--layer", "worker") // #nosec G204 -- the binary under test
			stdin, err := command.StdinPipe()
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			defer func() { _ = stdin.Close() }()
			gomega.Expect(command.Start()).To(gomega.Succeed())
			ginkgo.DeferCleanup(func() {
				if command.Process != nil {
					_ = command.Process.Kill()
				}
			})
			exited := make(chan error, 1)
			go func() { exited <- command.Wait() }()

			// A partial payload keeps the read open, as a terminal does.
			_, err = io.WriteString(stdin, "{")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(waitBlockedOnStdin(command.Process.Pid)).To(gomega.BeTrue(),
				"notify-gate did not block on stdin")
			gomega.Consistently(exited, 200*time.Millisecond).ShouldNot(gomega.Receive())

			started := time.Now()
			gomega.Expect(command.Process.Signal(sig)).To(gomega.Succeed())
			gomega.Eventually(exited, time.Second).Should(gomega.Receive())
			gomega.Expect(time.Since(started)).To(gomega.BeNumerically("<", time.Second))
			gomega.Expect(command.ProcessState).NotTo(gomega.BeNil())
			// > 0, not merely != 0: Go reports -1 when the default signal action killed the
			// process, which means the signal arrived before the trap was installed and the
			// spec never exercised the fix.
			gomega.Expect(command.ProcessState.ExitCode()).To(gomega.BeNumerically(">", 0))
		},
		ginkgo.Entry("SIGINT", syscall.SIGINT),
		ginkgo.Entry("SIGTERM", syscall.SIGTERM),
	)
})
