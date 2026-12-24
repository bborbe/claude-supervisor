// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// adoptBodyTransport serves one fixed body on every request and records the
// status the response carries.
type adoptBodyTransport struct {
	body   []byte
	status int
}

func (t *adoptBodyTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	status := t.status
	if status == 0 {
		status = http.StatusOK
	}
	return &http.Response{
		StatusCode: status,
		Body:       io.NopCloser(bytes.NewReader(t.body)),
		Header:     make(http.Header),
		Request:    request,
	}, nil
}

// countingAdoptLedger serves the narrow adopt rows and records which read path
// was taken, so a test can prove the narrow decode is preferred.
type countingAdoptLedger struct {
	adoptRows []LedgerAdoptRow
	fullRows  []LedgerRow
	adopt     int
	full      int
}

func (l *countingAdoptLedger) AdoptRows(context.Context) ([]LedgerAdoptRow, error) {
	l.adopt++
	return l.adoptRows, nil
}

func (l *countingAdoptLedger) Rows(context.Context) ([]LedgerRow, error) {
	l.full++
	return l.fullRows, nil
}

func (l *countingAdoptLedger) Post(context.Context, string, LedgerRow) error { return nil }

func (l *countingAdoptLedger) Patch(context.Context, string, LedgerPatch) error { return nil }

