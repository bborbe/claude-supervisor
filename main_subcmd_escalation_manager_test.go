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

	"github.com/bborbe/claude-supervisor/pkg/escalationmanager"
)

// Parity test for `escalation-manager`, asserted against the fixture captured from
// the Python (`testdata/cmdhelpers/capture_batch26.py`) before deletion.
//
// ⚠️ The fixture is the oracle and is never regenerated from this code.
//
// Each case records the whole input tree and the env pointing at it, so the replay
// rebuilds exactly what the Python read instead of re-deriving each case's setup
// from its name.

type escalationManagerCase struct {
	Name   string            `json:"name"`
	Argv   []string          `json:"argv"`
	Env    map[string]string `json:"env"`
	Files  map[string]string `json:"files"`
	Stdout string            `json:"stdout"`
	Stderr string            `json:"stderr"`
	Exit   int               `json:"exit"`
}

// escalationArgparseBlock matches Python's usage block, a runtime artifact rather than
// a contract: the program name and the wrapped option list differ by interpreter
// version.
var escalationArgparseBlock = regexp.MustCompile(`(?s)^usage:.*?error:.*\n`)

func loadEscalationManagerCases() []escalationManagerCase {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "escalation_manager.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var payload struct {
		Cases []escalationManagerCase `json:"cases"`
	}
	gomega.Expect(json.Unmarshal(body, &payload)).To(gomega.Succeed())
	gomega.Expect(payload.Cases).NotTo(gomega.BeEmpty())
	return payload.Cases
}

func runEscalationManagerCase(test escalationManagerCase, envKeys []string) {
	dir := ginkgo.GinkgoT().TempDir()
	for rel, content := range test.Files {
		path := filepath.Join(dir, rel)
		gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o700)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(path, []byte(content), 0o600)).To(gomega.Succeed())
	}

	// No Python interpreter is available to the run: PATH holds only shims whose
	// `python3` exits 127, so a port that shelled out to `scripts/escalation-manager.py`
	// could not pass parity.
	bin := filepath.Join(dir, "no-python-bin")
	gomega.Expect(os.MkdirAll(bin, 0o700)).To(gomega.Succeed())
	for _, name := range []string{"python", "python3"} {
		gomega.Expect(os.WriteFile(filepath.Join(bin, name),
			[]byte("#!/bin/sh\nexit 127\n"), 0o700)).To(gomega.Succeed())
	}

	saved := map[string]*string{}
	for _, key := range envKeys {
		if value, ok := os.LookupEnv(key); ok {
			copied := value
			saved[key] = &copied
		} else {
			saved[key] = nil
		}
		gomega.Expect(os.Unsetenv(key)).To(gomega.Succeed())
	}
	defer func() {
		for key, value := range saved {
			if value == nil {
				_ = os.Unsetenv(key)
			} else {
				_ = os.Setenv(key, *value)
			}
		}
	}()
	for key, value := range test.Env {
		gomega.Expect(os.Setenv(key, strings.ReplaceAll(value, "<ROOT>", dir))).
			To(gomega.Succeed())
	}
	gomega.Expect(os.Setenv("PATH", bin)).To(gomega.Succeed())

	var stdout, stderr bytes.Buffer
	exit := escalationmanager.Run(test.Argv, &stdout, &stderr)

	gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")
	gomega.Expect(stdout.String()).To(gomega.Equal(test.Stdout), test.Name+": stdout")

	scrub := func(text string) string {
		text = strings.ReplaceAll(text, dir, "<ROOT>")
		return escalationArgparseBlock.ReplaceAllString(text, "<ARGPARSE>")
	}
	gomega.Expect(scrub(stderr.String())).To(gomega.Equal(scrub(test.Stderr)),
		test.Name+": stderr")
}

var _ = ginkgo.Describe("escalation-manager parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		envKeys := []string{
			"HOME", "SESSIONS_DIR", "SUPERVISOR_SESSIONS_DIR", "PROJECTS_DIR", "OBSIDIAN_DIR",
			"MANAGER_LIVENESS_STATE_DIR", "CLAUDE_WRAPPER_BIN", "TZ", "PATH",
		}
		for _, test := range loadEscalationManagerCases() {
			runEscalationManagerCase(test, envKeys)
		}
	})

	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("escalation-manager"))
	})
})
