// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package observablereprobe_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/observablereprobe"
)

func TestObservableReprobe(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Observable Reprobe Suite")
}

func nums(observables []observablereprobe.Observable) []int {
	out := make([]int, 0, len(observables))
	for _, obs := range observables {
		out = append(out, obs.Number)
	}
	return out
}

var _ = ginkgo.Describe("Observables", func() {
	ginkgo.It("reads a full GitHub URL", func() {
		obs := observablereprobe.Observables("see https://github.com/bborbe/nuke/pull/786", "")
		gomega.Expect(obs).To(gomega.HaveLen(1))
		gomega.Expect(obs[0].Repo).To(gomega.Equal("bborbe/nuke"))
		gomega.Expect(obs[0].Number).To(gomega.Equal(786))
	})

	ginkgo.It("reads a scheme-less URL", func() {
		obs := observablereprobe.Observables("github.com/o/r/pull/12", "")
		gomega.Expect(obs).To(gomega.HaveLen(1))
		gomega.Expect(obs[0].Repo).To(gomega.Equal("o/r"))
	})

	ginkgo.It("absorbs a URL fragment so it is not a second observable", func() {
		obs := observablereprobe.Observables("github.com/o/r/pull/786#issuecomment-1", "")
		gomega.Expect(nums(obs)).To(gomega.Equal([]int{786}))
	})

	ginkgo.It("reads an owner/repo#n reference", func() {
		obs := observablereprobe.Observables("bborbe/claude-supervisor#786 MERGED", "")
		gomega.Expect(obs).To(gomega.HaveLen(1))
		gomega.Expect(obs[0].Repo).To(gomega.Equal("bborbe/claude-supervisor"))
	})

	ginkgo.It("resolves a bare PR number through --repo", func() {
		obs := observablereprobe.Observables("PR #786 merged", "bborbe/nuke")
		gomega.Expect(obs).To(gomega.HaveLen(1))
		gomega.Expect(obs[0].Repo).To(gomega.Equal(""))
		gomega.Expect(obs[0].Number).To(gomega.Equal(786))
	})

	ginkgo.It("collects every named PR, not just the first", func() {
		obs := observablereprobe.Observables("PR #786 merged and PR #791 reviewed", "bborbe/nuke")
		gomega.Expect(nums(obs)).To(gomega.Equal([]int{786, 791}))
	})

	ginkgo.It("collects a mixed-shape pair", func() {
		obs := observablereprobe.Observables("bot verdict on PR #119 head ee0fd9c or nuke #939 head 2ed9c4c", "")
		gomega.Expect(nums(obs)).To(gomega.Equal([]int{119, 939}))
	})

	ginkgo.It("dedups two references to the same resolved PR", func() {
		obs := observablereprobe.Observables("PR #786 and bborbe/x#786", "bborbe/x")
		gomega.Expect(obs).To(gomega.HaveLen(1))
	})

	ginkgo.It("does not dedup a bare number against a qualified one when no repo is given", func() {
		obs := observablereprobe.Observables("PR #786 and bborbe/x#786", "")
		gomega.Expect(obs).To(gomega.HaveLen(2))
	})

	ginkgo.It("returns nothing for a declaration that names no PR", func() {
		gomega.Expect(observablereprobe.Observables("a reply from the vendor", "")).To(gomega.BeNil())
		gomega.Expect(observablereprobe.Observables("", "")).To(gomega.BeNil())
	})
})

