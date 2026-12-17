// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package blockedrowrouting_test

import (
	"bytes"
	"context"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/blockedrowrouting"
	"github.com/bborbe/claude-supervisor/pkg/escalationmanager"
)

func chainResolver() blockedrowrouting.Resolver {
	return func(_ context.Context, _ string) (escalationmanager.Result, error) {
		return escalationmanager.Result{
			Manager: "Topic Manager",
			Source:  escalationmanager.SourceChain,
		}, nil
	}
}

var _ = ginkgo.Describe("blocked-row-routing CLI", func() {
	ginkgo.It("prints ROUTE when the row is ownerless", func() {
		var stdout, stderr bytes.Buffer
		exit := blockedrowrouting.RunWithResolver(
			context.Background(), chainResolver(),
			[]string{"--closer", "waiting on the build", "--task", "Some Blocked Subject"},
			&stdout, &stderr)
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stdout.String()).To(gomega.Equal("ROUTE\tTopic Manager\tchain\n"))
		gomega.Expect(stderr.String()).To(gomega.BeEmpty())
	})

	ginkgo.It("prints NO-ROUTE for a closer that names an owner", func() {
		closer := "approve: reply `go` — card " + strings.Repeat("7e55adaf", 4)
		var stdout, stderr bytes.Buffer
		exit := blockedrowrouting.RunWithResolver(
			context.Background(), chainResolver(),
			[]string{"--closer", closer, "--task", "Some Blocked Subject"},
			&stdout, &stderr)
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stdout.String()).To(
			gomega.Equal("NO-ROUTE\tthis closer already names an owner\n"))
		gomega.Expect(stderr.String()).To(gomega.BeEmpty())
	})

	ginkgo.It("carries the ⏰ Ends: haystack through --row", func() {
		var stdout, stderr bytes.Buffer
		exit := blockedrowrouting.RunWithResolver(
			context.Background(), chainResolver(),
			[]string{
				"--closer", "blocked on the release",
				"--row", "blocked on the release\n⏰ Ends: v0.295.0 tagged",
				"--task", "Some Blocked Subject",
			},
			&stdout, &stderr)
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("NO-ROUTE"))
	})

	ginkgo.It("exits 2 when the manager cannot be resolved", func() {
		failing := func(
			_ context.Context, _ string,
		) (escalationmanager.Result, error) {
			return escalationmanager.Result{},
				errors.New(context.Background(), "the registry could not be read")
		}
		var stdout, stderr bytes.Buffer
		exit := blockedrowrouting.RunWithResolver(
			context.Background(), failing,
			[]string{"--closer", "waiting on the build", "--task", "X"},
			&stdout, &stderr)
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stdout.String()).To(gomega.BeEmpty())
		gomega.Expect(stderr.String()).To(gomega.Equal(
			"blocked-row-routing: the registry could not be read — routing UNKNOWN, not skipped\n"))
	})

	ginkgo.It("refuses missing required arguments with exit 2", func() {
		var stdout, stderr bytes.Buffer
		exit := blockedrowrouting.RunWithResolver(
			context.Background(), chainResolver(), []string{}, &stdout, &stderr)
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stdout.String()).To(gomega.BeEmpty())
		gomega.Expect(stderr.String()).To(gomega.Equal(
			"usage: blocked-row-routing [-h] --closer CLOSER [--row ROW] --task TASK\n" +
				"blocked-row-routing: error: the following arguments are required: --closer, --task\n"))
	})

	ginkgo.It("refuses unrecognized arguments with exit 2", func() {
		var stdout, stderr bytes.Buffer
		exit := blockedrowrouting.RunWithResolver(
			context.Background(), chainResolver(),
			[]string{"--closer", "x", "--task", "y", "--bogus"}, &stdout, &stderr)
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring(
			"blocked-row-routing: error: unrecognized arguments: --bogus\n"))
	})

	ginkgo.It("accepts unambiguous long-option prefixes and prints help on -h", func() {
		var stdout, stderr bytes.Buffer
		exit := blockedrowrouting.RunWithResolver(
			context.Background(), chainResolver(),
			[]string{"--clo", "waiting on the build", "--t", "Some Blocked Subject"},
			&stdout, &stderr)
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("ROUTE\t"))

		stdout.Reset()
		stderr.Reset()
		exit = blockedrowrouting.RunWithResolver(
			context.Background(), chainResolver(), []string{"-h"}, &stdout, &stderr)
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stdout.String()).To(gomega.HavePrefix(
			"usage: blocked-row-routing [-h] --closer CLOSER [--row ROW] --task TASK\n"))
	})
})
