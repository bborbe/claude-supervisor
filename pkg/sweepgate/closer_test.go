// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"path/filepath"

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

var _ = ginkgo.Describe("maps the closer verdicts in-process", func() {
	ctx := context.Background()
	cfg := Config{Subject: "S", TranscriptDir: filepath.Join("..", "testdata", "reap-closer")}

	ginkgo.It("returns all four verdicts, including parked", func() {
		cases := []struct{ id, want string }{
			{"fixture-closed", "closed"},
			{"fixture-open", "open"},
			{"fixture-parked", "parked"},
			{"fixture-nocloser", "unreadable"},
			{"fixture-missing", "unreadable"},
		}
		for _, tc := range cases {
			result := CloserOf(ctx, cfg, tc.id)
			gomega.Expect(result).To(gomega.Equal(tc.want), tc.id)
			ginkgo.GinkgoWriter.Printf("case=%s result=%q", tc.id, result)
		}
	})

	ginkgo.It("spawns no interpreter: the gate holds no runner on this path", func() {
		// CloserOf takes no ExitRunner at all — the port is in-process — so the
		// interpreter that used to start per done-bucket row is gone by
		// construction, and a verdict still comes back.
		gomega.Expect(CloserOf(ctx, cfg, "fixture-closed")).To(gomega.Equal("closed"))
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
