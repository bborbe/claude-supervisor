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

var _ = ginkgo.Describe("HTTPVaultAPIClient.WaitPage", func() {
	read := func(kind string, status int, body string) (VaultWaitPage, bool, string, error) {
		path := ""
		server := httptest.NewServer(http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
			if path == "" {
				path = req.URL.RequestURI()
			}
			resp.WriteHeader(status)
			_, _ = resp.Write([]byte(body))
		}))
		defer server.Close()
		page, found, err := HTTPVaultAPIClient{BaseURL: server.URL}.WaitPage(
			context.Background(), "my-vault", kind, "A B")
		return page, found, path, err
	}
	ginkgo.It("reads a task's wait fields by title and vault", func() {
		page, found, path, err := read("task", 200, `{"frontmatter":{"status":"in_progress","claude_session_id":"s",`+
			`"defer_date":"2026-12-28","park_event":"x","flag":true,"blocked_by":["[[B]]"]},"body":"b"}`)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(path).To(gomega.Equal("/tasks/A%20B?vault=my-vault"))
		gomega.Expect(page).To(gomega.Equal(VaultWaitPage{
			Status: "in_progress", SessionID: "s", DeferDate: "2026-12-28", ParkEvent: "x", Flag: "true", Flagged: true,
			BlockedBy: []string{"[[B]]"}, Body: "b",
		}))
	})
	ginkgo.It("reads a goal through its content route", func() {
		_, found, path, err := read("goal", 200, `{"frontmatter":{"status":"hold"},"body":""}`)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(path).To(gomega.Equal("/goals/A%20B/content?vault=my-vault"))
	})
	ginkgo.DescribeTable("reads the flag under its kind's rule",
		func(kind, flag string, want bool) {
			page, _, _, err := read(kind, 200, `{"frontmatter":{"status":"next"`+flag+`},"body":""}`)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(page.Flagged).To(gomega.Equal(want))
		},
		ginkgo.Entry("task true", "task", `,"flag":true`, true),
		ginkgo.Entry("task quoted", "task", `,"flag":"true"`, false),
		ginkgo.Entry("task absent", "task", ``, false),
		ginkgo.Entry("task yes", "task", `,"flag":"yes"`, true),
		ginkgo.Entry("task on", "task", `,"flag":"on"`, true),
		ginkgo.Entry("goal quoted", "goal", `,"flag":"true"`, true),
		ginkgo.Entry("goal false", "goal", `,"flag":false`, false),
	)
	ginkgo.It("reports a 404 as no page", func() {
		_, found, _, err := read("task", 404, `{"error":"not_found"}`)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeFalse())
	})
	ginkgo.DescribeTable("refuses a page it cannot read",
		func(status int, body string) {
			_, _, _, err := read("task", status, body)
			gomega.Expect(err).To(gomega.HaveOccurred())
		},
		ginkgo.Entry("outage", 500, ``),
		ginkgo.Entry("no body", 200, `{"frontmatter":{"status":"next"}}`),
		ginkgo.Entry("no status", 200, `{"frontmatter":{},"body":"b"}`),
		ginkgo.Entry("blocked_by of another shape", 200,
			`{"frontmatter":{"status":"next","blocked_by":[1]},"body":"b"}`),
	)
})

var _ = ginkgo.Describe("HTTPVaultAPIClient.WaitPageLog", func() {
	readLog := func(status int, body string) (string, bool, string, error) {
		path := ""
		server := httptest.NewServer(http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
			path = req.URL.RequestURI()
			resp.WriteHeader(status)
			_, _ = resp.Write([]byte(body))
		}))
		defer server.Close()
		content, found, err := HTTPVaultAPIClient{BaseURL: server.URL}.WaitPageLog(
			context.Background(), "my-vault", "task", "A B")
		return content, found, path, err
	}
	ginkgo.It("reads the task's log file by its vault-scoped path", func() {
		content, found, path, err := readLog(200, `{"content":"---\npage_type: log\n---\n\n- 2026-12-23 — x\n"}`)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(path).To(gomega.Equal("/pages/logs/tasks/A%20B%20Log.md?vault=my-vault"))
		gomega.Expect(content).To(gomega.ContainSubstring("- 2026-12-23 — x"))
	})
	ginkgo.It("uses the goal and topic log folders for those kinds", func() {
		_, _, goalPath, _ := readLog(200, `{"content":""}`)
		gomega.Expect(goalPath).To(gomega.ContainSubstring("logs/tasks/"))
		server := httptest.NewServer(http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
			gomega.Expect(req.URL.Path).To(gomega.HavePrefix("/pages/logs/goals/"))
			_, _ = resp.Write([]byte(`{"content":"x"}`))
		}))
		defer server.Close()
		_, _, err := HTTPVaultAPIClient{BaseURL: server.URL}.WaitPageLog(
			context.Background(), "v", "goal", "G")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
	})
	ginkgo.It("reports a 404 as no log file", func() {
		_, found, _, err := readLog(404, `{"error":"not_found"}`)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeFalse())
	})
})
