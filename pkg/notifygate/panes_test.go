// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package notifygate_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/notifygate"
)

var _ = ginkgo.Describe("the pane join", func() {
	ginkgo.It("finds a session's pane through the registry name and strips the activity glyph", func() {
		data, err := os.ReadFile(filepath.Join("testdata", "panes.json"))
		gomega.Expect(err).To(gomega.BeNil())
		var fixture struct {
			SessionPane []struct {
				Label   string `json:"label"`
				Listing []struct {
					PaneID any    `json:"pane_id"`
					Title  string `json:"title"`
				} `json:"listing"`
				Session string `json:"session"`
				Out     any    `json:"out"`
			} `json:"session_pane"`
		}
		gomega.Expect(json.Unmarshal(data, &fixture)).To(gomega.Succeed())
		names := map[string]string{"session-a": "sid-a", "session-b": "sid-b"}

		for _, testCase := range fixture.SessionPane {
			ginkgo.By("case " + testCase.Label)
			listing := make([]notifygate.Pane, 0, len(testCase.Listing))
			for _, pane := range testCase.Listing {
				listing = append(listing, notifygate.Pane{PaneID: pane.PaneID, Title: pane.Title})
			}
			got := notifygate.SessionPane(testCase.Session, listing, names)
			if testCase.Out == nil {
				gomega.Expect(got).To(gomega.BeNil())
				continue
			}
			gomega.Expect(toInt(got)).To(gomega.Equal(toInt(testCase.Out)))
		}
	})
})

func toInt(value any) int {
	switch typed := value.(type) {
	case int:
		return typed
	case float64:
		return int(typed)
	default:
		return -1
	}
}

var _ = ginkgo.Describe("ReadPanes", func() {
	ginkgo.It("reads the pane listing from the claude-wrapper pane route", func() {
		requested := make(chan string, 1)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requested <- r.Method + " " + r.URL.Path
			_, _ = w.Write([]byte(`{"panes":[{"window_id":2,"pane_id":83,"title":"hold"}]}`))
		}))
		defer srv.Close()
		ginkgo.GinkgoT().Setenv("SUPERVISOR_WRAPPER_URL", srv.URL)

		panes, ok := notifygate.ReadPanes(context.Background())
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(panes).To(gomega.HaveLen(1))
		gomega.Expect(panes[0].WindowID).To(gomega.Equal(2))
		gomega.Expect(panes[0].PaneID).To(gomega.Equal(83))
		gomega.Expect(<-requested).To(gomega.Equal("GET /api/1.0/panes"))
	})

	ginkgo.It("reports a failed route read as ok=false, never an empty list", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "mux wedged", http.StatusInternalServerError)
		}))
		defer srv.Close()
		ginkgo.GinkgoT().Setenv("SUPERVISOR_WRAPPER_URL", srv.URL)

		panes, ok := notifygate.ReadPanes(context.Background())
		gomega.Expect(ok).To(gomega.BeFalse())
		gomega.Expect(panes).To(gomega.BeNil())
	})

	ginkgo.It("treats an absent wrapper daemon as no panes", func() {
		ginkgo.GinkgoT().Setenv("SUPERVISOR_WRAPPER_URL", "http://127.0.0.1:1")

		panes, ok := notifygate.ReadPanes(context.Background())
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(panes).NotTo(gomega.BeNil())
		gomega.Expect(panes).To(gomega.BeEmpty())
	})
})
