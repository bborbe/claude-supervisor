// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The subject source's page reads must reach vault-api with the vault qualifier:
// a goal or topic id can exist in more than one vault, and an unqualified read of
// a colliding id is refused by vault-api (409 ambiguous_name). The typed fields
// come from the record endpoint; the body and members come from `/content`.
var _ = ginkgo.Describe("VaultAPISubjectSource page reads", func() {
	var (
		ctx      context.Context
		server   *httptest.Server
		requests []string
		source   *VaultAPISubjectSource
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		requests = nil
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests = append(requests, r.URL.Path+"?"+r.URL.RawQuery)
			w.WriteHeader(http.StatusOK)
			if strings.HasSuffix(r.URL.Path, "/content") {
				_, _ = w.Write([]byte(`{"frontmatter":{"status":"in_progress"},"body":"## Goals\n","members":[]}`))
				return
			}
			_, _ = w.Write([]byte(`{"status":"next","running":false,"running_set":true}`))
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
			"/Users/bborbe/Documents/Obsidian/seibert-personal",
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
			"/Users/bborbe/Documents/Obsidian/private-personal",
			"24 Goals/Colliding Goal.md",
		)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(requests).To(gomega.Equal([]string{
			"/api/v1/goals/Colliding Goal?vault=private-personal",
			"/api/v1/goals/Colliding Goal/content?vault=private-personal",
		}))
	})

	ginkgo.It("carries the typed status, running and running_set from the row", func() {
		doc, found, err := source.Page(
			ctx,
			"/Users/bborbe/Documents/Obsidian/private-personal",
			"24 Goals/Colliding Goal.md",
		)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(doc.Status).To(gomega.Equal("next"))
		gomega.Expect(doc.Running).To(gomega.BeFalse())
		gomega.Expect(doc.RunningSet).To(gomega.BeTrue())
		gomega.Expect(doc.Body).To(gomega.Equal("## Goals\n"))
	})
})
