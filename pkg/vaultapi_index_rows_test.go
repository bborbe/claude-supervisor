// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("compact index rows", func() {
	ginkgo.It("projects full rows onto the compact index shape", func() {
		full := []VaultAPIRow{{
			ID: "t1", Title: "Task One", Status: "in_progress", Vault: "private-personal",
			SessionID: "sess-1", Goals: []string{"[[Goal]]"}, DeferDate: "2026-12-26",
			Flag: true, FlagSetBy: "operator", Role: "agent", Mode: "headless",
			Running: true, RunningSet: true, Path: "25 Tasks/Task One.md",
		}}
		got := IndexRowsFromVaultRows(full)
		gomega.Expect(got).To(gomega.HaveLen(1))
		gomega.Expect(got[0]).To(gomega.Equal(IndexRow{
			ID: "t1", Title: "Task One", Status: "in_progress", Vault: "private-personal",
			SessionID: "sess-1", Goals: []string{"[[Goal]]"}, DeferDate: "2026-12-26",
			Flag: true, FlagSetBy: "operator", Role: "agent", Mode: "headless",
			Running: true, RunningSet: true, Path: "25 Tasks/Task One.md",
		}))
	})

	ginkgo.It("builds the task index from compact rows", func() {
		index := NewTaskIndexFromIndexRows([]IndexRow{{
			ID: "t1", Title: "Task One", Status: "in_progress", Vault: "private-personal",
			SessionID: "sess-1",
		}})
		ref, ok := index.Lookup("sess-1")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(ref.Title).To(gomega.Equal("Task One"))
		gomega.Expect(ref.Vault).To(gomega.Equal("private-personal"))
		gomega.Expect(ref.ID).To(gomega.Equal("t1"))
	})

	ginkgo.It("prefers the compact reader over the full-row projection", func() {
		fake := &compactIndexFake{
			fakeVaultAPI: fakeVaultAPI{all: map[string][]VaultAPIRow{
				"task": {{ID: "t1", Title: "Task One", Status: "in_progress", Vault: "private-personal"}},
			}},
		}
		source := VaultAPIFlaggedRowsSource{Client: fake}
		rows, _, err := source.allRowsAt(context.Background())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(fake.compactCalls).To(gomega.BeNumerically(">", 0))
		gomega.Expect(rows["task"]).To(gomega.HaveLen(1))
		gomega.Expect(rows["task"][0].Title).To(gomega.Equal("Task One"))
	})

	ginkgo.It("decodes the compact index over HTTP and reuses the cached list", func() {
		var hits atomic.Int64
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			_, _ = w.Write([]byte(`{"items":[{"id":"t1","title":"Task One","status":"in_progress","vault":"private-personal","claude_session_id":"sess-1","goals":["[[Goal]]"],"defer_date":"2026-12-26","flag":true,"flag_set_by":"operator","role":"agent","mode":"headless","running":true,"running_set":true,"path":"25 Tasks/Task One.md"}],"total":1}`))
		}))
		defer server.Close()
		client := HTTPVaultAPIClient{BaseURL: server.URL}
		fields := []string{"id", "title", "status", "vault", "claude_session_id", "goals",
			"defer_date", "flag", "flag_set_by", "role", "mode", "running", "running_set", "path"}

		first, at, err := client.ListIndexFieldsAt(context.Background(), "task", fields)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(first).To(gomega.HaveLen(1))
		gomega.Expect(first[0].Title).To(gomega.Equal("Task One"))
		gomega.Expect(first[0].SessionID).To(gomega.Equal("sess-1"))
		gomega.Expect(first[0].Goals).To(gomega.Equal([]string{"[[Goal]]"}))
		gomega.Expect(first[0].Path).To(gomega.Equal("25 Tasks/Task One.md"))
		gomega.Expect(at).NotTo(gomega.BeZero())

		second, _, err := client.ListIndexFieldsAt(context.Background(), "task", fields)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(second).To(gomega.HaveLen(1))
		gomega.Expect(hits.Load()).To(gomega.Equal(int64(1)), "a second read inside the TTL is served from the cache")
	})
})

// compactIndexFake is a VaultAPIClient whose compact index reader answers the
// unfiltered list read, so a test can prove allRowsAt prefers it.
type compactIndexFake struct {
	fakeVaultAPI
	compactCalls int
}

func (f *compactIndexFake) ListIndexFieldsAt(
	_ context.Context, kind string, _ []string,
) ([]IndexRow, time.Time, error) {
	f.compactCalls++
	return IndexRowsFromVaultRows(f.all[kind]), time.Now(), nil
}
