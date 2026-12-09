// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pendingwakedrain_test

import (
	"bytes"
	"context"
	stderrors "errors"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/pendingwakedrain"
)

type fakeDrainer struct {
	items []pendingwakedrain.Item
	err   error
	got   string
}

func (f *fakeDrainer) Drain(_ context.Context, session string) ([]pendingwakedrain.Item, error) {
	f.got = session
	return f.items, f.err
}

var _ = ginkgo.Describe("pending-wake-drain", func() {
	ginkgo.It("renders an item's line with ask before instruction", func() {
		line := pendingwakedrain.RenderItem(pendingwakedrain.Item{
			ItemID: "i1", ProducerID: "p1", Target: "operator", InterruptClass: "decision", Payload: "approve?",
		})
		gomega.Expect(line).To(gomega.Equal(
			`- i1 from p1 target="operator" class="decision": approve? — RELAY — this card is the operator's; leave it for the operator, do not answer it.`,
		))
	})

	ginkgo.It("defaults a missing target to unknown, never operator", func() {
		line := pendingwakedrain.RenderItem(pendingwakedrain.Item{ItemID: "i", ProducerID: "p"})
		gomega.Expect(line).To(gomega.ContainSubstring(`target="unknown"`))
		gomega.Expect(line).To(gomega.ContainSubstring("handle it now, before the operator answers."))
		gomega.Expect(line).ToNot(gomega.ContainSubstring("RELAY"))
	})

	ginkgo.It("renders the batch with a header naming the count", func() {
		out := pendingwakedrain.Render([]pendingwakedrain.Item{{ItemID: "a"}, {ItemID: "b"}})
		gomega.Expect(strings.Split(out, "\n")[0]).To(gomega.Equal(
			"wake: 2 gate(s) were queued while this session's composer was busy:",
		))
	})

	ginkgo.It("drains and returns 2, or fails open on every other path", func() {
		run := func(stdin string, d pendingwakedrain.Drainer) (int, string) {
			var errOut bytes.Buffer
			code := pendingwakedrain.Run(context.Background(), strings.NewReader(stdin), d, &errOut)
			return code, errOut.String()
		}

		// stop_hook_active → 0, no drain
		code, out := run(`{"stop_hook_active": true, "session_id": "s"}`, &fakeDrainer{})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(out).To(gomega.BeEmpty())

		// no session → 0
		code, _ = run(`{"session_id": "  "}`, &fakeDrainer{})
		gomega.Expect(code).To(gomega.Equal(0))

		// non-JSON stdin → 0
		code, _ = run(`not json`, &fakeDrainer{})
		gomega.Expect(code).To(gomega.Equal(0))

		// drain error → 0 (fail open)
		code, _ = run(`{"session_id": "s"}`, &fakeDrainer{err: stderrors.New("down")})
		gomega.Expect(code).To(gomega.Equal(0))

		// no items → 0
		code, _ = run(`{"session_id": "s"}`, &fakeDrainer{})
		gomega.Expect(code).To(gomega.Equal(0))

		// items → 2 + stderr delivery
		d := &fakeDrainer{items: []pendingwakedrain.Item{{ItemID: "x", Target: "operator"}}}
		code, out = run(`{"session_id": "sess-1"}`, d)
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(d.got).To(gomega.Equal("sess-1"))
		gomega.Expect(out).To(gomega.ContainSubstring("wake: 1 gate(s)"))
	})
})
