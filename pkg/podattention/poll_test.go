// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package podattention_test

import (
	"bytes"
	"encoding/json"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/podattention"
)

// pollCase is one row of testdata/render_poll.json — the Python's `render_poll` run over
// both item classes, so the printed terminal and the exit code are the Python's own.
type pollCase struct {
	Label string         `json:"label"`
	Item  map[string]any `json:"item"`
	Code  int            `json:"code"`
	Out   string         `json:"out"`
}

var _ = Describe("render_poll parity", func() {
	It("matches the Python's terminal and exit code on every arm", func() {
		raw, err := os.ReadFile("testdata/render_poll.json")
		Expect(err).To(BeNil())
		var cases []pollCase
		Expect(json.Unmarshal(raw, &cases)).To(Succeed())
		Expect(cases).NotTo(BeEmpty())

		// The fixture must discriminate: OPEN, ANSWERED and NOT_OPERATOR_ANSWERED all appear.
		seen := map[string]bool{}
		for _, c := range cases {
			for _, prefix := range []string{"OPEN", "ANSWERED:", "NOT_OPERATOR_ANSWERED:"} {
				if len(c.Out) >= len(prefix) && c.Out[:len(prefix)] == prefix {
					seen[prefix] = true
				}
			}
		}
		Expect(seen).To(HaveLen(3), "all three terminals must appear, or the fixture cannot discriminate")

		for _, c := range cases {
			var out bytes.Buffer
			Expect(podattention.RenderPoll(c.Item, &out)).To(Equal(c.Code), c.Label)
			Expect(out.String()).To(Equal(c.Out), c.Label)
		}
	})
})
