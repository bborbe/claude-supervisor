// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package openitems_test

import (
	"encoding/json"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/openitems"
)

var _ = Describe("open-items", func() {
	It("agrees with the Python on every filename_candidates case", func() {
		raw, err := os.ReadFile("testdata/filename_candidates.json")
		Expect(err).To(BeNil())
		var cases []struct {
			Title    string   `json:"title"`
			Expected []string `json:"expected"`
		}
		Expect(json.Unmarshal(raw, &cases)).To(BeNil())
		Expect(len(cases)).To(BeNumerically(">=", 4))
		for _, c := range cases {
			Expect(openitems.FilenameCandidates(c.Title)).To(Equal(c.Expected), c.Title)
		}
	})

	It("agrees with the Python on every target_state case, all four states covered", func() {
		raw, err := os.ReadFile("testdata/target_state.json")
		Expect(err).To(BeNil())
		var cases []struct {
			Label string         `json:"label"`
			Item  map[string]any `json:"item"`
			Dirs  []string       `json:"dirs"`
			State string         `json:"state"`
			Path  *string        `json:"path"`
		}
		Expect(json.Unmarshal(raw, &cases)).To(BeNil())

		// ⚠️ Assert the fixture covers all four states before trusting the loop: three of
		// four `unknown` would pass against a port that always returns unknown.
		states := map[string]bool{}
		for _, c := range cases {
			states[c.State] = true
		}
		Expect(states).To(HaveLen(4), "none/ok/unresolvable/unknown must all appear")

		// The fixture's `path` is a basename captured from a temp dir that no longer
		// exists, so the probe matches on the expected basename rather than the real
		// filesystem. `stored-path-ok` resolves via `task_path`, the rest via `dirs`.
		for _, c := range cases {
			exists := func(p string) bool {
				return c.Path != nil && filepath.Base(p) == *c.Path
			}
			state, path := openitems.TargetState(c.Item, c.Dirs, exists)
			Expect(string(state)).To(Equal(c.State), c.Label)
			if c.Path == nil {
				Expect(path).To(BeEmpty(), c.Label)
			} else {
				Expect(filepath.Base(path)).To(Equal(*c.Path), c.Label)
			}
		}
	})
})
