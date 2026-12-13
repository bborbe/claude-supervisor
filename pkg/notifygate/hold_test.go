// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package notifygate_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/notifygate"
)

var _ = ginkgo.Describe("the Hold-window join", func() {
	ginkgo.It("reads a pane's window and the role map's Hold window the way the Python did", func() {
		data, err := os.ReadFile(filepath.Join("testdata", "hold.json"))
		gomega.Expect(err).To(gomega.BeNil())
		var fixture struct {
			PaneWindow []struct {
				Label   string `json:"label"`
				Listing []struct {
					PaneID   any `json:"pane_id"`
					WindowID any `json:"window_id"`
				} `json:"listing"`
				Pane any `json:"pane"`
				Out  *int `json:"out"`
			} `json:"pane_window"`
			HoldWindowID []struct {
				Label string          `json:"label"`
				Body  json.RawMessage `json:"body"`
				Out   *int            `json:"out"`
			} `json:"hold_window_id"`
		}
		gomega.Expect(json.Unmarshal(data, &fixture)).To(gomega.Succeed())

		for _, testCase := range fixture.PaneWindow {
			ginkgo.By("pane_window " + testCase.Label)
			listing := make([]notifygate.Pane, 0, len(testCase.Listing))
			for _, pane := range testCase.Listing {
				listing = append(listing, notifygate.Pane{PaneID: pane.PaneID, WindowID: pane.WindowID})
			}
			gomega.Expect(notifygate.PaneWindow(testCase.Pane, listing)).To(gomega.Equal(testCase.Out))
		}

		dir := ginkgo.GinkgoT().TempDir()
		for _, testCase := range fixture.HoldWindowID {
			ginkgo.By("hold_window_id " + testCase.Label)
			path := filepath.Join(dir, testCase.Label+".json")
			if string(testCase.Body) != "null" {
				gomega.Expect(os.WriteFile(path, testCase.Body, 0o600)).To(gomega.Succeed())
			}
			gomega.Expect(notifygate.HoldWindowID(context.Background(), path)).
				To(gomega.Equal(testCase.Out))
		}
	})

	ginkgo.It("refuses a bool window id rather than treating it as window 1", func() {
		// Python's bool IS an int, so the Python refused it explicitly; a coercion here would
		// park a gate in window 1.
		gomega.Expect(notifygate.PaneWindow(7, []notifygate.Pane{
			{PaneID: 7, WindowID: true},
		})).To(gomega.BeNil())
	})
})
