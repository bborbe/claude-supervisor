// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"

	"github.com/bborbe/errors"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("NewKeepaliveClaim", func() {
	ctx := context.Background()

	runner := func(output string, code int, err error) KeepaliveScriptRunner {
		return func(context.Context, ...string) (string, int, error) { return output, code, err }
	}

	// ⚠️ THE REGRESSION THIS FILE EXISTS FOR. `topic-keepalive.py` declares
	// `--vault` and `--subject` as required, so a call carrying only
	// `--claim-resume` exits 2 and no claim is ever taken. Measured 2026-12-05:
	// every `action=dead-worker` tick logged `printed no verdict (exit 2)`.
	ginkgo.It("passes the vault, the subject and the branch, not only the session id", func() {
		var got []string
		claim := NewKeepaliveClaim(func(_ context.Context, args ...string) (string, int, error) {
			got = args
			return "claim-taken\n", 0, nil
		})

		granted, err := claim(ctx, "/vaults/private-personal", "Some Task", "topic", "s1")

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(granted).To(gomega.BeTrue())
		gomega.Expect(got).To(gomega.Equal([]string{
			"--vault", "/vaults/private-personal",
			"--subject", "Some Task",
			"--branch", "topic",
			"--claim-resume", "s1",
		}))
	})

	// The two words are opposite-handed, and getting them backwards makes the
	// double-writer guard resume when it should skip.
	ginkgo.It("grants the claim on claim-taken", func() {
		claim := NewKeepaliveClaim(runner("claim-taken\n", 0, nil))

		granted, err := claim(ctx, "/v", "subject", "topic", "s1")

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(granted).To(gomega.BeTrue())
	})

	ginkgo.It("refuses the claim on claimed", func() {
		claim := NewKeepaliveClaim(runner("claimed\n", 0, nil))

		granted, err := claim(ctx, "/v", "subject", "topic", "s1")

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(granted).To(gomega.BeFalse())
	})

	// A verdict the claim path never emits is a script/handler drift, not a grant.
	ginkgo.It("refuses an unexpected verdict rather than granting it", func() {
		claim := NewKeepaliveClaim(runner("resume\n", 0, nil))

		_, err := claim(ctx, "/v", "subject", "topic", "s1")

		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("surfaces a runner failure rather than granting the claim", func() {
		claim := NewKeepaliveClaim(runner("", -1, errors.New(ctx, "script missing")))

		_, err := claim(ctx, "/v", "subject", "topic", "s1")

		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("refuses an empty session id without running the script", func() {
		called := false
		claim := NewKeepaliveClaim(func(context.Context, ...string) (string, int, error) {
			called = true
			return "claim-taken\n", 0, nil
		})

		_, err := claim(ctx, "/v", "subject", "topic", "")

		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(called).To(gomega.BeFalse())
	})

	// An empty vault path or subject would reach argparse as a missing value and
	// exit 2 — the same silent failure the argument fix removes.
	ginkgo.It("refuses an empty vault path without running the script", func() {
		called := false
		claim := NewKeepaliveClaim(func(context.Context, ...string) (string, int, error) {
			called = true
			return "claim-taken\n", 0, nil
		})

		_, err := claim(ctx, "", "subject", "topic", "s1")

		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(called).To(gomega.BeFalse())
	})

	ginkgo.It("refuses an empty subject without running the script", func() {
		called := false
		claim := NewKeepaliveClaim(func(context.Context, ...string) (string, int, error) {
			called = true
			return "claim-taken\n", 0, nil
		})

		_, err := claim(ctx, "/v", "", "topic", "s1")

		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(called).To(gomega.BeFalse())
	})

	ginkgo.It("refuses an adapter wired without a runner", func() {
		claim := NewKeepaliveClaim(nil)

		_, err := claim(ctx, "/v", "subject", "topic", "s1")

		gomega.Expect(err).To(gomega.HaveOccurred())
	})
})
