// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetkeepalive_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetkeepalive"
)

var _ = Describe("Runner", func() {
	var (
		out    *bytes.Buffer
		runner *fleetkeepalive.Runner
		ledger []string
	)

	BeforeEach(func() {
		out = &bytes.Buffer{}
		ledger = nil
		runner = &fleetkeepalive.Runner{
			Out:  out,
			Read: func(string) []string { return ledger },
		}
	})

	run := func(args ...string) int {
		return runner.Run(context.Background(), append([]string{"--ledger", "/tmp/ledger.txt"}, args...))
	}

	It("answers ok inside the limit", func() {
		ledger = []string{"2026-12-10T00:00:00Z digest=abc123 age=71s limit=1080s"}
		Expect(run()).To(Equal(0))
		Expect(out.String()).To(HavePrefix("ok\ndigest abc123 is 71s old, inside its 1080s limit"))
	})

	It("answers stale past the limit, with exit 10", func() {
		ledger = []string{"2026-12-10T00:00:00Z digest=abc123 age=9030s limit=1080s"}
		Expect(run()).To(Equal(10))
		Expect(out.String()).To(HavePrefix("stale\ndigest abc123 is 9030s old against a 1080s limit"))
		Expect(out.String()).To(ContainSubstring("a heartbeat will read OK throughout"))
	})

	It("answers unknown, never 'fine', when the ledger carries no reading", func() {
		Expect(run()).To(Equal(2))
		Expect(out.String()).To(HavePrefix("unknown\nno readable digest reading in /tmp/ledger.txt"))
	})

	It("answers unknown when the last line carries no age or limit", func() {
		ledger = []string{"2026-12-10T00:00:00Z digest=abc123 age=71s limit=1080s", "just a note"}
		Expect(run()).To(Equal(2))
	})

	It("reads the LAST line, so a stale tail beats an ok head", func() {
		ledger = []string{
			"digest=old age=5s limit=1080s",
			"digest=new age=5000s limit=1080s",
		}
		Expect(run()).To(Equal(10))
		Expect(out.String()).To(ContainSubstring("digest new"))
	})

	It("skips trailing blank lines", func() {
		ledger = []string{"digest=abc age=5s limit=1080s", "", "  "}
		Expect(run()).To(Equal(0))
	})

	It("prints '-' as the digest when the line names none", func() {
		ledger = []string{"age=5s limit=1080s"}
		Expect(run()).To(Equal(0))
		Expect(out.String()).To(ContainSubstring("digest - is 5s old"))
	})

	It("treats a missing --ledger value as unknown rather than reading a default", func() {
		Expect(runner.Run(context.Background(), []string{"--ledger"})).To(Equal(2))
		Expect(out.String()).To(HavePrefix("unknown"))
	})
})

var _ = Describe("tailLines", func() {
	var dir string

	BeforeEach(func() { dir = GinkgoT().TempDir() })

	It("reads a small ledger whole", func() {
		path := filepath.Join(dir, "ledger.txt")
		Expect(os.WriteFile(path, []byte("a\nb\n"), 0o600)).To(Succeed())
		runner := &fleetkeepalive.Runner{Out: &bytes.Buffer{}}
		Expect(runner.Run(context.Background(), []string{"--ledger", path})).To(Equal(2), "no age/limit in that body")
	})

	It("drops the partial first line when the seek lands inside one, and finds a valid tail", func() {
		path := filepath.Join(dir, "ledger.txt")
		head := strings.Repeat("x", fleetkeepalive.TailBytes)
		body := head + "partial-age=1s limit=2s\n" + "digest=real age=9s limit=1080s\n"
		Expect(os.WriteFile(path, []byte(body), 0o600)).To(Succeed())
		out := &bytes.Buffer{}
		runner := &fleetkeepalive.Runner{Out: out}
		Expect(runner.Run(context.Background(), []string{"--ledger", path})).To(Equal(0))
		Expect(out.String()).To(ContainSubstring("digest real is 9s old"))
	})
})