var _ = ginkgo.Describe("the streaming adopt decode", func() {
	decodeAdopt := func(body []byte) ([]LedgerAdoptRow, error) {
		return readLedgerAdoptRows(
			context.Background(),
			&http.Client{Transport: &adoptBodyTransport{body: body}},
			"http://127.0.0.1:18080",
			LedgerPath,
		)
	}

	ginkgo.It("decodes the adopt, status and mode fields and ignores the rest of the row", func() {
		// A body shaped like the live ledger: the fields the adopt decision and the
		// heartbeat round need beside the large `result` payload neither reads.
		body := []byte(`[
			{"session_id":"m1","role":"manager","spawner_session_id":"","result":{"big":"payload"},"label":"manager"},
			{"session_id":"w1","role":"agent","spawner_session_id":"m1","result":"a very long terminal result","mode":"headless","status":"done","agent_id":"a1","label":"worker","cwd":"/work","spawned_at":"2026-12-24T00:00:00Z"},
			{"session_id":"w2","role":"human","spawner_session_id":"m1"}
		]`)

		rows, err := decodeAdopt(body)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(rows).To(gomega.Equal([]LedgerAdoptRow{
			{SessionID: "m1", Role: "manager", Label: "manager"},
			{SessionID: "w1", AgentID: "a1", Label: "worker", Cwd: "/work", SpawnedAt: "2026-12-24T00:00:00Z", Role: "agent", SpawnerSessionID: "m1", Mode: "headless", Status: "done"},
			{SessionID: "w2", Role: "human", SpawnerSessionID: "m1"},
		}))
	})

	ginkgo.It("skips nested and escaped payloads and reads null fields as empty", func() {
		body := []byte(`[
			{"session_id":"w1","result":{"nested":["x",{"b":"y"}]},"parent_session":"m1","status":null,"mode":"headless","label":"a \"quoted\" label"}
		]`)

		rows, err := decodeAdopt(body)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(rows).To(gomega.Equal([]LedgerAdoptRow{
			{SessionID: "w1", ParentSessionID: "m1", Mode: "headless", Label: `a "quoted" label`},
		}))
	})

	ginkgo.It("serves the same row order and duplicates the full decode serves", func() {
		// The adopt decision walks the raw row list; a reader that collapsed
		// duplicates would decide a different fleet than Rows did.
		body := []byte(`[
			{"session_id":"dup","role":"manager"},
			{"session_id":"w1","role":"agent","spawner_session_id":"dup"},
			{"session_id":"dup","role":"agent"}
		]`)
		var legacy []LedgerRow
		gomega.Expect(json.Unmarshal(body, &legacy)).To(gomega.Succeed())

		rows, err := decodeAdopt(body)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(rows).To(gomega.HaveLen(len(legacy)))
		for index := range legacy {
			gomega.Expect(rows[index].SessionID).To(gomega.Equal(legacy[index].SessionID))
			gomega.Expect(rows[index].Role).To(gomega.Equal(legacy[index].Role))
			gomega.Expect(rows[index].SpawnerSessionID).To(
				gomega.Equal(legacy[index].SpawnerSessionID),
			)
		}
	})

	ginkgo.It("rejects a body that is not an array rather than reporting an empty fleet", func() {
		_, err := decodeAdopt([]byte(`{"rows":[]}`))
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("rejects a truncated body rather than returning a short list", func() {
		_, err := decodeAdopt([]byte(`[{"session_id":"m1","role":"manager"}`))
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("refuses a non-200 answer", func() {
		_, err := readLedgerAdoptRows(
			context.Background(),
			&http.Client{Transport: &adoptBodyTransport{body: []byte(`[]`), status: http.StatusBadGateway}},
			"http://127.0.0.1:18080",
			LedgerPath,
		)
		gomega.Expect(err).To(gomega.HaveOccurred())
	})
})

var _ = ginkgo.Describe("the adopt tick's ledger read", func() {
	ctx := context.Background()
	rows := []LedgerAdoptRow{
		{SessionID: "m1", Role: "manager"},
		{SessionID: "w1", Role: "agent", SpawnerSessionID: "m1"},
	}

	ginkgo.It("prefers the narrow read when the ledger serves it", func() {
		ledger := &countingAdoptLedger{adoptRows: rows}
		tick := &AdoptTick{
			Ledger:   ledger,
			Registry: &fakeFleetRegistry{entries: []RegistryEntry{{SessionID: "w1"}}},
			Claims:   &fakeClaims{holder: map[string]string{}},
			Subjects: &fakeSubjects{},
			Self:     "self",
		}

		result, err := tick.Run(ctx)

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(ledger.adopt).To(gomega.Equal(1))
		gomega.Expect(ledger.full).To(gomega.Equal(0), "the full decode must not be paid")
		gomega.Expect(result.Adopted).To(gomega.Equal([]string{"w1"}))
	})

	ginkgo.It("falls back to the full rows for a reader without the narrow shape", func() {
		ledger := fakeLedgerRows{rows: []LedgerRow{
			{SessionID: "m1", Role: "manager"},
			{SessionID: "w1", Role: "agent", SpawnerSessionID: "m1"},
		}}
		tick := &AdoptTick{
			Ledger:   ledger,
			Registry: &fakeFleetRegistry{entries: []RegistryEntry{{SessionID: "w1"}}},
			Claims:   &fakeClaims{holder: map[string]string{}},
			Subjects: &fakeSubjects{},
			Self:     "self",
		}

		result, err := tick.Run(ctx)

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(result.Adopted).To(gomega.Equal([]string{"w1"}))
	})
})

var _ = ginkgo.Describe("the snapshot's adopt read", func() {
	ginkgo.It("takes the narrow read on a stale snapshot without decoding the full rows", func() {
		ctx := context.Background()
		clock := libtime.NewCurrentDateTime()
		clock.SetNow(libtime.DateTime(time.Date(2026, 12, 19, 3, 0, 0, 0, time.UTC)))
		inner := &countingAdoptLedger{adoptRows: []LedgerAdoptRow{
			{SessionID: "m1", Role: "manager"},
			{SessionID: "w1", Role: "agent", SpawnerSessionID: "m1"},
		}}
		snapshot := NewLedgerSnapshot(inner, DefaultLedgerSnapshotTTL, clock)

		rows, err := snapshot.(LedgerAdoptReader).AdoptRows(ctx)

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(2))
		gomega.Expect(inner.adopt).To(gomega.Equal(1))
		gomega.Expect(inner.full).To(gomega.Equal(0), "the full decode must not be paid")
	})

	ginkgo.It("serves a fresh snapshot's cached rows without another read", func() {
		ctx := context.Background()
		clock := libtime.NewCurrentDateTime()
		clock.SetNow(libtime.DateTime(time.Date(2026, 12, 19, 3, 0, 0, 0, time.UTC)))
		inner := &countingAdoptLedger{
			adoptRows: []LedgerAdoptRow{{SessionID: "from-adopt"}},
			fullRows:  []LedgerRow{{SessionID: "from-full", Role: "manager"}},
		}
		snapshot := NewLedgerSnapshot(inner, DefaultLedgerSnapshotTTL, clock)
		_, err := snapshot.Rows(ctx)
		gomega.Expect(err).To(gomega.Succeed())
		gomega.Expect(inner.full).To(gomega.Equal(1))

		rows, err := snapshot.(LedgerAdoptReader).AdoptRows(ctx)

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.Equal([]LedgerAdoptRow{{SessionID: "from-full", Role: "manager"}}))
		gomega.Expect(inner.adopt).To(gomega.Equal(0))
		gomega.Expect(inner.full).To(gomega.Equal(1), "a fresh snapshot must not re-read")
	})

	ginkgo.It("falls back to the full refresh for a reader without the narrow shape", func() {
		ctx := context.Background()
		clock := libtime.NewCurrentDateTime()
		clock.SetNow(libtime.DateTime(time.Date(2026, 12, 19, 3, 0, 0, 0, time.UTC)))
		inner := &countingLedger{rows: []LedgerRow{{SessionID: "full", Role: "manager"}}}
		snapshot := NewLedgerSnapshot(inner, DefaultLedgerSnapshotTTL, clock)

		rows, err := snapshot.(LedgerAdoptReader).AdoptRows(ctx)

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.Equal([]LedgerAdoptRow{{SessionID: "full", Role: "manager"}}))
		gomega.Expect(inner.reads).To(gomega.Equal(1))
	})
})

// adoptPostTransport records the body of the one POST it answers.
type adoptPostTransport struct {
	body []byte
}

func (t *adoptPostTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	t.body, _ = io.ReadAll(request.Body)
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(bytes.NewReader(nil)),
		Header:     make(http.Header),
		Request:    request,
	}, nil
}

