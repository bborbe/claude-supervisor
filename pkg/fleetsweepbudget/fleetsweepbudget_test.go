// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetsweepbudget_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetsweepbudget"
)

// fixtureCase is one row of `testdata/fleetsweepbudget/fixtures.json`, captured
// from the former fleet-sweep-budget script by `testdata/fleetsweepbudget/capture.py`
// before the port.
type fixtureCase struct {
	Name          string          `json:"name"`
	Argv          []string        `json:"argv"`
	Receipt       json.RawMessage `json:"receipt"`
	Cadence       *int            `json:"cadence"`
	LivenessFiles []struct {
		Name string `json:"name"`
		Body string `json:"body"`
	} `json:"liveness_files"`
	Slug    string `json:"slug"`
	Wrapper struct {
		Stdout string `json:"stdout"`
		Stderr string `json:"stderr"`
		Exit   int    `json:"exit"`
	} `json:"wrapper"`
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
	Exit   int    `json:"exit"`
}

const fakeWrapper = `#!/bin/sh
printf '%s' "$FAKE_WRAPPER_OUT"
printf '%s' "$FAKE_WRAPPER_ERR" >&2
exit "${FAKE_WRAPPER_EXIT:-0}"
`

var _ = ginkgo.Describe("fleet-sweep-budget parity", func() {
	var cases []fixtureCase

	ginkgo.BeforeEach(func() {
		body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "fleetsweepbudget", "fixtures.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		cases = nil
		gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
		gomega.Expect(cases).NotTo(gomega.BeEmpty())
	})

	ginkgo.It("replays every captured Python case byte-identically", func() {
		for _, testCase := range cases {
			runFixtureCase(testCase)
		}
	})

	ginkgo.It("keeps the default share constant at the captured value", func() {
		gomega.Expect(fleetsweepbudget.DefaultSweepSharePercent).To(gomega.Equal(60))
	})
})

// runFixtureCase rebuilds the case's filesystem and env, runs the Go port and
// asserts stdout, stderr and exit code byte-identically.
func runFixtureCase(testCase fixtureCase) {
	dir := ginkgo.GinkgoT().TempDir()
	state := filepath.Join(dir, "state")
	liveness := filepath.Join(dir, "liveness")
	gomega.Expect(os.MkdirAll(state, 0o750)).To(gomega.Succeed())
	gomega.Expect(os.MkdirAll(liveness, 0o750)).To(gomega.Succeed())
	if len(testCase.Receipt) > 0 && string(testCase.Receipt) != "null" {
		gomega.Expect(os.WriteFile(
			filepath.Join(state, testCase.Slug+".json"), testCase.Receipt, 0o600)).
			To(gomega.Succeed())
	}
	if testCase.Cadence != nil {
		body, err := json.Marshal(*testCase.Cadence)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(
			filepath.Join(liveness, testCase.Slug+".cadence"),
			append(body, '\n'), 0o600)).To(gomega.Succeed())
	}
	for _, item := range testCase.LivenessFiles {
		gomega.Expect(os.WriteFile(
			filepath.Join(liveness, item.Name), []byte(item.Body), 0o600)).To(gomega.Succeed())
	}
	wrapper := filepath.Join(dir, "fake-claude-wrapper")
	gomega.Expect(os.WriteFile(wrapper, []byte(fakeWrapper), 0o700)).To(gomega.Succeed())

	ginkgo.GinkgoT().Setenv("MANAGER_RECEIPT_STATE_DIR", state)
	ginkgo.GinkgoT().Setenv("MANAGER_LIVENESS_STATE_DIR", liveness)
	ginkgo.GinkgoT().Setenv("CLAUDE_WRAPPER_BIN", wrapper)
	ginkgo.GinkgoT().Setenv("FAKE_WRAPPER_OUT", testCase.Wrapper.Stdout)
	ginkgo.GinkgoT().Setenv("FAKE_WRAPPER_ERR", testCase.Wrapper.Stderr)
	ginkgo.GinkgoT().Setenv("FAKE_WRAPPER_EXIT", jsonNumber(testCase.Wrapper.Exit))

	var stdout, stderr bytes.Buffer
	code := fleetsweepbudget.Run(testCase.Argv, &stdout, &stderr)
	gomega.Expect(code).To(gomega.Equal(testCase.Exit), "case %s stderr=%q", testCase.Name, stderr.String())
	gomega.Expect(stdout.String()).To(gomega.Equal(testCase.Stdout), "case %s stdout", testCase.Name)
	gomega.Expect(stderr.String()).To(gomega.Equal(testCase.Stderr), "case %s stderr", testCase.Name)
}

// jsonNumber renders an int as the decimal string the fake wrapper's env carries.
func jsonNumber(value int) string {
	body, err := json.Marshal(value)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return string(body)
}

// TestFleetSweepBudget is the ginkgo entry point.
func TestFleetSweepBudget(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Fleet Sweep Budget Suite")
}
