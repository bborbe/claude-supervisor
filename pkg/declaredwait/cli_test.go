// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package declaredwait_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/declaredwait"
)

// cliParityCase is one recorded Python invocation. The fixture was captured by
// testdata/capture_fixture.py from scripts/declared-wait.py before it was deleted.
type cliParityCase struct {
	Name   string            `json:"name"`
	Argv   []string          `json:"argv"`
	Files  map[string]string `json:"files"`
	Env    map[string]string `json:"env"`
	Exit   int               `json:"exit"`
	Stdout string            `json:"stdout"`
	Stderr string            `json:"stderr"`
}

// loadCLIParity reads every recorded case.
func loadCLIParity() []cliParityCase {
	file, err := os.Open(filepath.Join("testdata", "cli_parity.jsonl"))
	gomega.Expect(err).To(gomega.BeNil())
	defer func() { _ = file.Close() }()

	cases := make([]cliParityCase, 0, 16)
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var one cliParityCase
		gomega.Expect(json.Unmarshal([]byte(line), &one)).To(gomega.Succeed())
		cases = append(cases, one)
	}
	gomega.Expect(scanner.Err()).To(gomega.Succeed())
	gomega.Expect(cases).ToNot(gomega.BeEmpty())
	return cases
}

var _ = ginkgo.Describe("declared-wait CLI parity", func() {
	ginkgo.It("replays every case captured from the Python", func() {
		cases := loadCLIParity()
		gomega.Expect(cases).To(gomega.HaveLen(15))

		for _, testCase := range cases {
			testCase := testCase
			ginkgo.By(testCase.Name)

			tmp := ginkgo.GinkgoT().TempDir()
			for name, content := range testCase.Files {
				gomega.Expect(os.WriteFile(
					filepath.Join(tmp, name), []byte(content), 0o600,
				)).To(gomega.Succeed())
			}
			ginkgo.GinkgoT().Setenv("ATTENTION_STATE_DIR", tmp)
			ginkgo.GinkgoT().Setenv("SUPERVISOR_WAIT_MAX_AGE_S", "")
			for key, value := range testCase.Env {
				ginkgo.GinkgoT().Setenv(key, value)
			}

			var out, errOut bytes.Buffer
			code := declaredwait.Run(testCase.Argv, &out, &errOut)

			gomega.Expect(code).To(gomega.Equal(testCase.Exit), "exit for %s", testCase.Name)
			gomega.Expect(normaliseCLI(tmp, out.String())).To(
				gomega.Equal(testCase.Stdout), "stdout for %s", testCase.Name)
			gomega.Expect(normaliseCLI(tmp, errOut.String())).To(
				gomega.Equal(testCase.Stderr), "stderr for %s", testCase.Name)
		}
	})
})

// normaliseCLI applies the same two substitutions the fixture captured with: the
// temp dir, and a `--verdicts` age column (which cannot be byte-stable).
func normaliseCLI(tmp, text string) string {
	out := strings.ReplaceAll(text, tmp, "<TMP>")
	if !strings.Contains(out, "\t") {
		return out
	}
	rows := make([]string, 0, 8)
	for _, line := range strings.Split(out, "\n") {
		parts := strings.Split(line, "\t")
		if len(parts) == 5 {
			parts[3] = "<AGE>"
			line = strings.Join(parts, "\t")
		}
		rows = append(rows, line)
	}
	return strings.Join(rows, "\n")
}
