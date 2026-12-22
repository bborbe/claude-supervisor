// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The subject source's page reads must reach vault-api with the vault qualifier:
// a goal or topic id can exist in more than one vault, and an unqualified read of
// a colliding id is refused by vault-api (409 ambiguous_name). The typed status
// comes from the record endpoint; the body and members come from `/content`.
var _ = ginkgo.Describe("VaultAPISubjectSource page reads", func() {
	var (
		ctx        context.Context
		server     *httptest.Server
		requests   []string
		source     *VaultAPISubjectSource
		rowStatus  int
		rowPayload string
		content    string
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		requests = nil
		rowStatus = http.StatusOK
		rowPayload = `{"status":"next"}`
		content = `{"frontmatter":{"status":"in_progress"},"body":"## Goals\n","members":[]}`
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests = append(requests, r.URL.Path+"?"+r.URL.RawQuery)
			if strings.HasSuffix(r.URL.Path, "/content") {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(content))
				return
			}
			w.WriteHeader(rowStatus)
			_, _ = w.Write([]byte(rowPayload))
		}))
		source = &VaultAPISubjectSource{
			Client: HTTPVaultAPIClient{BaseURL: server.URL + "/api/v1"},
		}
	})

	ginkgo.AfterEach(func() {
		server.Close()
	})

	ginkgo.It("sends the vault qualifier on a topic page read", func() {
		_, found, err := source.Page(
			ctx,
			"/vaults/seibert-personal",
			"23 Topics/Collaborative AI Workspace.md",
		)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(requests).To(gomega.Equal([]string{
			"/api/v1/topics/Collaborative AI Workspace?vault=seibert-personal",
			"/api/v1/topics/Collaborative AI Workspace/content?vault=seibert-personal",
		}))
	})

	ginkgo.It("sends the vault qualifier on a goal page read", func() {
		_, found, err := source.Page(
			ctx,
			"/vaults/private-personal",
			"24 Goals/Colliding Goal.md",
		)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(requests).To(gomega.Equal([]string{
			"/api/v1/goals/Colliding Goal?vault=private-personal",
			"/api/v1/goals/Colliding Goal/content?vault=private-personal",
		}))
	})

	ginkgo.It("carries the typed status from the row", func() {
		doc, found, err := source.Page(
			ctx,
			"/vaults/private-personal",
			"24 Goals/Colliding Goal.md",
		)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(doc.Status).To(gomega.Equal("next"))
		gomega.Expect(doc.Body).To(gomega.Equal("## Goals\n"))
	})

	ginkgo.It("carries running state and the exemption reason from the typed row, not the content frontmatter", func() {
		rowPayload = `{"status":"next","running":false,"running_set":true,"quiet_check_exempt":"wake-counted"}`
		// The content route's frontmatter disagrees on every typed field; the row
		// must win because the content map is never read.
		content = `{"frontmatter":{"status":"in_progress","running":true,"quiet_check_exempt":"from-content"},"body":"## Goals\n","members":[]}`

		doc, found, err := source.Page(
			ctx,
			"/vaults/private-personal",
			"24 Goals/Colliding Goal.md",
		)

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(doc.Status).To(gomega.Equal("next"))
		gomega.Expect(doc.Running).To(gomega.BeFalse())
		gomega.Expect(doc.RunningSet).To(gomega.BeTrue())
		gomega.Expect(doc.QuietCheckExempt).To(gomega.Equal("wake-counted"))
	})

	ginkgo.It("carries the operator's flag from the typed row", func() {
		for setBy, want := range map[string]bool{"operator": true, "legacy": true, "agent": false} {
			rowPayload = `{"status":"in_progress","running":false,"running_set":true,"flag":true,"flag_set_by":"` + setBy + `"}`
			doc, _, err := source.Page(ctx, "/vaults/private-personal", "24 Goals/Colliding Goal.md")
			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(doc.OperatorFlagged).To(gomega.Equal(want), setBy)
		}
	})

	ginkgo.It("does not let the operator's flag lift a held row's stand-down", func() {
		rowPayload = `{"status":"hold","running":false,"running_set":true,"flag":true,"flag_set_by":"operator"}`
		doc, _, err := source.Page(ctx, "/vaults/private-personal", "24 Goals/Colliding Goal.md")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(doc.OperatorFlagged).To(gomega.BeFalse())
	})

	ginkgo.It("does not let the operator's flag lift a deferred row's stand-down", func() {
		for deferDate, want := range map[string]bool{"2999-01-01": false, "2020-01-01": true} {
			rowPayload = `{"status":"in_progress","running":false,"running_set":true,"flag":true,"flag_set_by":"operator","defer_date":"` + deferDate + `"}`
			doc, _, err := source.Page(ctx, "/vaults/private-personal", "24 Goals/Colliding Goal.md")
			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(doc.OperatorFlagged).To(gomega.Equal(want), deferDate)
		}
	})

	ginkgo.It("reads a row whose fields are absent as zero values", func() {
		rowPayload = `{}`

		doc, found, err := source.Page(
			ctx,
			"/vaults/private-personal",
			"24 Goals/Colliding Goal.md",
		)

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(doc.Status).To(gomega.BeEmpty())
		gomega.Expect(doc.Running).To(gomega.BeFalse())
		gomega.Expect(doc.RunningSet).To(gomega.BeFalse())
		gomega.Expect(doc.QuietCheckExempt).To(gomega.BeEmpty())
	})

	ginkgo.It("returns the row read's error rather than an empty document", func() {
		rowStatus = http.StatusInternalServerError
		rowPayload = `{"error":"boom"}`

		_, found, err := source.Page(
			ctx,
			"/vaults/private-personal",
			"24 Goals/Colliding Goal.md",
		)

		gomega.Expect(err).NotTo(gomega.BeNil())
		gomega.Expect(stderrors.Is(err, ErrVaultAPIUnavailable)).To(gomega.BeTrue())
		gomega.Expect(found).To(gomega.BeFalse())
	})

	ginkgo.It("refuses a path that is not a goal or topic page", func() {
		_, found, err := source.Page(ctx, "/vaults/private-personal", "25 Tasks/Some Task.md")
		gomega.Expect(err).NotTo(gomega.BeNil())
		gomega.Expect(found).To(gomega.BeFalse())
		gomega.Expect(requests).To(gomega.BeEmpty())
	})
})
