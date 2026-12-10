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
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// Parity test for `check-spawn-ledger`, asserted against the fixture captured from the
// Python (`testdata/cmdhelpers/capture_batch6.py`) before it was deleted.

// checkSpawnLedgerCase is one fixture case: the served ledger, its status, whether the
// endpoint is dead, and the expected run.
type checkSpawnLedgerCase struct {
	Name   string      `json:"name"`
	Ledger interface{} `json:"ledger"`
	Status int         `json:"status"`
	Dead   bool        `json:"dead"`
	Run    recordedRun `json:"run"`
}

// loadCheckSpawnLedgerCases decodes the sixth-batch fixture file.
func loadCheckSpawnLedgerCases() []checkSpawnLedgerCase {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "check_spawn_ledger.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []checkSpawnLedgerCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

// serveCheckSpawnLedger serves the case's ledger at every path with its status.
func serveCheckSpawnLedger(test checkSpawnLedgerCase) *httptest.Server {
	body, err := json.Marshal(test.Ledger)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(test.Status)
		_, _ = writer.Write(body)
	}))
}

var _ = ginkgo.Describe("check-spawn-ledger parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		for _, test := range loadCheckSpawnLedgerCases() {
			endpoint := deadEndpoint()
			var server *httptest.Server
			if !test.Dead {
				server = serveCheckSpawnLedger(test)
				endpoint = server.URL
			}
			ginkgo.GinkgoT().Setenv("ATTENTION_STORE_URL", endpoint)
			args := make([]string, 0, len(test.Run.Args))
			for _, arg := range test.Run.Args {
				args = append(args, strings.ReplaceAll(arg, "<ENDPOINT>", endpoint))
			}
			var stdout, stderr bytes.Buffer
			exit := runCheckSpawnLedger(args, &stdout, &stderr)
			if server != nil {
				server.Close()
			}

			gomega.Expect(exit).To(gomega.Equal(test.Run.Exit), test.Name+": exit")
			gomega.Expect(stdout.String()).To(gomega.Equal(test.Run.Stdout), test.Name+": stdout")
			if test.Dead {
				// The refusal's CAUSE is the Go client's own wording; the Python's is
				// `ECONNREFUSED (…)`. The verdict — exit 0, "nothing to check" — is the
				// contract this case pins, and stdout carries it.
				continue
			}
			gomega.Expect(elapsedMillis.ReplaceAllString(stderr.String(), "after <MS> ms")).
				To(gomega.Equal(test.Run.Stderr), test.Name+": stderr")
		}
	})

	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("check-spawn-ledger"))
	})

	ginkgo.It("refuses an unparseable --now", func() {
		var stdout, stderr bytes.Buffer
		exit := runCheckSpawnLedger([]string{"--now", "yesterday"}, &stdout, &stderr)
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("--now"))
	})
})
