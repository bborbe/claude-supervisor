// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"os"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/sessionholds"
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

	ginkgo.It("auto-releases and logs one line per released session", func() {
		lines := []string{}
		procedure := &SessionHoldsProcedure{
			Probe: func(context.Context) error { return nil },
			AutoRelease: func(context.Context) ([]sessionholds.Released, error) {
				return []sessionholds.Released{
					{SessionID: "aaa", Reason: "auto-release: task completed"},
					{SessionID: "bbb", Reason: "auto-release: session gone from registry"},
				}, nil
			},
			Logf: func(format string, args ...any) {
				lines = append(lines, fmt.Sprintf(format, args...))
			},
		}
		effect, err := procedure.Run(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(effect).To(gomega.Equal(KeepaliveEffect{
			Result:    KeepaliveResultReleased,
			SessionID: "aaa",
			Reason:    "auto-release: task completed",
			Count:     2,
		}))
		gomega.Expect(lines).To(gomega.Equal([]string{
			"session-holds: auto-released id=aaa reason=auto-release: task completed",
			"session-holds: auto-released id=bbb reason=auto-release: session gone from registry",
		}))
	})

	ginkgo.It("reports none when the sweep releases nothing", func() {
		lines := []string{}
		procedure := &SessionHoldsProcedure{
			Probe: func(context.Context) error { return nil },
			AutoRelease: func(context.Context) ([]sessionholds.Released, error) {
				return nil, nil
			},
			Logf: func(format string, args ...any) {
				lines = append(lines, fmt.Sprintf(format, args...))
			},
		}
		effect, err := procedure.Run(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(effect.Result).To(gomega.Equal(KeepaliveResultNone))
		gomega.Expect(lines).To(gomega.BeEmpty())
	})

	ginkgo.It("reports an auto-release failure as an error", func() {
		procedure := &SessionHoldsProcedure{
			Probe: func(context.Context) error { return nil },
			AutoRelease: func(context.Context) ([]sessionholds.Released, error) {
				return nil, os.ErrPermission
			},
		}
		_, err := procedure.Run(ctx)
		gomega.Expect(err).To(gomega.HaveOccurred())
	})
})
