// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package reapheadless

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("CLI", func() {
	ctx := context.Background()

	ginkgo.Describe("ParseArgs", func() {
		ginkgo.It("parses ids and flags", func() {
			var errOut bytes.Buffer
			args, code, ok := ParseArgs([]string{"s1", "--dry-run", "--sessions-dir", "/x", "s2"}, &errOut)
			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(args.SessionIDs).To(gomega.Equal([]string{"s1", "s2"}))
			gomega.Expect(args.DryRun).To(gomega.BeTrue())
			gomega.Expect(args.SessionsDir).To(gomega.Equal("/x"))
		})

		ginkgo.It("accepts --all with no ids", func() {
			var errOut bytes.Buffer
			args, _, ok := ParseArgs([]string{"--all"}, &errOut)
			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(args.All).To(gomega.BeTrue())
		})

		ginkgo.It("exits 2 when no id and no --all", func() {
			var errOut bytes.Buffer
			_, code, ok := ParseArgs(nil, &errOut)
			gomega.Expect(ok).To(gomega.BeFalse())
			gomega.Expect(code).To(gomega.Equal(2))
			gomega.Expect(errOut.String()).To(gomega.ContainSubstring("pass at least one session id, or --all"))
		})

		ginkgo.It("accepts --sessions-dir=DIR", func() {
			var errOut bytes.Buffer
			args, _, ok := ParseArgs([]string{"--sessions-dir=/x", "s1"}, &errOut)
			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(args.SessionsDir).To(gomega.Equal("/x"))
		})

		ginkgo.It("exits 2 on an unknown flag", func() {
			var errOut bytes.Buffer
			_, code, ok := ParseArgs([]string{"--bogus", "s1"}, &errOut)
			gomega.Expect(ok).To(gomega.BeFalse())
			gomega.Expect(code).To(gomega.Equal(2))
		})
	})

	ginkgo.Describe("Run", func() {
		newDeps := func(dir string) Deps {
			return Deps{
				RegistryDir:  filepath.Join(dir, "sessions"),
				ProjectsDir:  filepath.Join(dir, "projects"),
				WrapperURL:   "http://127.0.0.1:1",
				LedgerURL:    "http://127.0.0.1:1",
				AttentionURL: "http://127.0.0.1:1",
				Now:          time.Unix(1797847200, 0),
			}
		}

		ginkgo.It("prints nothing-to-do for --all on an empty registry", func() {
			dir := ginkgo.GinkgoT().TempDir()
			gomega.Expect(os.MkdirAll(filepath.Join(dir, "sessions"), 0o755)).To(gomega.Succeed())
			var out, errOut bytes.Buffer
			code := Run(ctx, []string{"--all"}, &out, &errOut, newDeps(dir))
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out.String()).To(gomega.ContainSubstring("nothing to do"))
		})

		ginkgo.It("refuses an unknown session id with exit 1", func() {
			dir := ginkgo.GinkgoT().TempDir()
			gomega.Expect(os.MkdirAll(filepath.Join(dir, "sessions"), 0o755)).To(gomega.Succeed())
			var out, errOut bytes.Buffer
			code := Run(ctx, []string{"s-unknown"}, &out, &errOut, newDeps(dir))
			gomega.Expect(code).To(gomega.Equal(1))
			gomega.Expect(out.String()).To(gomega.HavePrefix("unknown-session-id\n"))
		})
	})
})

var _ = ginkgo.Describe("InFlightTool", func() {
	ginkgo.It("returns the tool for an open marker inside the window", func() {
		dir := ginkgo.GinkgoT().TempDir()
		body := `{"state":"open","ts":1797847000,"tool":"Bash"}`
		gomega.Expect(os.WriteFile(filepath.Join(dir, "s1.tool.json"), []byte(body), 0o644)).To(gomega.Succeed())
		tool := InFlightTool(dir, "s1", 1797847200)
		gomega.Expect(tool).NotTo(gomega.BeNil())
		gomega.Expect(*tool).To(gomega.Equal("Bash"))
	})

	ginkgo.It("returns nil past the window, when closed, and when absent", func() {
		dir := ginkgo.GinkgoT().TempDir()
		body := `{"state":"open","ts":1797845000,"tool":"Bash"}`
		gomega.Expect(os.WriteFile(filepath.Join(dir, "s1.tool.json"), []byte(body), 0o644)).To(gomega.Succeed())
		gomega.Expect(InFlightTool(dir, "s1", 1797847200)).To(gomega.BeNil())
		body = `{"state":"closed","ts":1797847199,"tool":"Bash"}`
		gomega.Expect(os.WriteFile(filepath.Join(dir, "s2.tool.json"), []byte(body), 0o644)).To(gomega.Succeed())
		gomega.Expect(InFlightTool(dir, "s2", 1797847200)).To(gomega.BeNil())
		gomega.Expect(InFlightTool(dir, "missing", 1797847200)).To(gomega.BeNil())
	})
})
