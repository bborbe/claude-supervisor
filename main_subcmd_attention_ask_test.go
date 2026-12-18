// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// attentionAskCase is one row of `testdata/attentionaskpost/inputs/fixtures.json`.
type attentionAskCase struct {
	Name   string            `json:"name"`
	Argv   []string          `json:"argv"`
	Env    map[string]string `json:"env"`
	Stdout string            `json:"stdout"`
	Stderr string            `json:"stderr"`
	Exit   int               `json:"exit"`
}

// attentionAskExitCodeOnlyCases are the argument-parser rows. Go's `flag` package
// cannot reproduce Python argparse's usage text, so parity here is the exit code alone.
var attentionAskExitCodeOnlyCases = map[string]bool{
	"no-args":              true,
	"missing-payload":      true,
	"mechanism-permission": true,
}

// attentionAskSliceTwoCases are captured here but owned by a later slice:
// `no-producer-no-session` is emitted by `_producer_or_refuse` (slice 2).
var attentionAskSliceTwoCases = map[string]bool{
	"no-producer-no-session": true,
}

func loadAttentionAskCases() []attentionAskCase {
	body, err := os.ReadFile(filepath.Join("testdata", "attentionaskpost", "inputs", "fixtures.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []attentionAskCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

// captureAttentionAsk runs fn with both streams redirected and returns what each
// printed together with its exit code.
func captureAttentionAsk(fn func() int) (string, string, int) {
	outRead, outWrite, err := os.Pipe()
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	errRead, errWrite, err := os.Pipe()
	gomega.Expect(err).NotTo(gomega.HaveOccurred())

	originalOut, originalErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = outWrite, errWrite

	// One reader per pipe: a single goroutine reading them in sequence deadlocks once
	// the stream it is not reading fills its buffer.
	var stdout, stderr strings.Builder
	outDone := make(chan struct{})
	errDone := make(chan struct{})
	go func() {
		body, _ := io.ReadAll(outRead)
		stdout.Write(body)
		close(outDone)
	}()
	go func() {
		body, _ := io.ReadAll(errRead)
		stderr.Write(body)
		close(errDone)
	}()

	code := fn()

	os.Stdout, os.Stderr = originalOut, originalErr
	gomega.Expect(outWrite.Close()).To(gomega.Succeed())
	gomega.Expect(errWrite.Close()).To(gomega.Succeed())
	<-outDone
	<-errDone
	return stdout.String(), stderr.String(), code
}

var _ = ginkgo.Describe("attention-ask subcommand", func() {
	ginkgo.It("is registered", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("attention-ask"))
	})

	// The registry boundary: a rename here would orphan the subcommand silently.
	// ⚠️ `dispatchSubcommand` indexes argv[1] of the FULL argv (argv[0] is the binary).
	ginkgo.It("dispatches through dispatchSubcommand", func() {
		code, handled := dispatchSubcommand([]string{"claude-wrapper", "attention-ask", "post"})
		gomega.Expect(handled).To(gomega.BeTrue())
		gomega.Expect(code).To(gomega.Equal(attentionAskPostExitRefused))
	})

	ginkgo.It("replays every captured slice-1 case", func() {
		cases := loadAttentionAskCases()
		replayed := 0
		for _, test := range cases {
			if attentionAskSliceTwoCases[test.Name] {
				continue
			}
			// Apply the case's own environment: `ttl-env-unparseable` only refuses
			// because the variable is set.
			for key, value := range test.Env {
				gomega.Expect(os.Setenv(key, value)).To(gomega.Succeed())
			}
			stdout, stderr, code := captureAttentionAsk(func() int {
				return runAttentionAsk(test.Argv)
			})
			for key := range test.Env {
				gomega.Expect(os.Unsetenv(key)).To(gomega.Succeed())
			}
			gomega.Expect(code).To(gomega.Equal(test.Exit),
				"case %q: exit code", test.Name)
			if attentionAskExitCodeOnlyCases[test.Name] {
				continue
			}
			gomega.Expect(stdout).To(gomega.Equal(test.Stdout),
				"case %q: stdout", test.Name)
			gomega.Expect(stderr).To(gomega.Equal(test.Stderr),
				"case %q: stderr", test.Name)
			replayed++
		}
		// Five script-level refusals must actually have been compared, not skipped:
		// nine captured cases, minus the three argument-parser rows and the one
		// slice-2 row.
		gomega.Expect(replayed).To(gomega.Equal(5))
	})

	ginkgo.It("dispatches the poll verb in-process and refuses a non-store id with exit 2", func() {
		stdout, _, code := captureAttentionAsk(func() int {
			return runAttentionAsk([]string{"poll", "abc123"})
		})
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(stdout).To(gomega.ContainSubstring("REFUSED: 'abc123' is not a store item id"))
	})
})
