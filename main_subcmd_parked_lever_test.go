// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// Parity test for `parked-lever`, asserted against the fixture captured from the
// Python (`testdata/cmdhelpers/capture_batch5.py`) before it was deleted.

// parkedLeverCase is one fixture case: the run's args and its observable surface.
type parkedLeverCase struct {
	Name   string   `json:"name"`
	Args   []string `json:"args"`
	Stdout string   `json:"stdout"`
	Stderr string   `json:"stderr"`
	Exit   int      `json:"exit"`
}

// loadParkedLeverCases decodes the fifth-batch fixture file.
func loadParkedLeverCases() []parkedLeverCase {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "parked_lever.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []parkedLeverCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

var _ = ginkgo.Describe("parked-lever parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		for _, test := range loadParkedLeverCases() {
			var stdout, stderr bytes.Buffer
			exit := runParkedLever(test.Args, &stdout, &stderr)
			gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")
			gomega.Expect(stdout.String()).To(gomega.Equal(test.Stdout), test.Name+": stdout")
			gomega.Expect(stderr.String()).To(gomega.Equal(test.Stderr), test.Name+": stderr")
		}
	})

	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("parked-lever"))
	})
})
