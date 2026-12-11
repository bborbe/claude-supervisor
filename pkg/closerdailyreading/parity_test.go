// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package closerdailyreading_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/closerdailyreading"
)

// dataDir holds the goldens captured from the Python reader before it was
// deleted. Each case is a record root, the argv (with `{{root}}` standing for that
// root's path), and the Python's exact stdout, stderr and exit code. One case per
// exit class the contract defines.
const dataDir = "../../scripts/tests/testdata/closer-daily-reading"

// The root path is machine-specific, so the golden carries the placeholder in its
// place and the comparison re-substitutes it on both sides.
const rootPlaceholder = "{{root}}"

var _ = ginkgo.Describe("parity with the captured Python output", func() {
	entries, err := os.ReadDir(dataDir)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		caseDir := filepath.Join(dataDir, entry.Name())
		ginkgo.It(entry.Name(), func() {
			root := filepath.Join(caseDir, "root")
			argv := readArgs(caseDir, root)
			wantStdout := strings.ReplaceAll(readGolden(caseDir, "stdout"), rootPlaceholder, root)
			wantStderr := strings.ReplaceAll(readGolden(caseDir, "stderr"), rootPlaceholder, root)

			var stdout, stderr bytes.Buffer
			code := closerdailyreading.Run(argv, &stdout, &stderr, func(string) string { return "" })

			gomega.Expect(code).To(gomega.Equal(readExit(caseDir)), "exit code")
			gomega.Expect(stdout.String()).To(gomega.Equal(wantStdout), "stdout")
			gomega.Expect(stderr.String()).To(gomega.Equal(wantStderr), "stderr")
		})
	}
})

// readArgs reads a case's argv, resolving the root placeholder.
func readArgs(caseDir, root string) []string {
	var raw []string
	gomega.Expect(json.Unmarshal([]byte(readGolden(caseDir, "args")), &raw)).To(gomega.Succeed())
	for index, arg := range raw {
		raw[index] = strings.ReplaceAll(arg, rootPlaceholder, root)
	}
	return raw
}

// readGolden reads one golden file of a case.
func readGolden(caseDir, name string) string {
	content, err := os.ReadFile(filepath.Join(caseDir, name))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return string(content)
}

// readExit reads a case's expected exit code.
func readExit(caseDir string) int {
	var code int
	gomega.Expect(json.Unmarshal([]byte(strings.TrimSpace(readGolden(caseDir, "exit"))), &code)).
		To(gomega.Succeed())
	return code
}
