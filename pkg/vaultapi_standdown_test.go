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

var _ = ginkgo.Describe("HTTPVaultAPIClient ListStanddownRows", func() {
	var (
		ctx    context.Context
		server *httptest.Server
		client HTTPVaultAPIClient
		paths  []string
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		paths = nil
	})

	ginkgo.AfterEach(func() {
		if server != nil {
			server.Close()
			server = nil
		}
	})

	serve := func(body string) {
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			paths = append(paths, r.URL.Path+"?"+r.URL.RawQuery)
			_, _ = w.Write([]byte(body))
		}))
		client = HTTPVaultAPIClient{BaseURL: server.URL + "/api/v1"}
	}

	ginkgo.It("asks the task route for the stand-down projection only", func() {
		serve(`{"items":[{"title":"A Task","path":"25 Tasks/A Task.md",` +
			`"vault":"private-personal","running":false,"running_set":true}]}`)

		rows, err := client.ListStanddownRows(ctx, OpenKindTask)

		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Title).To(gomega.Equal("A Task"))
		gomega.Expect(rows[0].Path).To(gomega.Equal("25 Tasks/A Task.md"))
		gomega.Expect(rows[0].Vault).To(gomega.Equal("private-personal"))
		gomega.Expect(rows[0].RunningSet).To(gomega.BeTrue())
		gomega.Expect(rows[0].Running).To(gomega.BeFalse())
		gomega.Expect(paths).To(gomega.Equal([]string{
			"/api/v1/tasks?fields=title,path,vault,running,running_set,flag,flag_set_by,status,defer_date",
		}))
	})

	ginkgo.It("reads goals and topics unfiltered because those routes refuse fields", func() {
		serve(`{"items":[{"title":"A Goal","path":"24 Goals/A Goal.md",` +
			`"vault":"private-personal","running":true,"running_set":true}]}`)

		rows, err := client.ListStanddownRows(ctx, OpenKindGoal)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		_, err = client.ListStanddownRows(ctx, OpenKindTopic)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		gomega.Expect(paths).To(gomega.Equal([]string{"/api/v1/goals?", "/api/v1/topics?"}))
	})

	ginkgo.It("falls back to the unfiltered list when the server refuses the projection", func() {
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			paths = append(paths, r.URL.Path+"?"+r.URL.RawQuery)
			if r.URL.Query().Get("fields") != "" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"unknown_field","filter":"fields"}`))
				return
			}
			_, _ = w.Write([]byte(`{"items":[{"title":"A Task","path":"25 Tasks/A Task.md",` +
				`"vault":"private-personal","running":false,"running_set":true}]}`))
		}))
		client = HTTPVaultAPIClient{BaseURL: server.URL + "/api/v1"}

		rows, err := client.ListStanddownRows(ctx, OpenKindTask)

		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Title).To(gomega.Equal("A Task"))
		gomega.Expect(paths).To(gomega.Equal([]string{
			"/api/v1/tasks?fields=title,path,vault,running,running_set,flag,flag_set_by,status,defer_date",
			"/api/v1/tasks?",
		}))
	})

	ginkgo.It("answers an empty items array as an empty slice", func() {
		serve(`{"items":[]}`)

		rows, err := client.ListStanddownRows(ctx, OpenKindTask)

		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(rows).To(gomega.BeEmpty())
	})

	ginkgo.It("refuses an unknown kind", func() {
		serve(`{"items":[]}`)

		_, err := client.ListStanddownRows(ctx, "unknown")

		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(paths).To(gomega.BeEmpty())
	})
})
