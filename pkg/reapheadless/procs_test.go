// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package reapheadless

import (
	"context"
	"errors"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("process seams", func() {
	ctx := context.Background()

	fakeRun := func(answers map[string]string, fail map[string]bool) CommandRunner {
		return func(_ context.Context, name string, args ...string) (string, error) {
			key := name + " " + strings.Join(args, " ")
			if fail[key] {
				return "", errors.New("boom")
			}
			return answers[key], nil
		}
	}

	ginkgo.It("Watchers returns non-helper children only", func() {
		run := fakeRun(map[string]string{
			"pgrep -P 100":       "201\n202\n203\n",
			"ps -o args= -p 201": "uvx mcp-obsidian",
			"ps -o args= -p 202": "bash -c 'sleep 30'",
			"ps -o args= -p 203": "node /x/@modelcontextprotocol/server-filesystem",
		}, nil)
		children, ok := Watchers(ctx, run, 100)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(children).To(gomega.Equal([]string{"202"}))
	})

	ginkgo.It("Watchers returns an empty non-nil slice when no child is listed", func() {
		run := fakeRun(map[string]string{"pgrep -P 100": ""}, nil)
		children, ok := Watchers(ctx, run, 100)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(children).ToNot(gomega.BeNil())
		gomega.Expect(children).To(gomega.BeEmpty())
	})

	ginkgo.It("Watchers reports the tree unreadable when pgrep fails", func() {
		run := fakeRun(nil, map[string]bool{"pgrep -P 100": true})
		children, ok := Watchers(ctx, run, 100)
		gomega.Expect(ok).To(gomega.BeFalse())
		gomega.Expect(children).To(gomega.BeNil())
	})

	ginkgo.It("Watchers reports the tree unreadable when a child's ps fails", func() {
		run := fakeRun(map[string]string{"pgrep -P 100": "201\n"},
			map[string]bool{"ps -o args= -p 201": true})
		_, ok := Watchers(ctx, run, 100)
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("ProcessStart normalises the ps whitespace", func() {
		run := fakeRun(map[string]string{
			"ps -o lstart= -p 100": "  Mon Dec 21 10:00:00 2026  \n",
		}, nil)
		gomega.Expect(ProcessStart(ctx, run, 100)).To(gomega.Equal("Mon Dec 21 10:00:00 2026"))
	})

	ginkgo.It("ProcessStart returns empty when ps fails", func() {
		run := fakeRun(nil, map[string]bool{"ps -o lstart= -p 100": true})
		gomega.Expect(ProcessStart(ctx, run, 100)).To(gomega.BeEmpty())
	})

	ginkgo.It("ProcessStart returns empty for blank output", func() {
		run := fakeRun(map[string]string{"ps -o lstart= -p 100": "   \n"}, nil)
		gomega.Expect(ProcessStart(ctx, run, 100)).To(gomega.BeEmpty())
	})

	ginkgo.It("ExecRunner returns stdout on a non-zero exit status", func() {
		out, err := ExecRunner(ctx, "sh", "-c", "echo hi; exit 1")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(out).To(gomega.Equal("hi\n"))
	})

	ginkgo.It("ExecRunner returns an error for a missing binary", func() {
		_, err := ExecRunner(ctx, "definitely-not-a-real-binary-xyz")
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("Watchers reads pgrep exit-1 (no children) as empty, not unreadable", func() {
		run := func(_ context.Context, name string, args ...string) (string, error) {
			if name == "pgrep" {
				return "", nil // ExecRunner returns empty stdout, nil error for exit 1
			}
			return "", errors.New("unexpected")
		}
		children, ok := Watchers(ctx, run, 100)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(children).To(gomega.BeEmpty())
	})
})
