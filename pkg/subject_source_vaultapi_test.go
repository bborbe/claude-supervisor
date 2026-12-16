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

// The subject source's page reads must reach vault-api with the vault qualifier:
// a goal or topic id can exist in more than one vault, and an unqualified read of
// a colliding id is refused by vault-api (409 ambiguous_name).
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
			_, _ = w.Write([]byte(`{"frontmatter":{"status":"in_progress"},"body":"## Goals\n","members":[]}`))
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
			"/api/v1/goals/Colliding Goal/content?vault=private-personal",
		}))
	})
})
