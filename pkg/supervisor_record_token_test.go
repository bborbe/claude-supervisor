// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"log"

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
	// loaded is what Load answers, so postExitedRecord's supersession check can be
	// driven without a real store on disk.
	loaded map[string]SessionRecord
}

// Load answers from loaded, and reports an absent id as no record rather than an
// error — the same shape a store with no file for that id returns.
func (f *fakeRecordStore) Load(_ context.Context, id string) (*SessionRecord, error) {
	record, ok := f.loaded[id]
	if !ok {
		return nil, nil
	}
	return &record, nil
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

	// The exited post is the last record a session writes; it must carry the
	// same role the live posts did, or the comparison counts it as a
	// `ledger.role` disagreement for the freshness window on every daemon
	// restart (one burst per dead session in the store).
	ginkgo.It("carries the role the spawn ran under", func() {
		writer := &recordingSessionRecordWriter{}
		s := &supervisor{recordWriter: writer}

		s.postExitedRecord(ctx, SessionRecord{
			ID: "abc", RecordToken: "tok", Options: SpawnOptions{Role: RoleManager},
		})

		gomega.Expect(writer.snapshot()[0].Role).To(gomega.Equal("manager"))
	})

	ginkgo.It("defaults an omitted role to agent on the exited record", func() {
		writer := &recordingSessionRecordWriter{}
		s := &supervisor{recordWriter: writer}

		s.postExitedRecord(ctx, SessionRecord{ID: "abc", RecordToken: "tok"})

		gomega.Expect(writer.snapshot()[0].Role).To(gomega.Equal("worker"))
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

	// ⚠️ `Register` REPLACES a session's binding, so a resume mints a fresh token
	// and the previous one stops verifying. A writer holding the superseded token
	// must not post at all: the attempt is answered 403, and that refusal is
	// indistinguishable from a broken writer — which is exactly what made this
	// look like a store defect instead of an ownership question.
	ginkgo.It("does not post when a resume has superseded the token", func() {
		writer := &recordingSessionRecordWriter{}
		store := &fakeRecordStore{loaded: map[string]SessionRecord{
			"abc": {ID: "abc", RecordToken: "tok-new"},
		}}
		s := &supervisor{recordWriter: writer, store: store}

		var buf bytes.Buffer
		previous := log.Writer()
		log.SetOutput(&buf)
		defer log.SetOutput(previous)

		s.postExitedRecord(ctx, SessionRecord{ID: "abc", RecordToken: "tok-old"})

		gomega.Expect(writer.snapshot()).To(gomega.BeEmpty())
		gomega.Expect(buf.String()).To(
			gomega.ContainSubstring("exited record superseded: session abc holds a newer token"),
		)
	})

	// The unchanged path: the token the record was listed with is still the one
	// stored, so this daemon is the session's writer and the write belongs to it.
	ginkgo.It("posts when the stored record still holds the same token", func() {
		writer := &recordingSessionRecordWriter{}
		store := &fakeRecordStore{loaded: map[string]SessionRecord{
			"abc": {ID: "abc", RecordToken: "tok"},
		}}
		s := &supervisor{recordWriter: writer, store: store}

		s.postExitedRecord(ctx, SessionRecord{ID: "abc", RecordToken: "tok"})

		gomega.Expect(writer.snapshot()).To(gomega.HaveLen(1))
		gomega.Expect(writer.snapshot()[0].Activity).To(gomega.Equal(ObservedActivityExited))
	})
})
