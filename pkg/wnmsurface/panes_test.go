// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package wnmsurface_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/wnmsurface"
)

// stubPaneRoute points SUPERVISOR_WRAPPER_URL at an httptest server that serves
// the captured listing through the wrapper's GET /api/1.0/panes envelope, or
// fails. This exercises the real HTTP call + parse path rather than a
// monkeypatched call, which is the only way the golden proves anything about
// production.
func stubPaneRoute(listingPath string, status int) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status != http.StatusOK {
			http.Error(w, "mux not running", status)
			return
		}
		raw, err := os.ReadFile(listingPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var panes []map[string]any
		gomega.Expect(json.Unmarshal(raw, &panes)).To(gomega.Succeed())
		projected := make([]map[string]any, 0, len(panes))
		for _, pane := range panes {
			projected = append(projected, map[string]any{
				"pane_id":  pane["pane_id"],
				"title":    pane["title"],
				"tty_name": pane["tty_name"],
			})
		}
		w.Header().Set("content-type", "application/json")
		gomega.Expect(json.NewEncoder(w).Encode(map[string]any{"panes": projected})).To(gomega.Succeed())
	}))
	ginkgo.DeferCleanup(srv.Close)
	ginkgo.GinkgoT().Setenv("SUPERVISOR_WRAPPER_URL", srv.URL)
}

var _ = ginkgo.Describe("WeztermPanes", func() {
	ginkgo.It("matches the captured listing", func() {
		listing, err := filepath.Abs(filepath.Join(goldenRoot, "wezterm_panes", "live-listing.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		stubPaneRoute(listing, http.StatusOK)

		got, err := wnmsurface.WeztermPanes(context.Background())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		var want map[string]int
		readJSON(filepath.Join(goldenRoot, "wezterm_panes", "live-listing", "golden.json"), &want)
		gomega.Expect(got).To(gomega.HaveLen(len(want)))
		for id, wantID := range want {
			pane, ok := got[id]
			gomega.Expect(ok).To(gomega.BeTrue(), "pane %q missing", id)
			gomega.Expect(pane.PaneID).To(gomega.Equal(wantID), "pane %q", id)
		}
	})

	ginkgo.It("returns nil, not an empty map, when the read fails", func() {
		stubPaneRoute("", http.StatusInternalServerError)

		got, err := wnmsurface.WeztermPanes(context.Background())
		gomega.Expect(err).To(gomega.HaveOccurred())
		// nil, not an empty map: a failed read cannot prove a pane is gone.
		gomega.Expect(got).To(gomega.BeNil())
	})
})
