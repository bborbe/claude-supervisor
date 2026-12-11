// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package voiceaskpairing_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/voiceaskpairing"
)

// dataDir holds the goldens captured from the Python reader before it was
// deleted. Each case is a transcript, the argv (with `{{transcript}}` standing for
// the file's path), and the Python's exact stdout, stderr and exit code.
const dataDir = "../../scripts/tests/testdata/voice-ask-pairing"

// The path a case is run against is machine-specific, so the golden carries the
// placeholder in its place and the comparison re-substitutes it on both sides.
const transcriptPlaceholder = "{{transcript}}"

var _ = ginkgo.Describe("parity with the captured Python stdout", func() {
	entries, err := os.ReadDir(dataDir)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		caseDir := filepath.Join(dataDir, entry.Name())
		ginkgo.It(entry.Name(), func() {
			transcript := filepath.Join(caseDir, "transcript.jsonl")
			argv := readArgs(caseDir, transcript)
			wantStdout := strings.ReplaceAll(readFile(caseDir, "stdout"), transcriptPlaceholder, transcript)
			wantStderr := strings.ReplaceAll(readFile(caseDir, "stderr"), transcriptPlaceholder, transcript)

			var stdout, stderr bytes.Buffer
			code := voiceaskpairing.Run(argv, &stdout, &stderr)

			gomega.Expect(code).To(gomega.Equal(readExit(caseDir)), "exit code")
			gomega.Expect(stdout.String()).To(gomega.Equal(wantStdout), "stdout")
			gomega.Expect(stderr.String()).To(gomega.Equal(wantStderr), "stderr")
		})
	}
})

// readArgs reads a case's argv, resolving the transcript placeholder.
func readArgs(caseDir, transcript string) []string {
	var raw []string
	gomega.Expect(json.Unmarshal([]byte(readFile(caseDir, "args")), &raw)).To(gomega.Succeed())
	for index, arg := range raw {
		raw[index] = strings.ReplaceAll(arg, transcriptPlaceholder, transcript)
	}
	return raw
}

// readFile reads one golden file of a case.
func readFile(caseDir, name string) string {
	content, err := os.ReadFile(filepath.Join(caseDir, name))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return string(content)
}

// readExit reads a case's expected exit code.
func readExit(caseDir string) int {
	var code int
	gomega.Expect(json.Unmarshal([]byte(strings.TrimSpace(readFile(caseDir, "exit"))), &code)).
		To(gomega.Succeed())
	return code
}
