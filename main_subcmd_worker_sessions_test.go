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

// Parity test for `worker-sessions`, asserted against the fixture captured from
// the Python (`testdata/cmdhelpers/capture_batch7.py`) before it was deleted.
//
// ⚠️ This helper reads TWO routes, so the stand-in server serves both. A single
// catch-all handler like `check-spawn-ledger`'s would make a case that fails one
// endpoint indistinguishable from one that fails the other.

// workerSessionsCase is one fixture case: the two served payloads, their
// statuses, and the expected run.
type workerSessionsCase struct {
	Name         string      `json:"name"`
	Ledger       interface{} `json:"ledger"`
	LedgerStatus int         `json:"ledger_status"`
	Heartbeat    interface{} `json:"heartbeat"`
	ListStatus   int         `json:"list_status"`
	Run          recordedRun `json:"run"`
}

// loadWorkerSessionsCases decodes the seventh-batch fixture file.
func loadWorkerSessionsCases() []workerSessionsCase {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "worker_sessions.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []workerSessionsCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

// serveWorkerSessions serves both routes the helper reads, each with its own
// status. The per-id routes answer from the same payload, which is what the live
// store does.
func serveWorkerSessions(test workerSessionsCase) *httptest.Server {
	heartbeat, err := json.Marshal(test.Heartbeat)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	ledger, err := json.Marshal(test.Ledger)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(request.URL.Path, "/api/1.0/session-ledger") {
			writer.WriteHeader(test.LedgerStatus)
			_, _ = writer.Write(ledger)
			return
		}
		writer.WriteHeader(test.ListStatus)
		_, _ = writer.Write(heartbeat)
	}))
}

var _ = ginkgo.Describe("worker-sessions parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		for _, test := range loadWorkerSessionsCases() {
			// A fresh state dir per case: `--count` falls back to the last
			// successful count when a read fails, so a shared dir would let an
			// earlier success turn the two `unreadable_*` cases from exit 2 into
			// a stale success.
			ginkgo.GinkgoT().Setenv("XDG_STATE_HOME", ginkgo.GinkgoT().TempDir())
			// An empty registry dir, so the capturing host's own sessions never
			// contribute to the count.
			ginkgo.GinkgoT().Setenv("SUPERVISOR_SESSIONS_DIR", ginkgo.GinkgoT().TempDir())

			server := serveWorkerSessions(test)
			endpoint := server.URL
			// The Python was captured with the endpoint in the ENVIRONMENT, not
			// on the command line, so the fixture's args carry no `--endpoint`
			// and the Go side must read the same variable.
			ginkgo.GinkgoT().Setenv("ATTENTION_STORE_URL", endpoint)
			args := make([]string, 0, len(test.Run.Args))
			for _, arg := range test.Run.Args {
				args = append(args, strings.ReplaceAll(arg, "<ENDPOINT>", endpoint))
			}
			var stdout, stderr bytes.Buffer
			exit := runWorkerSessions(args, &stdout, &stderr)
			server.Close()

			gomega.Expect(exit).To(gomega.Equal(test.Run.Exit),
				test.Name+": exit — stderr was: "+stderr.String())
			gomega.Expect(stdout.String()).To(gomega.Equal(test.Run.Stdout), test.Name+": stdout")

			// The refusal's CAUSE is each client's own wording — the Python's
			// names its retry attempts, the Go client names its own. The contract
			// these cases pin is the verdict: exit 2 and an UNKNOWN line on
			// stderr, with nothing on stdout.
			if strings.HasPrefix(test.Name, "unreadable_") {
				gomega.Expect(stderr.String()).To(gomega.ContainSubstring("UNKNOWN"),
					test.Name+": stderr names the refusal")
				continue
			}
			gomega.Expect(stderr.String()).To(gomega.Equal(test.Run.Stderr),
				test.Name+": stderr")
		}
	})

	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("worker-sessions"))
	})
})
