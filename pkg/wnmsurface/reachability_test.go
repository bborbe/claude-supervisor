// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package wnmsurface_test

import (
	"context"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/wnmsurface"
)

// The nine symbols the fleet-board row must call once it builds its board. Each is
// bound to a typed variable, so this file stops compiling if a symbol is unexported,
// renamed, or its signature stops accepting the shape a consumer passes — which is
// exactly the break SC2 describes.
var (
	_ func(wnmsurface.Record, map[string]wnmsurface.Pane, map[string]struct{}) bool                                                                                                    = wnmsurface.IsLive
	_ func(context.Context) (map[string]wnmsurface.Pane, error)                                                                                                                        = wnmsurface.WeztermPanes
	_ func(context.Context, wnmsurface.Config, string) (string, error)                                                                                                                 = wnmsurface.CloserFromTranscript
	_ func(context.Context, wnmsurface.Config, wnmsurface.Record, map[string]struct{}, func(wnmsurface.Record) string, bool) bool                                                      = wnmsurface.IsOpenGate
	_ func(context.Context, wnmsurface.Config, []wnmsurface.Record, map[string]struct{}, func(wnmsurface.Record) string, map[string]struct{}, map[string]struct{}) []wnmsurface.Record = wnmsurface.RenderedPanels
	_ func(context.Context, wnmsurface.Config, wnmsurface.Record, string) wnmsurface.Record                                                                                            = wnmsurface.ReclassifyIdle
	_ func([]wnmsurface.Record, map[string]struct{}, func(string) time.Duration, time.Duration) map[string]struct{}                                                                    = wnmsurface.QuietSessionIDs
	_ func(context.Context, wnmsurface.Config, wnmsurface.Record) (string, bool, error)                                                                                                = wnmsurface.TaskStatusFromCloser
	_ func(context.Context, string, string, []wnmsurface.Record, string) ([]wnmsurface.Record, error)                                                                                  = wnmsurface.Load
)

var _ = ginkgo.Describe("surface reachability", func() {
	ginkgo.It("is callable from outside the package with the consumer's shape", func() {
		ctx := context.Background()
		rec := wnmsurface.Record{SessionID: "none", Kind: "question"}

		// Fixture roots, so nothing here reads this host's transcripts or vaults.
		cfg := wnmsurface.Config{
			ProjectsDir:  ginkgo.GinkgoT().TempDir(),
			ObsidianRoot: ginkgo.GinkgoT().TempDir(),
		}

		gomega.Expect(wnmsurface.IsLive(rec, nil, nil)).To(gomega.BeTrue())
		gomega.Expect(wnmsurface.IsOpenGate(ctx, cfg, rec, nil, nil, false)).To(gomega.BeTrue())
		gomega.Expect(wnmsurface.RenderedPanels(ctx, cfg, nil, nil, nil, nil, nil)).To(gomega.BeEmpty())
		gomega.Expect(wnmsurface.ReclassifyIdle(ctx, cfg, rec, "")).To(gomega.Equal(rec))
		gomega.Expect(wnmsurface.QuietSessionIDs(nil, nil, func(string) time.Duration { return 0 }, time.Minute)).
			To(gomega.BeEmpty())

		// No transcript resolves for a synthetic id, so these answer "nothing found".
		closer, err := wnmsurface.CloserFromTranscript(ctx, cfg, "none")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(closer).To(gomega.BeEmpty())

		status, found, err := wnmsurface.TaskStatusFromCloser(ctx, cfg, rec)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeFalse())
		gomega.Expect(status).To(gomega.BeEmpty())

		loaded, err := wnmsurface.Load(ctx, "tool", "", nil, cfg.ObsidianRoot)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(loaded).To(gomega.BeEmpty())
	})
})
