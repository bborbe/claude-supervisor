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

var _ = ginkgo.Describe("the Hold question's three states", func() {
	ginkgo.It("answers held / not-held / unreadable the way the Python did", func() {
		data, err := os.ReadFile(filepath.Join("testdata", "holdstate.json"))
		gomega.Expect(err).To(gomega.BeNil())
		var fixture struct {
			HoldState []struct {
				Label       string `json:"label"`
				InHoldWindo *bool  `json:"in_hold_window"`
				IsHeld      *bool  `json:"is_held"`
			} `json:"hold_state"`
		}
		gomega.Expect(json.Unmarshal(data, &fixture)).To(gomega.Succeed())

		// The inputs each captured case used, so the fixture's verdicts can be re-driven.
		listing := []notifygate.Pane{{PaneID: 7, WindowID: 3}, {PaneID: 8, WindowID: 9}}
		lookup := func(target string, _ []notifygate.Pane) (any, bool) {
			switch target {
			case "sess-in-hold":
				return 7, true
			case "sess-elsewhere":
				return 8, true
			default:
				return nil, false
			}
		}
		window := func(value int) *int { return &value }

		for _, testCase := range fixture.HoldState {
			ginkgo.By("case " + testCase.Label)
			var holdWindow *int
			var panes []notifygate.Pane = listing
			holds := map[string]any{}
			target := "sess-in-hold"
			switch testCase.Label {
			case "unreadable-listing":
				holdWindow, panes = window(3), nil
			case "no-role-map":
				holdWindow = nil
			case "explicit-hold":
				holdWindow, holds, target = window(3), map[string]any{"sess-elsewhere": map[string]any{"by": "op"}}, "sess-elsewhere"
			case "elsewhere":
				holdWindow, target = window(3), "sess-elsewhere"
			case "unknown-session":
				holdWindow, target = window(3), "sess-unknown"
			case "empty-session":
				holdWindow, target = window(3), ""
			default:
				holdWindow = window(3)
			}

			inWindow := notifygate.InHoldWindow(target, holdWindow, panes, lookup)
			gomega.Expect(triState(inWindow)).To(gomega.Equal(testCase.InHoldWindo), testCase.Label+" in_hold_window")
			held := notifygate.IsHeld(target, holds, inWindow)
			gomega.Expect(triState(held)).To(gomega.Equal(testCase.IsHeld), testCase.Label+" is_held")
		}
	})
})

// triState renders a HoldState as the Python's True / False / None, so a captured null is a
// distinguishable expectation rather than a zero value.
func triState(state notifygate.HoldState) *bool {
	value := state == notifygate.Held
	if state == notifygate.HoldUnreadable {
		return nil
	}
	return &value
}
