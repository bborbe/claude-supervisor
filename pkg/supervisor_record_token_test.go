// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// fakeRecordStore records the mutations a supervisor makes to a session record.
//
// It embeds the interface rather than reimplementing it: only Update is reached
// from the code under test, and a nil embedded interface panics loudly if that
// ever stops being true.
type fakeRecordStore struct {
	SessionStore
	updated map[string]SessionRecord
}

func (f *fakeRecordStore) Update(
	_ context.Context, id string, mutate func(*SessionRecord),
) error {
	if f.updated == nil {
		f.updated = map[string]SessionRecord{}
	}
	record := f.updated[id]
	mutate(&record)
	f.updated[id] = record
	return nil
}

var _ = ginkgo.Describe("persistRecordToken", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
	})

	// SC6: a child that dies while no daemon runs posts nothing, so a successor
	// needs the token on disk to say the session ended.
	ginkgo.It("writes the token into the session's record", func() {
		store := &fakeRecordStore{}
		s := &supervisor{store: store}

		s.persistRecordToken(ctx, "abc", "tok-1")

		gomega.Expect(store.updated).To(gomega.HaveKey("abc"))
		gomega.Expect(store.updated["abc"].RecordToken).To(gomega.Equal("tok-1"))
	})

	// An empty token means the spawn minted none — no attention URL, or a mint
	// failure. Writing it would store a blank credential.
	ginkgo.It("does nothing when there is no token", func() {
		store := &fakeRecordStore{}
		s := &supervisor{store: store}

		s.persistRecordToken(ctx, "abc", "")

		gomega.Expect(store.updated).NotTo(gomega.HaveKey("abc"))
	})

	ginkgo.It("does nothing when no store is configured", func() {
		s := &supervisor{}

		// No panic: the unchanged path for a supervisor built without a store.
		s.persistRecordToken(ctx, "abc", "tok-1")
	})
})

var _ = ginkgo.Describe("postExitedRecord", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
	})

	// SC6: the successor's job, because a dead child posts nothing. Without this
	// the last record reads whatever the child was doing when it died, so a
	// finished session is indistinguishable from a stuck one.
	ginkgo.It("posts an exited record for a dead child", func() {
		writer := &recordingSessionRecordWriter{}
		s := &supervisor{recordWriter: writer}

		s.postExitedRecord(ctx, SessionRecord{ID: "abc", RecordToken: "tok"})

		gomega.Expect(writer.snapshot()).To(gomega.HaveLen(1))
		gomega.Expect(writer.snapshot()[0].SessionID).To(gomega.Equal("abc"))
		gomega.Expect(writer.snapshot()[0].Activity).To(gomega.Equal(ObservedActivityExited))
		gomega.Expect(writer.snapshot()[0].SessionType).To(gomega.Equal("headless"))
		gomega.Expect(writer.tokens).To(gomega.ConsistOf("tok"))
	})

	ginkgo.It("does nothing when the record carries no token", func() {
		writer := &recordingSessionRecordWriter{}
		s := &supervisor{recordWriter: writer}

		s.postExitedRecord(ctx, SessionRecord{ID: "abc"})

		gomega.Expect(writer.snapshot()).To(gomega.BeEmpty())
	})

	ginkgo.It("does nothing when no writer is configured", func() {
		s := &supervisor{}

		// No panic, no write: the unchanged path for a daemon without the feature.
		s.postExitedRecord(ctx, SessionRecord{ID: "abc", RecordToken: "tok"})
	})
})
