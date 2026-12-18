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

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("session-exit-coverage subcommand", func() {
	serveLedger := func(rows any) *httptest.Server {
		body, err := json.Marshal(rows)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		return httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write(body)
		}))
	}

	ginkgo.It("prints the coverage line over the window", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.WriteFile(
			filepath.Join(dir, "session-covered.log"),
			[]byte("2026-12-15T10:00:00Z\tkind=exited\tsession=covered\tpid=1\t"+
				"rc=0\tsignal=none\tsender=none\twriter=wrapper\tturns=1\n"),
			0o600,
		)).To(gomega.Succeed())
		server := serveLedger([]map[string]any{
			{"session_id": "covered", "mode": "headless", "ended_at": "2026-12-15T10:00:00Z"},
			{"session_id": "missing", "mode": "headless", "ended_at": "2026-12-15T11:00:00Z"},
			{"session_id": "old", "mode": "headless", "ended_at": "2026-12-13T10:00:00Z"},
			{"session_id": "tab", "mode": "interactive", "ended_at": "2026-12-15T10:00:00Z"},
		})
		defer server.Close()
		var stdout, stderr bytes.Buffer
		exit := runSessionExitCoverage([]string{
			"--endpoint", server.URL,
			"--dir", dir,
			"--sessions-dir", ginkgo.GinkgoT().TempDir(),
			"--now", "2026-12-15T12:00:00Z",
		}, &stdout, &stderr)
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stdout.String()).To(gomega.Equal(
			"job=session-exit-coverage action=coverage window_hours=24" +
				" exited=2 recorded=1 missing=1 coverage_pct=50.0\n",
		))
	})

	ginkgo.It("refuses an unreadable ledger with exit 2", func() {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			writer.WriteHeader(http.StatusInternalServerError)
		}))
		defer server.Close()
		var stdout, stderr bytes.Buffer
		exit := runSessionExitCoverage([]string{
			"--endpoint", server.URL,
			"--now", "2026-12-15T12:00:00Z",
		}, &stdout, &stderr)
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stdout.String()).To(gomega.BeEmpty())
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("spawn ledger unreadable"))
	})

	ginkgo.It("refuses an unparseable --now with exit 2", func() {
		var stdout, stderr bytes.Buffer
		exit := runSessionExitCoverage([]string{"--now", "not-a-time"}, &stdout, &stderr)
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("--now is not an ISO-8601 instant"))
	})

	ginkgo.It("refuses a non-positive or NaN --window-hours with exit 2", func() {
		for _, value := range []string{"0", "-1", "NaN"} {
			var stdout, stderr bytes.Buffer
			exit := runSessionExitCoverage([]string{"--window-hours", value}, &stdout, &stderr)
			gomega.Expect(exit).To(gomega.Equal(2))
			gomega.Expect(stderr.String()).To(
				gomega.ContainSubstring("--window-hours must be a positive finite number"))
		}
	})

	ginkgo.It("refuses an unknown flag with exit 2", func() {
		var stdout, stderr bytes.Buffer
		exit := runSessionExitCoverage([]string{"--nope"}, &stdout, &stderr)
		gomega.Expect(exit).To(gomega.Equal(2))
	})
})
