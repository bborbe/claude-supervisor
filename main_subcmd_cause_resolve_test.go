// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/causeresolve"
)

// Parity test for `cause-resolve`, asserted against the fixture captured from the Python
// (`testdata/cmdhelpers/capture_batch20.py`) before it was deleted.
//
// ⚠️ The fixture is the oracle and is never regenerated from this code.
//
// It records the whole input tree per case, so the replay rebuilds exactly what the Python
// read instead of re-deriving each case's setup from its name.

type causeResolveCase struct {
	Name   string            `json:"name"`
	Argv   []string          `json:"argv"`
	Files  map[string]string `json:"files"`
	Stdout string            `json:"stdout"`
	Stderr string            `json:"stderr"`
	Exit   int               `json:"exit"`
}

// causeArgparseBlock matches Python's usage block, a runtime artifact rather than a
// contract: the program name and the wrapped option list differ by interpreter version.
var causeArgparseBlock = regexp.MustCompile(`(?s)^usage:.*?error:.*\n`)

func loadCauseResolveCases() []causeResolveCase {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "cause_resolve.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []causeResolveCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

var _ = ginkgo.Describe("cause-resolve parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		for _, test := range loadCauseResolveCases() {
			dir := ginkgo.GinkgoT().TempDir()
			for rel, content := range test.Files {
				path := filepath.Join(dir, rel)
				gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o700)).To(gomega.Succeed())
				gomega.Expect(os.WriteFile(path, []byte(content), 0o600)).To(gomega.Succeed())
			}

			argv := make([]string, 0, len(test.Argv))
			jsonOut := false
			for _, argument := range test.Argv {
				if argument == "--json" {
					jsonOut = true
				}
				argv = append(argv, strings.ReplaceAll(argument, "<ROOT>", dir))
			}

			var stdout, stderr bytes.Buffer
			exit := causeresolve.Run(argv, &stdout, &stderr)

			gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")

			expected := strings.ReplaceAll(test.Stdout, "<ROOT>", dir)
			if jsonOut {
				// Compared as a document, not as bytes: Python escapes non-ASCII as
				// \uXXXX where Go writes UTF-8, and a JSON reader cannot tell the two
				// apart, so the escaping is not part of the contract.
				var want, got any
				gomega.Expect(json.Unmarshal([]byte(expected), &want)).To(gomega.Succeed(),
					test.Name+": fixture decodes")
				gomega.Expect(json.Unmarshal(stdout.Bytes(), &got)).To(gomega.Succeed(),
					test.Name+": stdout decodes")
				gomega.Expect(got).To(gomega.Equal(want), test.Name+": stdout")
			} else {
				gomega.Expect(stdout.String()).To(gomega.Equal(expected), test.Name+": stdout")
			}

			scrub := func(text string) string {
				text = strings.ReplaceAll(text, dir, "<ROOT>")
				return causeArgparseBlock.ReplaceAllString(text, "<ARGPARSE>")
			}
			gomega.Expect(scrub(stderr.String())).To(gomega.Equal(scrub(test.Stderr)),
				test.Name+": stderr")
		}
	})

	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("cause-resolve"))
	})
})
