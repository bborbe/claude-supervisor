// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
)

// Parity tests for the second batch: `spawn-ledger` and `own-park-check`, asserted
// against fixtures captured from the Python (`testdata/cmdhelpers/capture_batch2.py`)
// before it was deleted.

// httpCase is one fixture case: the served ledger, its status, and the expected run.
type httpCase struct {
	Name   string      `json:"name"`
	Ledger interface{} `json:"ledger"`
	Status int         `json:"status"`
	Run    recordedRun `json:"run"`
}

// loadHTTPCases decodes one batch-2 fixture file.
func loadHTTPCases(name string) []httpCase {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", name))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []httpCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

// serveLedger serves the case's payload at every path with its status.
func serveLedger(test httpCase) *httptest.Server {
	body, err := json.Marshal(test.Ledger)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(test.Status)
		_, _ = writer.Write(body)
	}))
}

// elapsedMillis matches the read's timing, which varies per run.
var elapsedMillis = regexp.MustCompile(`after \d+ ms`)

// assertHTTPRun compares one HTTP-backed invocation with the fixture.
func assertHTTPRun(label string, want recordedRun, stdout, stderr string, exit int) {
	ginkgo.GinkgoHelper()
	gomega.Expect(exit).To(gomega.Equal(want.Exit), label+": exit")
	gomega.Expect(stdout).To(gomega.Equal(want.Stdout), label+": stdout")
	gomega.Expect(elapsedMillis.ReplaceAllString(stderr, "after <MS> ms")).
		To(gomega.Equal(want.Stderr), label+": stderr")
}

var _ = ginkgo.Describe("second-batch helper parity", func() {
	ginkgo.It("spawn-ledger matches the captured Python output", func() {
		for _, test := range loadHTTPCases("spawn_ledger.json") {
			server := serveLedger(test)
			ginkgo.GinkgoT().Setenv("ATTENTION_STORE_URL", server.URL)
			var stdout, stderr bytes.Buffer
			exit := runSpawnLedger(test.Run.Args, &stdout, &stderr)
			server.Close()
			assertHTTPRun("spawn-ledger "+test.Name, test.Run, stdout.String(), stderr.String(), exit)
		}
	})

	ginkgo.It("own-park-check matches the captured Python verdicts", func() {
		for _, test := range loadHTTPCases("own_park_check.json") {
			server := serveLedger(test)
			ginkgo.GinkgoT().Setenv("ATTENTION_STORE_URL", server.URL)
			var stdout, stderr bytes.Buffer
			exit := runOwnParkCheck(test.Run.Args, &stdout, &stderr)
			server.Close()
			assertHTTPRun("own-park-check "+test.Name, test.Run, stdout.String(), stderr.String(), exit)
		}
	})

	ginkgo.It("registers the second batch", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElements(
			"spawn-ledger", "own-park-check"))
	})

	ginkgo.It("refuses a spawn-ledger invocation without --json", func() {
		var stdout, stderr bytes.Buffer
		gomega.Expect(runSpawnLedger(nil, &stdout, &stderr)).To(gomega.Equal(2))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("usage: spawn-ledger --json"))
	})

	ginkgo.It("refuses an own-park-check with no readable ledger and no self", func() {
		var stdout, stderr bytes.Buffer
		exit := runOwnParkCheck([]string{"--self", "", "--session", "x"}, &stdout, &stderr)
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("no --self session id"))
	})

	ginkgo.It("renders the ledger as Python's json.dumps does", func() {
		body, err := pkg.PyJSONDumps(map[string]interface{}{
			"b": 1, "a": []interface{}{"x:y"},
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(string(body)).To(gomega.Equal(`{"a": ["x:y"], "b": 1}`))
	})
})
