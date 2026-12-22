// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package reapheadless

import (
	"context"
	"errors"
	"os"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var errFake = errors.New("boom")

var _ = ginkgo.Describe("ownership resolution", func() {
	ctx := context.Background()

	psRunner := func(parents map[string]string) CommandRunner {
		return func(_ context.Context, name string, args ...string) (string, error) {
			if name != "ps" {
				return "", nil
			}
			pid := args[len(args)-1]
			return parents[pid], nil
		}
	}

	ginkgo.It("PidAlive is true for this process and false for a non-positive pid", func() {
		gomega.Expect(PidAlive(os.Getpid())).To(gomega.BeTrue())
		gomega.Expect(PidAlive(0)).To(gomega.BeFalse())
		gomega.Expect(PidAlive(-1)).To(gomega.BeFalse())
	})

	ginkgo.It("ParentPID reads the parent and keeps unreadable apart from no-parent", func() {
		run := psRunner(map[string]string{"100": "42\n"})
		parent, ok := ParentPID(ctx, run, 100)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(parent).To(gomega.Equal(42))

		run = psRunner(map[string]string{"100": ""})
		parent, ok = ParentPID(ctx, run, 100)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(parent).To(gomega.Equal(0))

		failing := func(context.Context, string, ...string) (string, error) {
			return "", errFake
		}
		_, ok = ParentPID(ctx, failing, 100)
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("IsAncestor walks the parent chain", func() {
		run := psRunner(map[string]string{"30": "20\n", "20": "10\n", "10": "1\n"})
		gomega.Expect(IsAncestor(ctx, run, 10, 30)).To(gomega.BeTrue())
		gomega.Expect(IsAncestor(ctx, run, 20, 30)).To(gomega.BeTrue())
		gomega.Expect(IsAncestor(ctx, run, 30, 10)).To(gomega.BeFalse())
	})

	ginkgo.It("ResolveOwnedTarget returns empty when no entry claims the id", func() {
		got := ResolveOwnedTarget(ctx, psRunner(nil), nil, "s1", func(int) bool { return true })
		gomega.Expect(got.Path).To(gomega.BeEmpty())
	})

	ginkgo.It("ResolveOwnedTarget returns the single claimant", func() {
		entries := []RegistryRecord{
			{Path: "/sessions/a.json", Record: map[string]any{"sessionId": "s1", "pid": 1}},
		}
		got := ResolveOwnedTarget(ctx, psRunner(nil), entries, "s1", func(int) bool { return true })
		gomega.Expect(got.Path).To(gomega.Equal("/sessions/a.json"))
		gomega.Expect(got.Note).To(gomega.BeEmpty())
	})

	ginkgo.It("ResolveOwnedTarget picks the only live pid and notes it", func() {
		entries := []RegistryRecord{
			{Path: "/sessions/a.json", Record: map[string]any{"sessionId": "s1", "pid": 1}},
			{Path: "/sessions/b.json", Record: map[string]any{"sessionId": "s1", "pid": 2}},
		}
		alive := func(pid int) bool { return pid == 2 }
		got := ResolveOwnedTarget(ctx, psRunner(nil), entries, "s1", alive)
		gomega.Expect(got.Path).To(gomega.Equal("/sessions/b.json"))
		gomega.Expect(got.Note).To(gomega.Equal(
			"2 registry entries claim s1; resolved to the only live pid 2 (b.json)"))
	})

	ginkgo.It("ResolveOwnedTarget picks the descendant when two are alive", func() {
		entries := []RegistryRecord{
			{Path: "/sessions/wrapper.json", Record: map[string]any{"sessionId": "s1", "pid": 20}},
			{Path: "/sessions/child.json", Record: map[string]any{"sessionId": "s1", "pid": 30}},
		}
		run := psRunner(map[string]string{"30": "20\n", "20": "10\n", "10": "1\n"})
		got := ResolveOwnedTarget(ctx, run, entries, "s1", func(int) bool { return true })
		gomega.Expect(got.Path).To(gomega.Equal("/sessions/child.json"))
		gomega.Expect(got.Note).To(gomega.Equal(
			"2 registry entries claim s1; resolved to the descendant pid 30 (child.json)"))
	})

	ginkgo.It("ResolveOwnedTarget refuses unrelated live claimants as ambiguous", func() {
		entries := []RegistryRecord{
			{Path: "/sessions/a.json", Record: map[string]any{"sessionId": "s1", "pid": 20}},
			{Path: "/sessions/b.json", Record: map[string]any{"sessionId": "s1", "pid": 30}},
		}
		run := psRunner(map[string]string{"20": "1\n", "30": "1\n"})
		got := ResolveOwnedTarget(ctx, run, entries, "s1", func(int) bool { return true })
		gomega.Expect(got.Path).To(gomega.Equal("ambiguous"))
		gomega.Expect(got.Ambiguous).To(gomega.HaveLen(2))
		gomega.Expect(got.Record).To(gomega.BeNil())
	})
})
