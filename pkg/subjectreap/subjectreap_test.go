// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package subjectreap_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/subjectreap"
)

func TestSubjectReap(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "subjectreap suite")
}

type recRunner struct {
	rc     int
	stdout string
	argv   [][]string
}

func (r *recRunner) Run(_ context.Context, argv []string) (int, string, string, error) {
	r.argv = append(r.argv, argv)
	return r.rc, r.stdout, "", nil
}

func deps(r subjectreap.Runner) subjectreap.Deps {
	return subjectreap.Deps{
		Runner:       r,
		Now:          func() time.Time { return time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC) },
		VaultCLICmd:  []string{"vault-cli"},
		LivenessCmd:  []string{"liveness-oracle"},
		AttentionCmd: []string{"attention-ask"},
	}
}

func run(argv ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	exit := subjectreap.RunWithDeps(context.Background(), argv, &stdout, &stderr, deps(&recRunner{stdout: "[]"}))
	return exit, stdout.String(), stderr.String()
}

var _ = ginkgo.Describe("CLI surface", func() {
	ginkgo.It("refuses an unknown flag", func() {
		exit, _, errOut := run("--nope")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(errOut).To(gomega.ContainSubstring("subject-reap.py: error: unrecognized arguments: --nope"))
	})
	ginkgo.It("parses --name=value and repeatable --vault-root", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.MkdirAll(filepath.Join(dir, "24 Goals"), 0o700)).To(gomega.Succeed())
		exit, out, _ := run("--vault-root="+dir, "--vault-root", dir, "--json")
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(strings.TrimSpace(out)).To(gomega.ContainSubstring(`"count": 0`))
	})
	ginkgo.It("accepts an empty configured vault list", func() {
		exit, out, _ := run()
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(out).To(gomega.ContainSubstring("SUMMARY | terminal=0 reap=0 silent=0 unknown=0"))
	})
	ginkgo.It("passes endpoint and registry dir to the liveness probe", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.MkdirAll(filepath.Join(dir, "24 Goals"), 0o700)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "24 Goals", "G.md"),
			[]byte("---\nstatus: completed\nclaude_session_id: s1\n---\n"), 0o600)).To(gomega.Succeed())
		runner := &recRunner{rc: 1, stdout: "[]"}
		var stdout, stderr bytes.Buffer
		exit := subjectreap.RunWithDeps(context.Background(),
			[]string{"--vault-root", dir, "--endpoint", "http://e", "--registry-dir", "/r"},
			&stdout, &stderr, deps(runner))
		gomega.Expect(exit).To(gomega.Equal(0))
		joined := ""
		for _, a := range runner.argv {
			joined += strings.Join(a, " ") + "\n"
		}
		gomega.Expect(joined).To(gomega.ContainSubstring("--check s1 --endpoint http://e --dir /r"))
	})
	ginkgo.It("reports an invalid-utf8 page as unreadable", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.MkdirAll(filepath.Join(dir, "24 Goals"), 0o700)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "24 Goals", "Bad.md"), []byte{0xff, 0xfe}, 0o600)).To(gomega.Succeed())
		exit, out, _ := run("--vault-root", dir)
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(out).To(gomega.ContainSubstring("page unreadable: invalid utf-8"))
	})
	ginkgo.It("escapes astral runes as surrogate pairs", func() {
		out := subjectreap.MarshalJSON(deps(&recRunner{}), []subjectreap.Row{{
			Vault: "v", Kind: "goal", Subject: "😀", Status: "completed",
			Session: "s", Field: "claude_session_id", Verdict: "silent", Reason: "r",
		}})
		gomega.Expect(out).To(gomega.ContainSubstring("\\ud83d\\ude00"))
	})
	ginkgo.It("posts a card and returns its item id", func() {
		var errOut strings.Builder
		card := subjectreap.PostCard(context.Background(), deps(&recRunner{stdout: "ITEM_ID: card-1\n"}),
			subjectreap.Row{Vault: "v", Kind: "goal", Subject: "G", Status: "completed", Session: "s1", Path: "/p"}, "", &errOut)
		gomega.Expect(card).NotTo(gomega.BeNil())
		gomega.Expect(*card).To(gomega.Equal("card-1"))
	})
})
