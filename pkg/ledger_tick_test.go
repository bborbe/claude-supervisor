// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"net/http"
	"net/http/httptest"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

type tickLedgerReader struct {
	tickCalls int
	rowCalls  int
	rows      []LedgerRow
}

func (f *tickLedgerReader) Rows(context.Context) ([]LedgerRow, error) {
	f.rowCalls++
	return f.rows, nil
}

func (f *tickLedgerReader) TickRows(context.Context) ([]LedgerRow, error) {
	f.tickCalls++
	return f.rows, nil
}

func (f *tickLedgerReader) Post(context.Context, string, LedgerRow) error { return nil }

func (f *tickLedgerReader) Patch(context.Context, string, LedgerPatch) error { return nil }

type plainLedgerReader struct {
	rowCalls int
	rows     []LedgerRow
}

func (f *plainLedgerReader) Rows(context.Context) ([]LedgerRow, error) {
	f.rowCalls++
	return f.rows, nil
}

func (f *plainLedgerReader) Post(context.Context, string, LedgerRow) error { return nil }

func (f *plainLedgerReader) Patch(context.Context, string, LedgerPatch) error { return nil }

var _ = ginkgo.Describe("the narrow tick ledger read", func() {
	ginkgo.It("decodes only the flagged-tick fields and preserves order and duplicates", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gomega.Expect(r.URL.Path).To(gomega.Equal(LedgerPath))
			gomega.Expect(r.URL.Query().Get("fields")).To(
				gomega.Equal("session_id,label,status,spawned_at,ended_at"),
			)
			_, _ = w.Write([]byte(`[
				{"session_id":"s1","label":"A","status":"running","spawned_at":"2026-12-21T10:00:00Z","result":{"big":"payload"},"cwd":"/x"},
				{"session_id":"s1","label":"A","status":"done","spawned_at":"2026-12-21T10:00:00Z","ended_at":"2026-12-21T10:05:00Z","role":"agent"}
			]`))
		}))
		defer server.Close()
		client := NewLedgerClient(server.URL, server.Client(), nil)

		tickReader, ok := client.(LedgerTickReader)
		gomega.Expect(ok).To(gomega.BeTrue())
		rows, err := tickReader.TickRows(context.Background())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(rows).To(gomega.HaveLen(2))
		gomega.Expect(rows[0].SessionID).To(gomega.Equal("s1"))
		gomega.Expect(rows[0].Label).To(gomega.Equal("A"))
		gomega.Expect(rows[0].Status).To(gomega.Equal("running"))
		gomega.Expect(rows[0].SpawnedAt).To(gomega.Equal("2026-12-21T10:00:00Z"))
		gomega.Expect(rows[0].EndedAt).To(gomega.BeNil())
		gomega.Expect(rows[1].Status).To(gomega.Equal("done"))
		gomega.Expect(rows[1].EndedAt).NotTo(gomega.BeNil())
		gomega.Expect(*rows[1].EndedAt).To(gomega.Equal("2026-12-21T10:05:00Z"))
	})

	ginkgo.It("asks for the tick projection and falls back to the whole array when it is refused", func() {
		var queries []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			queries = append(queries, r.URL.RawQuery)
			if r.URL.Query().Get("fields") != "" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"unsupported fields projection"}`))
				return
			}
			_, _ = w.Write([]byte(`[{"session_id":"s1","label":"A","status":"running","spawned_at":"2026-12-21T10:00:00Z","result":{"big":"payload"}}]`))
		}))
		defer server.Close()
		client := NewLedgerClient(server.URL, server.Client(), nil)

		tickReader, ok := client.(LedgerTickReader)
		gomega.Expect(ok).To(gomega.BeTrue())
		rows, err := tickReader.TickRows(context.Background())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].SessionID).To(gomega.Equal("s1"))
		gomega.Expect(queries).To(gomega.Equal([]string{
			"fields=session_id,label,status,spawned_at,ended_at",
			"",
		}))
	})

	ginkgo.It("reports a non-200 or non-array body as an error", func() {
		status := http.StatusOK
		body := `{"not":"an array"}`
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
		defer server.Close()
		client := NewLedgerClient(server.URL, server.Client(), nil)

		tickReader, ok := client.(LedgerTickReader)
		gomega.Expect(ok).To(gomega.BeTrue())
		_, err := tickReader.TickRows(context.Background())
		gomega.Expect(err).To(gomega.HaveOccurred())

		status = http.StatusInternalServerError
		body = `[]`
		_, err = tickReader.TickRows(context.Background())
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("decodes escapes, unicode, nulls and nested unknown values", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`[
				{"session_id":"s1","label":"A \"quoted\" \\ label","status":"done","spawned_at":"2026-12-21T10:00:00Z","ended_at":null,"result":{"nested":{"deep":["x",{"y":"z\"}"}]}},"unknown":[1,2,{"k":true}]},
				{"session_id":"s2","label":"Ünïcödé \u00e9","status":"running","spawned_at":"2026-12-21T10:00:00Z","ended_at":"2026-12-21T10:05:00Z","extra":null},
				null,
				{"session_id":"s1","status":"error","spawned_at":"2026-12-21T10:00:00Z","label":"last-wins"}
			]`))
		}))
		defer server.Close()
		client := NewLedgerClient(server.URL, server.Client(), nil)

		tickReader, ok := client.(LedgerTickReader)
		gomega.Expect(ok).To(gomega.BeTrue())
		rows, err := tickReader.TickRows(context.Background())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(rows).To(gomega.HaveLen(4))
		gomega.Expect(rows[0].Label).To(gomega.Equal(`A "quoted" \ label`))
		gomega.Expect(rows[0].EndedAt).To(gomega.BeNil())
		gomega.Expect(rows[1].Label).To(gomega.Equal("Ünïcödé é"))
		gomega.Expect(rows[1].EndedAt).NotTo(gomega.BeNil())
		gomega.Expect(rows[2]).To(gomega.Equal(LedgerRow{}))
		gomega.Expect(rows[3].SessionID).To(gomega.Equal("s1"))
		gomega.Expect(rows[3].Label).To(gomega.Equal("last-wins"))
		gomega.Expect(rows[3].Status).To(gomega.Equal("error"))
	})

	ginkgo.It("reports a truncated or malformed body as an error", func() {
		bodies := []string{
			`[{"session_id":"s1"}`,
			`[{"session_id":"s1"},`,
			`[{"session_id":1}]`,
			`[{"session_id":"s1" "label":"A"}]`,
			`[{"session_id":"s1","result":{"open":"never closed"}]`,
			`[{"session_id":"s1","result":[1,2}}]`,
			`[1]`,
		}
		for _, body := range bodies {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(body))
			}))
			client := NewLedgerClient(server.URL, server.Client(), nil)
			tickReader, ok := client.(LedgerTickReader)
			gomega.Expect(ok).To(gomega.BeTrue())
			_, err := tickReader.TickRows(context.Background())
			server.Close()
			gomega.Expect(err).To(gomega.HaveOccurred(), "body: %s", body)
		}
	})

	ginkgo.It("uses TickRows when the reader supports it and Rows otherwise", func() {
		fake := &tickLedgerReader{rows: []LedgerRow{{SessionID: "s1"}}}
		tick := &FlaggedTick{Ledger: fake}
		rows := tick.ledgerRows(context.Background())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(fake.tickCalls).To(gomega.Equal(1))
		gomega.Expect(fake.rowCalls).To(gomega.Equal(0))

		plain := &plainLedgerReader{rows: []LedgerRow{{SessionID: "s2"}}}
		tick = &FlaggedTick{Ledger: plain}
		rows = tick.ledgerRows(context.Background())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(plain.rowCalls).To(gomega.Equal(1))
	})
})