var _ = ginkgo.Describe("the legacy parent_session key", func() {
	ginkgo.It("is decoded from the narrow read", func() {
		rows, err := readLedgerAdoptRows(
			context.Background(),
			&http.Client{Transport: &adoptBodyTransport{body: []byte(
				`[{"session_id":"w1","role":"agent","parent_session":"m1"}]`,
			)}},
			"http://127.0.0.1:18080",
			LedgerPath,
		)

		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(rows).To(gomega.Equal([]LedgerAdoptRow{
			{SessionID: "w1", Role: "agent", ParentSessionID: "m1"},
		}))
	})

	ginkgo.It("is propagated through the full-row narrowing", func() {
		rows := adoptRowsFromLedgerRows([]LedgerRow{
			{SessionID: "w1", Role: "agent", ParentSessionID: "m1"},
		})

		gomega.Expect(rows).To(gomega.Equal([]LedgerAdoptRow{
			{SessionID: "w1", Role: "agent", ParentSessionID: "m1"},
		}))
	})

	ginkgo.It("is not marshaled onto the POST wire when empty", func() {
		transport := &adoptPostTransport{}
		client := NewLedgerClient(
			"http://127.0.0.1:18080",
			&http.Client{Transport: transport},
			libtime.NewCurrentDateTime(),
		)

		err := client.Post(context.Background(), "m1", LedgerRow{SessionID: "w1", Role: "agent"})

		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(string(transport.body)).NotTo(gomega.ContainSubstring("parent_session"))
		gomega.Expect(string(transport.body)).To(gomega.ContainSubstring(`"spawner_session_id":"m1"`))
	})
})
