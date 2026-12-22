// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"net/http"
	"net/http/httptest"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The list decode sizes the row slice from the envelope's trailing `total` and
// streams the body through the v2 decoder. These specs pin the parity that makes
// that swap safe: the same rows as a whole-body decode, and the same outage on a
// body that does not parse as one JSON value.
var _ = ginkgo.Describe("vault-api list decode", func() {
	var (
		ctx    context.Context
		server *httptest.Server
		body   string
		client HTTPVaultAPIClient
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(body))
		}))
		client = HTTPVaultAPIClient{BaseURL: server.URL + "/api/v1"}
	})

	ginkgo.AfterEach(func() {
		if server != nil {
			server.Close()
		}
	})

	ginkgo.It("decodes the same rows as a whole-body decode when total sizes the slice", func() {
		body = `{"items":[` +
			`{"id":"a","title":"First \"quoted\" — ünïcode","path":"25 Tasks/A.md","status":"in_progress",` +
			`"flag":true,"vault":"private-personal","claude_session_id":"s1","goals":["[[Goal]]"],` +
			`"role":"agent","mode":"headless","defer_date":"2026-12-20","running":true,"running_set":true,` +
			`"unknown_field":{"nested":[1,2,3]}},` +
			`{"id":"b","title":"Second","path":"25 Tasks/B.md","status":"completed",` +
			`"flag":false,"vault":"private-personal","claude_session_id":"","goals":[],` +
			`"role":"","mode":"","defer_date":"","running":false,"running_set":false}` +
			`],"total":2,"warnings":[],"vaults":["private-personal"]}`

		rows, err := client.ListAll(ctx, "task")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(2))
		gomega.Expect(rows[0].ID).To(gomega.Equal("a"))
		gomega.Expect(rows[0].Title).To(gomega.Equal(`First "quoted" — ünïcode`))
		gomega.Expect(rows[0].Flag).To(gomega.BeTrue())
		gomega.Expect(rows[0].SessionID).To(gomega.Equal("s1"))
		gomega.Expect(rows[0].Goals).To(gomega.Equal([]string{"[[Goal]]"}))
		gomega.Expect(rows[0].DeferDate).To(gomega.Equal("2026-12-20"))
		gomega.Expect(rows[0].Running).To(gomega.BeTrue())
		gomega.Expect(rows[0].RunningSet).To(gomega.BeTrue())
		gomega.Expect(rows[1].ID).To(gomega.Equal("b"))
		gomega.Expect(rows[1].Status).To(gomega.Equal("completed"))
		gomega.Expect(rows[1].Goals).To(gomega.BeEmpty())
	})

	ginkgo.It("decodes a list whose envelope carries no total", func() {
		body = `{"items":[{"id":"a","title":"Only","status":"in_progress","vault":"private-personal"}]}`

		rows, err := client.ListAll(ctx, "task")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Title).To(gomega.Equal("Only"))
	})

	ginkgo.It("decodes a list whose total exceeds the items served", func() {
		body = `{"items":[{"id":"a","title":"Only"}],"total":99}`

		rows, err := client.ListAll(ctx, "task")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].ID).To(gomega.Equal("a"))
		// The oversized hint must not stay pinned as the returned slice's capacity.
		gomega.Expect(cap(rows)).To(gomega.Equal(1))
	})

	ginkgo.It("clamps a hostile total to the body's size instead of allocating from it", func() {
		body = `{"items":[],"total":999999999}`

		rows, err := client.ListAll(ctx, "task")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.BeEmpty())
		gomega.Expect(vaultAPIListCapacityHint([]byte(body))).To(gomega.Equal(len(body) / 2))
	})

	ginkgo.It("accepts trailing whitespace after the envelope", func() {
		body = "{\"items\":[{\"id\":\"a\",\"title\":\"Only\"}],\"total\":1}\n"

		rows, err := client.ListAll(ctx, "task")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].ID).To(gomega.Equal("a"))
	})

	ginkgo.It("returns an empty slice when items is null", func() {
		body = `{"items":null,"total":0}`

		rows, err := client.ListAll(ctx, "task")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).NotTo(gomega.BeNil())
		gomega.Expect(rows).To(gomega.BeEmpty())
	})

	ginkgo.It("returns an empty slice when the envelope carries no items", func() {
		body = `{"total":0}`

		rows, err := client.ListAll(ctx, "task")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).NotTo(gomega.BeNil())
		gomega.Expect(rows).To(gomega.BeEmpty())
	})

	ginkgo.DescribeTable("reports an undecodable list body as an outage",
		func(responseBody string) {
			body = responseBody

			_, err := client.ListAll(ctx, "task")
			gomega.Expect(stderrors.Is(err, ErrVaultAPIUnavailable)).To(gomega.BeTrue())
		},
		ginkgo.Entry("not json", `not json`),
		ginkgo.Entry("empty body", ``),
		ginkgo.Entry("truncated", `{"items":[{"id":"a"`),
		ginkgo.Entry("trailing garbage after the envelope", `{"items":[]}garbage`),
		ginkgo.Entry("second JSON value after the envelope", `{"items":[]} {"items":[]}`),
	)

	ginkgo.DescribeTable("vaultAPIListCapacityHint reads only the trailing total",
		func(raw string, expected int) {
			gomega.Expect(vaultAPIListCapacityHint([]byte(raw))).To(gomega.Equal(expected))
		},
		ginkgo.Entry("total present", `{"items":[],"total":5}`, 5),
		ginkgo.Entry("total with spaces around the colon", `{"items":[],"total" : 7}`, 7),
		ginkgo.Entry("total without a colon", `{"items":[],"total"}`, 0),
		ginkgo.Entry("total clamped to the body's size", `{"items":[],"total":999999999}`, 15),
		ginkgo.Entry("no total", `{"items":[]}`, 0),
		ginkgo.Entry("null total", `{"items":[],"total":null}`, 0),
		ginkgo.Entry("string total", `{"items":[],"total":"12"}`, 0),
		ginkgo.Entry("zero total", `{"items":[],"total":0}`, 0),
		ginkgo.Entry("negative total", `{"items":[],"total":-5}`, 0),
		ginkgo.Entry("nested total before the envelope's", `{"items":[{"total":1}],"total":3}`, 3),
		ginkgo.Entry("oversized number", `{"items":[],"total":1234567890}`, 0),
	)
})
