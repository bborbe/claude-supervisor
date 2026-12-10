// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The row's verification reads the tick's own line, so the line shape and its
// FLIP are asserted here: a healthy probe writes `result=none`, a broken one
// writes `result=error`. A criterion that cannot fail is not a criterion.
var _ = ginkgo.Describe("SessionHoldsProcedure", func() {
	ctx := context.Background()

	tickLine := func(probe func(context.Context) error) string {
		lines := []string{}
		job := &KeepaliveJob{
			Procedures: []KeepaliveProcedure{&SessionHoldsProcedure{Probe: probe}},
			Logf:       func(line string) { lines = append(lines, line) },
		}
		job.TickAndLog(ctx)
		gomega.Expect(lines).To(gomega.HaveLen(1))
		return lines[0]
	}

	ginkgo.It("writes result=none when the store reads", func() {
		line := tickLine(func(context.Context) error { return nil })
		gomega.Expect(line).To(gomega.Equal("job=keepalive action=session-holds result=none"))
	})

	ginkgo.It("flips to result=error when the predicate is broken", func() {
		line := tickLine(func(context.Context) error { return os.ErrInvalid })
		gomega.Expect(line).To(gomega.HavePrefix("job=keepalive action=session-holds result=error"))
		gomega.Expect(line).NotTo(gomega.ContainSubstring("result=none"))
	})

	ginkgo.It("refuses a procedure wired without a probe", func() {
		lines := []string{}
		job := &KeepaliveJob{
			Procedures: []KeepaliveProcedure{&SessionHoldsProcedure{}},
			Logf:       func(line string) { lines = append(lines, line) },
		}
		job.TickAndLog(ctx)
		gomega.Expect(lines[0]).To(gomega.HavePrefix("job=keepalive action=session-holds result=error"))
	})
})
