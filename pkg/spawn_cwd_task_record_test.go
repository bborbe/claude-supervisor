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
	record    VaultTaskRecord
	found     bool
	err       error
	recordHit int
	listCalls int
}

func (f *taskRecordRows) ListVault(context.Context, string, string) ([]VaultAPIRow, error) {
	f.listCalls++
	return nil, nil
}

func (f *taskRecordRows) TaskRecord(
	ctx context.Context, vault, title string,
) (VaultTaskRecord, bool, error) {
	f.recordHit++
	return f.record, f.found, f.err
}

var _ = ginkgo.Describe("the single-task record read", func() {
	ginkgo.It("answers TaskRefFromPage and TaskStatus from one task record, never the list", func() {
		rows := &taskRecordRows{
			record: VaultTaskRecord{Title: "Some Task", Status: "in_progress", SessionID: "s-1"},
			found:  true,
		}
		ref, err := TaskRefFromPage(context.Background(), rows, "private-personal", "Some Task", "s-1")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(ref).NotTo(gomega.BeNil())
		gomega.Expect(ref.Status).To(gomega.Equal("in_progress"))
		gomega.Expect(ref.Vault).To(gomega.Equal("private-personal"))

		status, err := TaskStatus(context.Background(), rows, "private-personal", "Some Task")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(status).To(gomega.Equal("in_progress"))
		gomega.Expect(rows.recordHit).To(gomega.Equal(2))
		gomega.Expect(rows.listCalls).To(gomega.Equal(0))
	})

	ginkgo.It("returns no ref when the record names another session or is absent", func() {
		rows := &taskRecordRows{
			record: VaultTaskRecord{Title: "Some Task", Status: "in_progress", SessionID: "other"},
			found:  true,
		}
		ref, err := TaskRefFromPage(context.Background(), rows, "private-personal", "Some Task", "s-1")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(ref).To(gomega.BeNil())

		missing := &taskRecordRows{found: false}
		ref, err = TaskRefFromPage(context.Background(), missing, "private-personal", "Some Task", "s-1")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(ref).To(gomega.BeNil())
		status, err := TaskStatus(context.Background(), missing, "private-personal", "Some Task")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(status).To(gomega.BeEmpty())
	})

	ginkgo.It("refuses a blank vault instead of reading the default vault", func() {
		rows := &taskRecordRows{
			record: VaultTaskRecord{Title: "Some Task", Status: "in_progress", SessionID: "s-1"},
			found:  true,
		}
		ref, err := TaskRefFromPage(context.Background(), rows, "", "Some Task", "s-1")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(ref).To(gomega.BeNil())
		status, err := TaskStatus(context.Background(), rows, "", "Some Task")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(status).To(gomega.BeEmpty())
		gomega.Expect(rows.recordHit).To(gomega.Equal(0))

		called := false
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			called = true
			w.WriteHeader(http.StatusNotFound)
		}))
		defer server.Close()
		client := HTTPVaultAPIClient{BaseURL: server.URL}
		_, found, err := client.TaskRecord(context.Background(), "", "Some Task")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeFalse())
		gomega.Expect(called).To(gomega.BeFalse())
	})

	ginkgo.It("reads one task record over HTTP and maps a 404 to not found", func() {
		var path string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path = r.URL.RequestURI()
			if r.URL.Path != "/tasks/Some Task" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(
				`{"frontmatter":{"status":"completed","claude_session_id":"s-1"},"body":"x"}`,
			))
		}))
		defer server.Close()
		client := HTTPVaultAPIClient{BaseURL: server.URL}

		record, found, err := client.TaskRecord(context.Background(), "private-personal", "Some Task")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(record.Status).To(gomega.Equal("completed"))
		gomega.Expect(record.SessionID).To(gomega.Equal("s-1"))
		gomega.Expect(path).To(gomega.Equal("/tasks/Some%20Task?vault=private-personal"))

		_, found, err = client.TaskRecord(context.Background(), "private-personal", "Missing Task")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeFalse())
	})
})
