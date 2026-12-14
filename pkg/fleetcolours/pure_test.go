// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetcolours_test

import (
	"encoding/json"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetcolours"
)

var _ = Describe("fleet colours", func() {
	It("agrees with the Python on every project_label case", func() {
		raw, err := os.ReadFile("testdata/project_label.json")
		Expect(err).To(BeNil())
		var cases []struct {
			Cwd      string `json:"cwd"`
			Expected string `json:"expected"`
		}
		Expect(json.Unmarshal(raw, &cases)).To(BeNil())
		Expect(len(cases)).To(BeNumerically(">=", 6))
		distinct := map[string]bool{}
		for _, c := range cases {
			distinct[c.Expected] = true
		}
		Expect(len(distinct)).To(BeNumerically(">=", 5), "the fixture must discriminate")
		for _, c := range cases {
			Expect(fleetcolours.ProjectLabel(c.Cwd)).To(Equal(c.Expected), c.Cwd)
		}
	})

	It("agrees with the Python on every counts_of case", func() {
		raw, err := os.ReadFile("testdata/counts_of.json")
		Expect(err).To(BeNil())
		var cases []struct {
			Label    string           `json:"label"`
			Rows     []map[string]any `json:"rows"`
			Expected map[string]int   `json:"expected"`
		}
		Expect(json.Unmarshal(raw, &cases)).To(BeNil())
		for _, c := range cases {
			Expect(fleetcolours.CountsOf(c.Rows)).To(Equal(c.Expected), c.Label)
		}
	})

	It("reads the LAST agent-colour record, scanning backwards", func() {
		dir := GinkgoT().TempDir()
		path := filepath.Join(dir, "t.jsonl")
		body := `{"type":"agent-color","agentColor":"red"}` + "\n" +
			`{"type":"other"}` + "\n" +
			`{"type":"agent-color","agentColor":"blue"}` + "\n" +
			`{"type":"other","note":"trailing"}` + "\n"
		Expect(os.WriteFile(path, []byte(body), 0o644)).To(BeNil())
		colour := fleetcolours.LastColour(path)
		Expect(colour).NotTo(BeNil())
		Expect(*colour).To(Equal("blue"), "the LAST record wins, not the first")
	})

	It("returns nil when the transcript carries no colour", func() {
		dir := GinkgoT().TempDir()
		path := filepath.Join(dir, "t.jsonl")
		Expect(os.WriteFile(path, []byte(`{"type":"other"}`+"\n"), 0o644)).To(BeNil())
		Expect(fleetcolours.LastColour(path)).To(BeNil(), "no record is not the same as default")
	})
})
