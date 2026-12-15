// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/a2alocalcontrol"
)

// Parity test for `a2a-local-control`, asserted against the fixture captured from the
// Python (`testdata/cmdhelpers/capture_batch25.py`) before it was deleted.
// ⚠️ The fixture is the oracle and is never regenerated from this code.

type a2aLocalControlCase struct {
	Name     string            `json:"name"`
	Argv     []string          `json:"argv"`
	Env      map[string]string `json:"env"`
	Status   int               `json:"status"`
	Body     string            `json:"body"`
	Stub     string            `json:"stub"`
	Stdout   string            `json:"stdout"`
	Stderr   string            `json:"stderr"`
	Exit     int               `json:"exit"`
	Requests []any             `json:"requests"`
}

var (
	a2aUUIDPattern     = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	a2aReachReason     = regexp.MustCompile(`(?s)(a2a-local-control: the controller could not be reached: ).*`)
	a2aCannotRunReason = regexp.MustCompile(`(?m)(a2a-local-control: cannot run .* for key pLv8Mw: ).*$`)
	a2aEnvNames        = []string{"A2A_AUTH_TOKEN", "SUPERVISOR_A2A_URL_LOCAL", "SUPERVISOR_TEAMVAULT_CLI", "SUPERVISOR_TEAMVAULT_CONFIG", "TEAMVAULT_CONFIG", "HOME"}
)

// scrubA2ALocalControl removes interpreter-specific text: the argparse usage block, the
// program-name suffix, and the OS-level reason text of an unreachable endpoint / missing binary.
func scrubA2ALocalControl(text string) string {
	text = strings.ReplaceAll(text, "a2a-local-control.py", "a2a-local-control")
	if strings.HasPrefix(text, "usage:") {
		if idx := strings.Index(text, ": error:"); idx >= 0 {
			text = "<USAGE>" + text[idx:]
		} else {
			text = "<USAGE>"
		}
	}
	text = a2aReachReason.ReplaceAllString(text, "${1}<REASON>")
	return a2aCannotRunReason.ReplaceAllString(text, "${1}<REASON>")
}

func normalizeA2A(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := map[string]any{}
		for key, item := range v {
			if s, ok := item.(string); ok && a2aUUIDPattern.MatchString(s) {
				out[key] = "<UUID>"
			} else {
				out[key] = normalizeA2A(item)
			}
		}
		return out
	case []any:
		out := make([]any, 0, len(v))
		for _, item := range v {
			out = append(out, normalizeA2A(item))
		}
		return out
	default:
		return value
	}
}

func loadA2ALocalControlCases() []a2aLocalControlCase {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "a2a_local_control.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []a2aLocalControlCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

var _ = ginkgo.Describe("a2a-local-control parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		for _, test := range loadA2ALocalControlCases() {
			root := ginkgo.GinkgoT().TempDir()
			if test.Stub != "" {
				gomega.Expect(os.WriteFile(filepath.Join(root, "tv-cli"), []byte("#!/bin/sh\n"+test.Stub), 0o755)).To(gomega.Succeed())
			}
			recorded := []any{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				decoder := json.NewDecoder(bytes.NewReader(body))
				decoder.UseNumber()
				var parsed any
				if err := decoder.Decode(&parsed); err == nil {
					recorded = append(recorded, parsed)
				} else {
					recorded = append(recorded, map[string]any{"unparseable": string(body)})
				}
				w.WriteHeader(test.Status)
				_, _ = w.Write([]byte(test.Body))
			}))
			endpoint := server.URL + "/a2a"
			for _, name := range a2aEnvNames {
				ginkgo.GinkgoT().Setenv(name, "")
			}
			ginkgo.GinkgoT().Setenv("HOME", root)
			for key, value := range test.Env {
				ginkgo.GinkgoT().Setenv(key, strings.NewReplacer("<ENDPOINT>", endpoint, "<ROOT>", root).Replace(value))
			}
			replacer := strings.NewReplacer("<ENDPOINT>", endpoint, "<ROOT>", root)
			argv := make([]string, 0, len(test.Argv))
			for _, argument := range test.Argv {
				argv = append(argv, replacer.Replace(argument))
			}
			var stdout, stderr bytes.Buffer
			exit := a2alocalcontrol.Run(argv, &stdout, &stderr)
			server.Close()

			gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")
			gomega.Expect(stdout.String()).To(gomega.Equal(strings.ReplaceAll(test.Stdout, "<ROOT>", root)), test.Name+": stdout")
			gomega.Expect(scrubA2ALocalControl(strings.ReplaceAll(stderr.String(), root, "<ROOT>"))).
				To(gomega.Equal(scrubA2ALocalControl(test.Stderr)), test.Name+": stderr")
			gomega.Expect(recorded).To(gomega.HaveLen(len(test.Requests)), test.Name+": request count")
			for i := range recorded {
				gotJSON, err := json.Marshal(normalizeA2A(recorded[i]))
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				wantJSON, err := json.Marshal(normalizeA2A(test.Requests[i]))
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				gomega.Expect(string(gotJSON)).To(gomega.Equal(string(wantJSON)), test.Name+": request body")
			}
		}
	})

	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("a2a-local-control"))
	})
})
