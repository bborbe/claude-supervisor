// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet_test

import (
	stderrors "errors"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

const testCardID = "0123456789abcdef0123456789abcdef"

// fakeStore answers attention-store paths from a map. A value that is an error
// makes the read fail, so the fail-closed branches are testable.
type fakeStore map[string]any

func (f fakeStore) get(path string) (any, error) {
	value, ok := f[path]
	if !ok {
		return nil, nil
	}
	if err, isErr := value.(error); isErr {
		return nil, err
	}
	return value, nil
}

var _ = ginkgo.Describe("whether a gate is answerable", func() {
	listingPath := "/api/1.0/attention?limit=1000"
	itemPath := "/api/1.0/attention/" + testCardID
	attemptPath := itemPath + "/attempt"

	// A session with a pane is always answerable — the operator can type into it.
	ginkgo.It("is answerable for a pane-backed entrypoint", func() {
		gomega.Expect(managerfleet.GateIsAnswerable("cli", "sid", "", fakeStore{}.get)).To(gomega.BeTrue())
	})

	ginkgo.It("is not answerable for a headless session with no card at all", func() {
		store := fakeStore{listingPath: []any{}}
		gomega.Expect(managerfleet.GateIsAnswerable("sdk-cli", "sid", "👤 You: pick", store.get)).To(gomega.BeFalse())
	})

	// `has_open_own_card` does NOT check the answer mechanism — only
	// `card_is_live_channel` does. So an open card of the session's own counts as a
	// channel even when it is a `message` card. This matches the Python, and it is
	// the conservative direction: it keeps the gate held.
	ginkgo.It("is answerable through an open message card of its own", func() {
		store := fakeStore{listingPath: []any{
			map[string]any{"producer_id": "sid", "state": "open", "answer_mechanism": "message"},
		}}
		gomega.Expect(managerfleet.GateIsAnswerable("sdk-cli", "sid", "👤 You: pick", store.get)).To(gomega.BeTrue())
	})

	ginkgo.It("is answerable through an open card of its own with another mechanism", func() {
		store := fakeStore{listingPath: []any{
			map[string]any{"producer_id": "sid", "state": "open", "answer_mechanism": "timer"},
		}}
		gomega.Expect(managerfleet.GateIsAnswerable("sdk-cli", "sid", "👤 You: pick", store.get)).To(gomega.BeTrue())
	})

	ginkgo.It("is answerable through an open card the closer names", func() {
		store := fakeStore{
			listingPath: []any{},
			itemPath:    map[string]any{"state": "open", "answer_mechanism": "timer"},
		}
		closer := "👤 You: answer on card " + testCardID
		gomega.Expect(managerfleet.GateIsAnswerable("sdk-cli", "sid", closer, store.get)).To(gomega.BeTrue())
	})

	ginkgo.It("is answerable through an answered card whose delivery is recorded", func() {
		store := fakeStore{
			listingPath: []any{},
			itemPath:    map[string]any{"state": "answered", "answered_at": "2026-12-11T09:00:00Z"},
			attemptPath: map[string]any{"status": "delivered"},
		}
		closer := "👤 You: answer on card " + testCardID
		gomega.Expect(managerfleet.GateIsAnswerable("sdk-cli", "sid", closer, store.get)).To(gomega.BeTrue())
	})

	// An answered record with no observed delivery is the trap: the store reads
	// answered and the worker never hears it.
	ginkgo.It("is not answerable through an answered card whose delivery failed", func() {
		store := fakeStore{
			listingPath: []any{},
			itemPath:    map[string]any{"state": "answered", "answered_at": "2026-12-11T09:00:00Z"},
			attemptPath: map[string]any{"status": "failed"},
		}
		closer := "👤 You: answer on card " + testCardID
		gomega.Expect(managerfleet.GateIsAnswerable("sdk-cli", "sid", closer, store.get)).To(gomega.BeFalse())
	})

	// Fail closed: an unreadable store must keep the gate held, never release it.
	ginkgo.It("is answerable when the store is unreadable", func() {
		store := fakeStore{listingPath: stderrors.New("connection refused")}
		gomega.Expect(managerfleet.GateIsAnswerable("sdk-cli", "sid", "👤 You: pick", store.get)).To(gomega.BeTrue())
	})

	// A malformed delivery report must not read as "never delivered".
	ginkgo.It("is answerable when the delivery report is unreadable", func() {
		store := fakeStore{
			itemPath: map[string]any{"state": "answered", "answered_at": "2026-12-11T09:00:00Z"},
		}
		closer := "👤 You: answer on card " + testCardID
		gomega.Expect(managerfleet.GateIsAnswerable("sdk-cli", "sid", closer, store.get)).To(gomega.BeTrue())
	})
})

var _ = ginkgo.Describe("finding card ids in a closer", func() {
	// A 40-char sha contains a 32-char hex run that is not a card id; looking it
	// up would report a live channel that does not exist.
	ginkgo.It("ignores a 32-hex run inside a longer hex string", func() {
		gomega.Expect(managerfleet.StoreIDs("commit 0123456789abcdef0123456789abcdef01234567")).To(gomega.BeEmpty())
	})

	ginkgo.It("finds a bare id and lowercases it", func() {
		gomega.Expect(managerfleet.StoreIDs("card 0123456789ABCDEF0123456789ABCDEF here")).
			To(gomega.Equal([]string{testCardID}))
	})

	ginkgo.It("finds several ids", func() {
		closer := "a 0123456789abcdef0123456789abcdef b fedcba9876543210fedcba9876543210"
		gomega.Expect(managerfleet.StoreIDs(closer)).To(gomega.HaveLen(2))
	})
})
