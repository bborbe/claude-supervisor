// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"os/exec"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// Qualified ginkgo/gomega, not dot-imports: ginkgo exports a `Pending` decorator
// that collides with this package's own `Pending` type (see pkg_suite_test.go).
var _ = ginkgo.Describe("child event retention", func() {

	// The replay buffer is a bounded tail: a subscriber that arrives mid-turn sees
	// the recent events and nothing older. These specs pin that contract, which the
	// in-place compaction must preserve exactly.
	ginkgo.It("retains exactly the most recent maxRetainedEvents events", func() {
		c := &child{}
		const overflow = 10
		for i := 0; i < maxRetainedEvents+overflow; i++ {
			c.publish(i, Event{"seq": float64(i)})
		}

		gomega.Expect(c.events).To(gomega.HaveLen(maxRetainedEvents))
		gomega.Expect(c.events[0].event["seq"]).To(gomega.Equal(float64(overflow)),
			"the oldest retained event must be the one that fell inside the window")
		// firstSeq is the absolute sequence of events[0]; a resume point is checked
		// against it, so a trim that leaves it behind makes a retained event look
		// like a gap and a dropped one look valid.
		gomega.Expect(c.firstSeq).To(gomega.Equal(overflow),
			"trimming must advance firstSeq by the number of events dropped")
		gomega.Expect(c.events[len(c.events)-1].event["seq"]).To(gomega.Equal(float64(maxRetainedEvents+overflow-1)),
			"the newest event must always be retained")
	})

	ginkgo.It("keeps the retained events in the order they were published", func() {
		c := &child{}
		for i := 0; i < maxRetainedEvents+1; i++ {
			c.publish(i, Event{"seq": float64(i)})
		}

		for i := 1; i < len(c.events); i++ {
			gomega.Expect(c.events[i].event["seq"]).To(gomega.BeNumerically(">", c.events[i-1].event["seq"]),
				"event %d is out of order after compaction", i)
		}
	})

	// A count cap is not a memory cap: with --include-partial-messages one turn
	// emits thousands of lines and one line can carry a whole tool result, so 4096
	// events is an unbounded number of bytes. The byte bound is what actually limits
	// the footprint, and this spec is the defect it exists to fix — on v0.422.0 the
	// retained maps measured 94.68 MB of a 122.70 MB in-use heap across 29 children.
	ginkgo.It("retains only the newest events that fit inside the byte budget", func() {
		c := &child{}
		// Literal sizes, not maxRetainedEventBytes/4: a spec that derives its input
		// from the constant it is testing scales with it and passes for any value —
		// it would report green on an unbounded budget, which is the defect.
		// 16 KiB lines are charged at the 4× decoded-memory factor = 64 KiB each, so
		// six of them against the 256 KiB budget must retain the newest four.
		const size = 16 << 10
		for i := 0; i < 6; i++ {
			c.publishSized(i, Event{"seq": float64(i)}, size)
		}

		gomega.Expect(c.eventBytes).To(gomega.BeNumerically("<=", 256<<10))
		gomega.Expect(c.events).To(gomega.HaveLen(4),
			"six 16 KiB lines (charged 64 KiB each) against a 256 KiB budget must retain the newest four")
		gomega.Expect(c.events[0].event["seq"]).To(gomega.Equal(float64(2)),
			"the oldest retained event must be the newest one that still fits")
		gomega.Expect(c.firstSeq).To(gomega.Equal(2),
			"the byte trim must advance firstSeq exactly as the count trim does")
	})

	// The budget bounds the decoded maps, not the wire bytes. Measured 2026-12-14
	// on v0.493.0 (profile 18:17:22, pid 39899): 35 live children retained 28.58
	// MiB of decoded `Event` maps under at most 8.75 MiB of line bytes (~3.3×).
	// Charging only the line length let a 256 KiB budget hold ~0.82 MiB of maps
	// per child, so the same retainer the byte bound exists to cap was back above
	// 10 MiB. A 64 KiB line must therefore consume the whole 256 KiB budget.
	ginkgo.It("charges a line at the decoded-memory factor, not its wire length", func() {
		c := &child{}
		const size = 64 << 10
		for i := 0; i < 6; i++ {
			c.publishSized(i, Event{"seq": float64(i)}, size)
		}

		gomega.Expect(c.eventBytes).To(gomega.BeNumerically("<=", 256<<10))
		gomega.Expect(c.events).To(gomega.HaveLen(1),
			"six 64 KiB lines charged at 4× each must retain only the newest one")
		gomega.Expect(c.events[0].event["seq"]).To(gomega.Equal(float64(5)))
	})

	ginkgo.It("retains the newest event even when it alone exceeds the byte budget", func() {
		c := &child{}
		c.publishSized(7, Event{"seq": float64(7)}, 512<<10)

		gomega.Expect(c.events).To(gomega.HaveLen(1),
			"a single oversized line must not empty the replay buffer")
		gomega.Expect(c.firstSeq).To(gomega.Equal(7))
	})

	// The defect this guards: reallocating the retained window per event made
	// publish the wrapper's dominant allocator once a child passed 4096 events.
	// A cap-sized copy per event is what the assertion below forbids.
	ginkgo.It("reuses the buffer instead of reallocating once at capacity", func() {
		c := &child{}
		for i := 0; i < maxRetainedEvents+1; i++ {
			c.publish(i, Event{"seq": float64(i)})
		}

		event := Event{"seq": float64(0)}
		allocs := testing.AllocsPerRun(100, func() {
			c.publish(maxRetainedEvents+1, event)
		})
		gomega.Expect(allocs).To(gomega.BeNumerically("<=", 1),
			"publish at capacity must not allocate a fresh %d-element slice per event", maxRetainedEvents)
	})

	// Retention, not churn, sets the wrapper's footprint: a dead child keeps up to
	// maxRetainedEvents decoded maps for the rest of the process lifetime because
	// exited records are never removed from s.sessions. The record must survive —
	// only the event history goes.
	ginkgo.It("releases the replay buffer when the child exits", func() {
		cmd := exec.Command("true")
		gomega.Expect(cmd.Start()).To(gomega.Succeed())

		c := &child{cmd: cmd, subscribers: map[int]chan Event{}}
		for i := 0; i < 32; i++ {
			c.publish(i, Event{"seq": float64(i)})
		}
		gomega.Expect(c.events).To(gomega.HaveLen(32))

		c.reap(nil)

		gomega.Expect(c.session.State).To(gomega.Equal(StateExited),
			"the record itself must survive for listing")
		gomega.Expect(c.events).To(gomega.BeEmpty(),
			"an exited child must not keep its decoded event maps for the process lifetime")
	})

	// reap and consume run concurrently; an event read from stdout after reap
	// released the buffer must not rebuild it.
	ginkgo.It("does not re-retain events once the child has exited", func() {
		c := &child{}
		c.session.State = StateExited

		c.publish(0, Event{"seq": float64(0)})

		gomega.Expect(c.events).To(gomega.BeEmpty(),
			"a late event must not rebuild the released buffer")
	})
})

// BenchmarkPublishAtCapacity reports the per-event allocation cost once the
// replay buffer is full — the state a long-running wrapper spends all its time
// in. Run with `go test ./pkg -bench PublishAtCapacity -benchmem -run '^$'`.
func BenchmarkPublishAtCapacity(b *testing.B) {
	c := &child{}
	for i := 0; i < maxRetainedEvents+1; i++ {
		c.publish(i, Event{"seq": i})
	}
	event := Event{"seq": 0}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.publish(maxRetainedEvents+1, event)
	}
}
