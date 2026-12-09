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
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// Parity test for `opened-recently`, asserted against the fixture captured from
// the Python (`testdata/cmdhelpers/capture_batch3.py`) before it was deleted.

// openedRecentlyCase is one fixture case: the served ledger, its status, whether
// the endpoint is dead, and the expected run.
type openedRecentlyCase struct {
	Name   string      `json:"name"`
	Ledger interface{} `json:"ledger"`
	Status int         `json:"status"`
	Dead   bool        `json:"dead"`
	Run    recordedRun `json:"run"`
}

// loadOpenedRecentlyCases decodes the third-batch fixture file.
func loadOpenedRecentlyCases() []openedRecentlyCase {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "opened_recently.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []openedRecentlyCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

// serveOpenedRecently serves the case's ledger at every path with its status.
func serveOpenedRecently(test openedRecentlyCase) *httptest.Server {
	body, err := json.Marshal(test.Ledger)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(test.Status)
		_, _ = writer.Write(body)
	}))
}

// deadEndpoint is a URL nothing listens on: bind, take the port, close it.
func deadEndpoint() string {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := server.URL
	server.Close()
	return url
}

var _ = ginkgo.Describe("opened-recently parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		for _, test := range loadOpenedRecentlyCases() {
			endpoint := deadEndpoint()
			var server *httptest.Server
			if !test.Dead {
				server = serveOpenedRecently(test)
				endpoint = server.URL
			}
			// The capture drove the endpoint through the environment, exactly as the
			// command does, so the fixture's args carry no `--endpoint`.
			ginkgo.GinkgoT().Setenv("ATTENTION_STORE_URL", endpoint)
			args := make([]string, 0, len(test.Run.Args))
			for _, arg := range test.Run.Args {
				args = append(args, strings.ReplaceAll(arg, "<ENDPOINT>", endpoint))
			}
			var stdout, stderr bytes.Buffer
			exit := runOpenedRecently(args, &stdout, &stderr)
			if server != nil {
				server.Close()
			}

			gomega.Expect(exit).To(gomega.Equal(test.Run.Exit), test.Name+": exit")
			gomega.Expect(stdout.String()).To(gomega.Equal(test.Run.Stdout), test.Name+": stdout")
			if test.Dead {
				// The refusal's CAUSE is the Go client's own wording; the Python's is
				// `ECONNREFUSED (…)`. Pin the line that matters — the fold itself.
				gomega.Expect(strings.TrimRight(stderr.String(), "\n")).To(
					gomega.HaveSuffix(lastLine(test.Run.Stderr)), test.Name+": stderr tail")
				continue
			}
			gomega.Expect(elapsedMillis.ReplaceAllString(stderr.String(), "after <MS> ms")).
				To(gomega.Equal(test.Run.Stderr), test.Name+": stderr")
		}
	})

	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("opened-recently"))
	})

	ginkgo.It("refuses an invocation without --subject", func() {
		var stdout, stderr bytes.Buffer
		gomega.Expect(runOpenedRecently(nil, &stdout, &stderr)).To(gomega.Equal(2))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("usage: opened-recently"))
	})
})

// lastLine returns the final non-empty line of text.
var trailingNewline = regexp.MustCompile(`\n+$`)

func lastLine(text string) string {
	lines := strings.Split(strings.TrimRight(trailingNewline.ReplaceAllString(text, ""), "\n"), "\n")
	return lines[len(lines)-1]
}
