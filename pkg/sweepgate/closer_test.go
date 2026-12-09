// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	stderrors "errors"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// fakeExitRunner is a scripted ExitRunner: it never spawns anything.
type fakeExitRunner struct {
	stdout   []byte
	exitCode int
	err      error
	calls    int
	lastName string
	lastArgs []string
}

func (f *fakeExitRunner) Run(
	_ context.Context, name string, args ...string,
) ([]byte, int, error) {
	f.calls++
	f.lastName = name
	f.lastArgs = args
	return f.stdout, f.exitCode, f.err
}

var _ = ginkgo.Describe("maps the closer exit codes", func() {
	ctx := context.Background()
	cfg := Config{Subject: "S"}

	ginkgo.It("maps reap-closer.py exits to closed / open / unreadable", func() {
		cases := []struct {
			name string
			exit int
			err  error
			want string
		}{
			{name: "closed", exit: 0, want: "closed"},
			{name: "open", exit: 1, want: "open"},
			{name: "unreadable-exit", exit: 2, want: "unreadable"},
			{name: "unparsable", exit: 99, want: "unreadable"},
			{name: "spawn-failure", exit: -1, err: stderrors.New("spawn failed"), want: "unreadable"},
		}
		for _, tc := range cases {
			runner := &fakeExitRunner{exitCode: tc.exit, err: tc.err}
			result := CloserOf(ctx, runner, cfg, "session-1")
			gomega.Expect(result).To(gomega.Equal(tc.want))
			ginkgo.GinkgoWriter.Printf("case=%s exit=%d result=%q", tc.name, tc.exit, result)
		}
	})

	ginkgo.It("renders the close line in-process: a live verdict is runnable, absent declines", func() {
		line, err := CloseLine(ctx, nil, cfg, "Task", "session-1", "live", "open")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(line).To(gomega.ContainSubstring("✅ DONE — CLOSE:"))

		line, err = CloseLine(ctx, nil, cfg, "Task", "session-1", "absent", "open")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(line).To(gomega.Equal(""))
	})

	ginkgo.It("renders a task name verbatim (in-process, no shell)", func() {
		line, err := CloseLine(ctx, nil, cfg, `evil $(rm -rf /) %s`, "session-1", "live", "open")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(line).To(gomega.ContainSubstring(`evil $(rm -rf /) %s`))
	})
})
