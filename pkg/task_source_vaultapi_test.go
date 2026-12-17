// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// TaskByID completes a shallow row with the two body-derived fields the list
// projection may not carry. The frontmatter-derived fields come from the typed
// row, never from the page's frontmatter map.
var _ = ginkgo.Describe("VaultAPITaskSource TaskByID", func() {
	const pageBody = "# Progress\n\n- [x] one\n- [ ] two\n"

	var (
		ctx    context.Context
		server *httptest.Server
		source *VaultAPITaskSource
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"frontmatter":{"status":"completed"},"body":"# Progress\n\n- [x] one\n- [ ] two\n"}`))
		}))
		source = &VaultAPITaskSource{
			Client: HTTPVaultAPIClient{BaseURL: server.URL + "/api/v1"},
		}
	})

	ginkgo.AfterEach(func() {
		server.Close()
	})

	ginkgo.It("keeps the shallow row's typed fields and adds the body-derived ones", func() {
		shallow := sweepgate.Task{
			ID:              "row-id",
			Name:            "Some Task",
			Status:          "in_progress",
			Phase:           "execution",
			OperatorFlagged: true,
			Role:            "agent",
			Mode:            "headless",
			Session:         "sid-1",
			SessionIDs:      []string{"sid-1"},
			Goals:           []string{"Some Goal"},
			BlockedBy:       []string{"Other Task"},
			DeferDate:       "2099-01-01",
			DeclaredWait:    "until tomorrow",
			Mtime:           time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC),
		}

		task, found, err := source.TaskByID(
			ctx,
			"/Users/bborbe/Documents/Obsidian/private-personal",
			shallow,
		)

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(task.ProgressHash).To(gomega.Equal(sweepgate.ProgressHash(pageBody)))
		gomega.Expect(task.Met).To(gomega.Equal("1/2"))
		gomega.Expect(task.BodyDerived).To(gomega.BeTrue())
		gomega.Expect(task.Status).To(gomega.Equal("in_progress"))
		gomega.Expect(task.Phase).To(gomega.Equal("execution"))
		gomega.Expect(task.OperatorFlagged).To(gomega.BeTrue())
		gomega.Expect(task.Goals).To(gomega.Equal([]string{"Some Goal"}))
		gomega.Expect(task.BlockedBy).To(gomega.Equal([]string{"Other Task"}))
		gomega.Expect(task.DeferDate).To(gomega.Equal("2099-01-01"))
		gomega.Expect(task.DeclaredWait).To(gomega.Equal("until tomorrow"))
	})
})
