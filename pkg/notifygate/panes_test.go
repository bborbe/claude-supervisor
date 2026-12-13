// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package notifygate_test

import (
	"encoding/json"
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
