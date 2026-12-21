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

type taskRecordRows struct {
	rows      []VaultAPIRow
	record    VaultTaskRecord
	found     bool
	err       error
	recordHit int
	lastID    string
	listCalls int
}

func (f *taskRecordRows) ListVault(context.Context, string, string) ([]VaultAPIRow, error) {
	f.listCalls++
	return f.rows, nil
}

func (f *taskRecordRows) TaskRecord(
	ctx context.Context, vault, id string,
) (VaultTaskRecord, bool, error) {
	f.recordHit++
	f.lastID = id
	return f.record, f.found, f.err
}

var _ = ginkgo.Describe("the single-task record read", func() {
	ginkgo.It("answers TaskRefFromPage from one task record addressed by the row id", func() {
		rows := &taskRecordRows{
			record: VaultTaskRecord{Status: "in_progress", SessionID: "s-1"},
			found:  true,
		}
		ref, err := TaskRefFromPage(
			context.Background(), rows, "private-personal", "Some Task", "task-id-1", "s-1",
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(ref).NotTo(gomega.BeNil())
		gomega.Expect(ref.Status).To(gomega.Equal("in_progress"))
		gomega.Expect(ref.Vault).To(gomega.Equal("private-personal"))
		gomega.Expect(ref.ID).To(gomega.Equal("task-id-1"))
		gomega.Expect(rows.lastID).To(gomega.Equal("task-id-1"))
		gomega.Expect(rows.recordHit).To(gomega.Equal(1))
		gomega.Expect(rows.listCalls).To(gomega.Equal(0))
	})

	ginkgo.It("returns no ref when the record names another session or is absent", func() {
		rows := &taskRecordRows{
			record: VaultTaskRecord{Status: "in_progress", SessionID: "other"},
			found:  true,
		}
		ref, err := TaskRefFromPage(
			context.Background(), rows, "private-personal", "Some Task", "task-id-1", "s-1",
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(ref).To(gomega.BeNil())

		missing := &taskRecordRows{found: false}
		ref, err = TaskRefFromPage(
			context.Background(), missing, "private-personal", "Some Task", "task-id-1", "s-1",
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(ref).To(gomega.BeNil())
	})

	ginkgo.It("falls back to the list path without an opaque row id", func() {
		rows := &taskRecordRows{
			record: VaultTaskRecord{Status: "in_progress", SessionID: "s-1"},
			found:  true,
			rows: []VaultAPIRow{{
				ID: "task-id-1", Title: "Some Task", Status: "completed", SessionID: "s-1",
			}},
		}
		ref, err := TaskRefFromPage(
			context.Background(), rows, "private-personal", "Some Task", "", "s-1",
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(ref).NotTo(gomega.BeNil())
		gomega.Expect(ref.Status).To(gomega.Equal("completed"))
		gomega.Expect(ref.ID).To(gomega.Equal("task-id-1"))
		gomega.Expect(rows.recordHit).To(gomega.Equal(0))
		gomega.Expect(rows.listCalls).To(gomega.Equal(1))
	})

	ginkgo.It("refuses a blank vault instead of reading the default vault", func() {
		rows := &taskRecordRows{
			record: VaultTaskRecord{Status: "in_progress", SessionID: "s-1"},
			found:  true,
		}
		ref, err := TaskRefFromPage(
			context.Background(), rows, "", "Some Task", "task-id-1", "s-1",
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(ref).To(gomega.BeNil())
		gomega.Expect(rows.recordHit).To(gomega.Equal(0))

		called := false
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			called = true
			w.WriteHeader(http.StatusNotFound)
		}))
		defer server.Close()
		client := HTTPVaultAPIClient{BaseURL: server.URL}
		_, found, err := client.TaskRecord(context.Background(), "", "task-id-1")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeFalse())
		gomega.Expect(called).To(gomega.BeFalse())
	})

	ginkgo.It("answers TaskBySessionIDWithIndex from the index id plus one record read", func() {
		rows := &taskRecordRows{
			record: VaultTaskRecord{Status: "in_progress", SessionID: "s-1"},
			found:  true,
			rows: []VaultAPIRow{{
				ID:    "task-id-1",
				Title: "Some Task", Status: "in_progress", SessionID: "s-1",
				Vault: "private-personal",
			}},
		}
		holder := &TaskIndexHolder{}
		holder.Set(NewTaskIndexFromRows(rows.rows))
		ref, err := TaskBySessionIDWithIndex(
			context.Background(), rows, []Vault{{Name: "private-personal"}}, holder, "s-1",
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(ref).NotTo(gomega.BeNil())
		gomega.Expect(ref.Status).To(gomega.Equal("in_progress"))
		gomega.Expect(rows.recordHit).To(gomega.Equal(1))
		gomega.Expect(rows.listCalls).To(gomega.Equal(0))
	})

	ginkgo.It("reads one task record over HTTP by id and maps a 404 to not found", func() {
		var path string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path = r.URL.RequestURI()
			if r.URL.Path != "/tasks/task-id-1" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(
				`{"frontmatter":{"status":"completed","claude_session_id":"s-1"},"body":"x"}`,
			))
		}))
		defer server.Close()
		client := HTTPVaultAPIClient{BaseURL: server.URL}

		record, found, err := client.TaskRecord(context.Background(), "private-personal", "task-id-1")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(record.Status).To(gomega.Equal("completed"))
		gomega.Expect(record.SessionID).To(gomega.Equal("s-1"))
		gomega.Expect(path).To(gomega.Equal("/tasks/task-id-1?vault=private-personal"))

		_, found, err = client.TaskRecord(context.Background(), "private-personal", "missing-id")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeFalse())
	})
})