var _ = ginkgo.Describe("Verdict", func() {
	merged := func(string, int) (map[string]any, error) {
		return map[string]any{"state": "MERGED", "reviewDecision": "APPROVED", "mergeStateStatus": "CLEAN"}, nil
	}
	open := func(string, int) (map[string]any, error) {
		return map[string]any{"state": "OPEN", "reviewDecision": "REVIEW_REQUIRED", "mergeStateStatus": "BLOCKED"}, nil
	}
	closed := func(string, int) (map[string]any, error) {
		return map[string]any{"state": "CLOSED"}, nil
	}
	failing := func(string, int) (map[string]any, error) {
		return nil, errors.New("gh exploded")
	}

	ginkgo.It("resumes when every named PR cleared", func() {
		v, reason := observablereprobe.Verdict(
			[]observablereprobe.Observable{{Kind: "pr", Repo: "o/r", Number: 1}, {Kind: "pr", Repo: "o/r", Number: 2}},
			merged, "")
		gomega.Expect(v).To(gomega.Equal(observablereprobe.Resumed))
		gomega.Expect(reason).To(gomega.ContainSubstring("o/r#1 MERGED"))
		gomega.Expect(reason).To(gomega.ContainSubstring("o/r#2 MERGED"))
	})

	ginkgo.It("stays blocked when one of two is still open", func() {
		v, _ := observablereprobe.Verdict(
			[]observablereprobe.Observable{{Kind: "pr", Repo: "o/r", Number: 1}, {Kind: "pr", Repo: "o/r", Number: 2}},
			func(repo string, n int) (map[string]any, error) {
				if n == 1 {
					return merged(repo, n)
				}
				return open(repo, n)
			}, "")
		gomega.Expect(v).To(gomega.Equal(observablereprobe.StillBlocked))
	})

	ginkgo.It("is unprobeable on a failed probe, never a clearance", func() {
		v, reason := observablereprobe.Verdict(
			[]observablereprobe.Observable{{Kind: "pr", Repo: "o/r", Number: 1}}, failing, "")
		gomega.Expect(v).To(gomega.Equal(observablereprobe.Unprobeable))
		gomega.Expect(reason).To(gomega.ContainSubstring("probe failed"))
	})

	ginkgo.It("is unprobeable when the declaration names nothing", func() {
		v, _ := observablereprobe.Verdict(nil, merged, "")
		gomega.Expect(v).To(gomega.Equal(observablereprobe.Unprobeable))
	})

	ginkgo.It("is unprobeable for a bare number with no repo", func() {
		v, reason := observablereprobe.Verdict(
			[]observablereprobe.Observable{{Kind: "pr", Number: 5}}, merged, "")
		gomega.Expect(v).To(gomega.Equal(observablereprobe.Unprobeable))
		gomega.Expect(reason).To(gomega.ContainSubstring("names no repo"))
	})

	ginkgo.It("treats CLOSED as a clearance, distinct from MERGED", func() {
		v, reason := observablereprobe.Verdict(
			[]observablereprobe.Observable{{Kind: "pr", Repo: "o/r", Number: 1}}, closed, "")
		gomega.Expect(v).To(gomega.Equal(observablereprobe.Resumed))
		gomega.Expect(reason).To(gomega.ContainSubstring("CLOSED without merging"))
	})

	ginkgo.It("quotes the merge state for a still-open PR", func() {
		_, reason := observablereprobe.Verdict(
			[]observablereprobe.Observable{{Kind: "pr", Repo: "o/r", Number: 1}}, open, "")
		gomega.Expect(reason).To(gomega.ContainSubstring("review REVIEW_REQUIRED"))
		gomega.Expect(reason).To(gomega.ContainSubstring("merge BLOCKED"))
	})
})

var _ = ginkgo.Describe("Run", func() {
	ginkgo.It("refuses a repo that is not owner/repo", func() {
		_, _, err := observablereprobe.Run("PR #1", "not-a-repo")
		gomega.Expect(err).To(gomega.HaveOccurred())
	})
})

var _ = ginkgo.It("a child of gh that keeps the pipe open does not outlive the deadline", func() {
	dir := ginkgo.GinkgoT().TempDir()
	script := "#!/bin/sh\nsleep 6 &\nsleep 6\n"
	gomega.Expect(os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o700)).To(gomega.Succeed())
	ginkgo.GinkgoT().Setenv("PATH", dir+":"+os.Getenv("PATH"))
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	start := time.Now()
	_, err := observablereprobe.ProbePRFields(ctx, "o/r", 1, "state")
	gomega.Expect(err).To(gomega.HaveOccurred())
	gomega.Expect(time.Since(start)).To(gomega.BeNumerically("<", 4*time.Second))
})
