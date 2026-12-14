// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

// Event is one JSONL line the child wrote to stdout, kept verbatim.
//
// It is deliberately untyped. The wrapper folds events into Session state and
// models no SDK envelope, so a consumer that needs the envelope is given
// exactly what the child emitted rather than a lossy re-encoding of it.
type Event map[string]any

// maxRetainedEvents bounds the replay buffer.
//
// This stream is a supervision channel, not a transcript: a consumer that needs
// the whole conversation reads the child's own transcript. 4096 lines covers a
// long turn comfortably while keeping a child that never stops talking from
// growing this process without limit.
const maxRetainedEvents = 4096

// maxRetainedEventBytes bounds the replay buffer by the decoded memory its
// retained events hold, not only by how many there are. The budget is charged
// from each line's length at retainedEventMemoryFactor (see below).
//
// A count cap is not a memory cap. With --include-partial-messages a single turn
// emits thousands of stream_event lines, and one line can carry a whole tool
// result, so 4096 events is an unbounded number of bytes in practice. Measured
// 2026-12-09 on v0.422.0 with 29 live children: the decoded maps retained here
// were 94.68 MB of a 122.70 MB in-use heap (pprof inuse_space, 77 %), and the
// process held 496-623 MB against a 150 MB bar. The count cap was never the
// binding one.
//
// 256 KiB is a resume window, not a transcript. A subscriber that falls further
// behind than this is told ErrStreamGap and reloads — the same contract the count
// cap already implied, now stated in the unit that actually costs memory.
const maxRetainedEventBytes = 256 << 10

// retainedEventMemoryFactor converts a retained event's line length into the
// decoded-memory budget it is charged against.
//
// maxRetainedEventBytes caps the decoded `Event` maps a child keeps for replay,
// but the budget is enforced from the line length carried in publishSized rather
// than by walking each decoded map (which would cost more than the retention it
// bounds). The wire length is not the memory cost: a JSON object's decoded map,
// string copies and slice headers retain about 3.3× the line bytes. Measured
// 2026-12-14 on v0.493.0 (profile 18:17:22, pid 39899): 35 live children held
// 28.58 MiB of decoded maps under at most 8.75 MiB of line bytes. Charging 4×
// keeps each child's retained maps inside the 256 KiB budget instead of ~3.3×
// over it.
const retainedEventMemoryFactor = 4

// retainedEvent is one event kept for replay, with the size of the line it was
// decoded from.
//
// The size is carried rather than recomputed: the byte budget is enforced on
// every publish, and walking a decoded map to measure it would cost more than the
// retention it bounds. The line length is exact for the wire form the child wrote,
// and eventBytes charges it at retainedEventMemoryFactor so the budget bounds the
// decoded maps rather than the wire bytes.
type retainedEvent struct {
	event Event
	size  int
}

// subscriberBuffer is how far a subscriber may fall behind before its stream is
// ended rather than silently gapped.
//
// A supervision stream with an invisible hole in it is worse than one that
// ends and says so, so publish closes a subscriber that overflows instead of
// dropping the event.
const subscriberBuffer = 512
