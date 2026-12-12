// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("applyStreamEvent", func() {
	// streamEvent builds the envelope the child's stdout carries: the SDK wraps
	// each stream event in an outer `stream_event` whose `event` field holds the
	// inner Anthropic event.
	streamEvent := func(innerType string) map[string]any {
		return map[string]any{
			"type":  "stream_event",
			"event": map[string]any{"type": innerType},
		}
	}

	ginkgo.It("moves an idle session to generating at message_start", func() {
		c := &child{session: Session{State: StateIdle}}

		c.applyStreamEvent(streamEvent("message_start"))

		gomega.Expect(c.session.State).To(gomega.Equal(StateGenerating))
	})

	// The defect this spec exists to catch. A turn that emits two assistant
	// messages carries a message_stop in the MIDDLE of it, so reading that event
	// as the turn end writes idle inside a live turn. The turn ends at `result`.
	// Control: on the pre-fix revision this sample reads idle.
	ginkgo.It("leaves the session generating at message_stop inside a turn", func() {
		c := &child{session: Session{State: StateGenerating}}

		c.applyStreamEvent(streamEvent("message_stop"))

		gomega.Expect(c.session.State).To(gomega.Equal(StateGenerating))
	})

	ginkgo.It("leaves a starting session starting at message_stop", func() {
		c := &child{session: Session{State: StateStarting}}

		c.applyStreamEvent(streamEvent("message_stop"))

		gomega.Expect(c.session.State).To(gomega.Equal(StateStarting))
	})

	ginkgo.It("ignores a stream event with no inner event object", func() {
		c := &child{session: Session{State: StateIdle}}

		c.applyStreamEvent(map[string]any{"type": "stream_event"})

		gomega.Expect(c.session.State).To(gomega.Equal(StateIdle))
	})

	ginkgo.It("ignores an inner event type it does not fold", func() {
		c := &child{session: Session{State: StateGenerating}}

		c.applyStreamEvent(streamEvent("content_block_delta"))

		gomega.Expect(c.session.State).To(gomega.Equal(StateGenerating))
	})
})
