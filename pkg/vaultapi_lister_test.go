// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"encoding/json"
	"net/http"
	"net/http/httptest"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The vault-api lister replaced the `vault-cli config list` subprocess. These
// specs pin the two properties that make the replacement safe: it decodes the
// endpoint's seven fields, and an unreadable list is an error rather than a
// plausible empty one.
var _ = ginkgo.Describe("vaultAPILister", func() {
	newLister := func(handler http.HandlerFunc) VaultLister {
		server := httptest.NewServer(handler)
		ginkgo.DeferCleanup(server.Close)
		return NewVaultAPILister(HTTPVaultAPIClient{BaseURL: server.URL})
	}

	ginkgo.It("decodes the vault list the endpoint serves", func() {
		lister := newLister(func(w http.ResponseWriter, r *http.Request) {
			gomega.Expect(r.URL.Path).To(gomega.Equal("/vaults"))
			gomega.Expect(r.Header.Get("X-Gateway-Secret")).To(gomega.BeEmpty())
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []Vault{{
					Name:            "private-personal",
					Path:            "/vaults/private-personal",
					TasksDir:        "25 Tasks",
					WorkerLauncher:  "/bin/cc-private-worker",
					ManagerLauncher: "/bin/cc-private-manager",
				}},
				"total": 1,
			})
		})

		vaults, err := lister.List(context.Background())

		gomega.Expect(err).To(gomega.Succeed())
		gomega.Expect(vaults).To(gomega.HaveLen(1))
		gomega.Expect(vaults[0].Name).To(gomega.Equal("private-personal"))
		gomega.Expect(vaults[0].TasksDir).To(gomega.Equal("25 Tasks"))
		gomega.Expect(vaults[0].WorkerLauncher).To(gomega.Equal("/bin/cc-private-worker"))
		gomega.Expect(vaults[0].ManagerLauncher).To(gomega.Equal("/bin/cc-private-manager"))
	})

	ginkgo.It("returns an error, never an empty list, when vault-api is unavailable", func() {
		lister := newLister(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "down", http.StatusServiceUnavailable)
		})

		vaults, err := lister.List(context.Background())

		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(vaults).To(gomega.BeNil())
		gomega.Expect(stderrors.Is(err, ErrVaultListUnreadable)).To(gomega.BeTrue())
		gomega.Expect(stderrors.Is(err, ErrVaultListCanceled)).To(gomega.BeFalse())
	})

	ginkgo.It("returns an error when the body carries no items array", func() {
		lister := newLister(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{}`))
		})

		vaults, err := lister.List(context.Background())

		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(vaults).To(gomega.BeNil())
		gomega.Expect(stderrors.Is(err, ErrVaultListUnreadable)).To(gomega.BeTrue())
	})

	ginkgo.It("returns an empty slice for a genuinely empty configured set", func() {
		lister := newLister(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"items":[],"total":0}`))
		})

		vaults, err := lister.List(context.Background())

		gomega.Expect(err).To(gomega.Succeed())
		gomega.Expect(vaults).To(gomega.BeEmpty())
	})

	ginkgo.It("reports an already-cancelled caller as cancelled, not unavailable", func() {
		lister := newLister(func(_ http.ResponseWriter, _ *http.Request) {})

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		_, err := lister.List(ctx)

		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(stderrors.Is(err, ErrVaultListCanceled)).To(gomega.BeTrue())
		gomega.Expect(stderrors.Is(err, ErrVaultListUnreadable)).To(gomega.BeFalse())
	})
})
