// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/sessionscope"
)

// Parity test for `session-scope`, asserted against the fixture captured from the
// Python (`testdata/cmdhelpers/capture_batch32.py`) before any Go edit. Never regenerate it.

type sessionScopeCase struct {
	Name        string            `json:"name"`
	HeldOut     bool              `json:"held_out"`
	Index       int               `json:"index"`
	Argv        []string          `json:"argv"`
	Env         map[string]string `json:"env"`
	Owner       string            `json:"owner"`
	OwnerReason string            `json:"owner_reason"`
	Files       map[string]string `json:"files"`
	Exit        int               `json:"exit"`
	Stdout      string            `json:"stdout"`
	Stderr      string            `json:"stderr"`
}

func loadSessionScopeCases() []sessionScopeCase {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "session_scope.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []sessionScopeCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

func canonicalScopeJSON(text string) string {
	var payload map[string]any
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		return text
	}
	if sessions, ok := payload["sessions"].(map[string]any); ok {
		for key, value := range sessions {
			if entries, ok := value.([]any); ok {
				sort.Slice(entries, func(i, j int) bool {
					left, _ := json.Marshal(entries[i])
					right, _ := json.Marshal(entries[j])
					return string(left) < string(right)
				})
				sessions[key] = entries
			}
		}
	}
	canonical, err := json.Marshal(payload)
	if err != nil {
		return text
	}
	return string(canonical)
}

func scrubSessionScope(text string) string {
	text = strings.ReplaceAll(text, "session-scope.py", "session-scope")
	if strings.HasPrefix(text, "usage:") {
		if idx := strings.Index(text, ": error:"); idx >= 0 {
			text = "<USAGE>" + text[idx:]
		} else {
			text = "<USAGE>"
		}
	}
	return text
}

var _ = ginkgo.Describe("session-scope parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		heldOut := 0
		for _, test := range loadSessionScopeCases() {
			if test.HeldOut {
				heldOut++
				continue
			}
			root := ginkgo.GinkgoT().TempDir()
			realRoot, err := filepath.EvalSymlinks(root)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			for rel, content := range test.Files {
				path := filepath.Join(root, rel)
				gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(gomega.Succeed())
				gomega.Expect(os.WriteFile(path, []byte(strings.ReplaceAll(content, "<ROOT>", root)), 0o644)).To(gomega.Succeed())
			}
			saved := map[string]string{}
			keys := []string{"SUPERVISOR_WORKER_MANAGER_DIR", "WORKER_MANAGER_STATE_DIR", "SUPERVISOR_VAULTS_ROOT", "PATH"}
			for _, key := range keys {
				saved[key] = os.Getenv(key)
				gomega.Expect(os.Unsetenv(key)).To(gomega.Succeed())
			}
			for key, value := range test.Env {
				gomega.Expect(os.Setenv(key, strings.ReplaceAll(value, "<ROOT>", root))).To(gomega.Succeed())
			}
			argv := make([]string, 0, len(test.Argv))
			for _, argument := range test.Argv {
				argv = append(argv, strings.ReplaceAll(argument, "<ROOT>", root))
			}
			verdict := pkg.OwnershipOwner
			if test.Owner == "not-owner" {
				verdict = pkg.OwnershipNotOwner
			}
			ownership := &pkg.Ownership{
				Verdict: verdict, Reason: test.OwnerReason, Session: "LIVE", Loop: "OK",
			}
			var stdout, stderr bytes.Buffer
			vaultRoot := filepath.Join(root, "vault")
			exit := sessionscope.Run(argv, sessionscope.Options{
				Ownership:   ownership,
				VaultAPI:    newRegressionFixtureVaultAPI(map[string]string{"vault": vaultRoot}),
				VaultLister: regressionFixtureVaultLister{vaults: []pkg.Vault{{Name: "vault", Path: vaultRoot}}},
			}, &stdout, &stderr)
			for _, key := range keys {
				if value := saved[key]; value == "" {
					gomega.Expect(os.Unsetenv(key)).To(gomega.Succeed())
				} else {
					gomega.Expect(os.Setenv(key, value)).To(gomega.Succeed())
				}
			}
			normalize := func(text string) string {
				text = strings.ReplaceAll(text, realRoot, "<ROOT>")
				return strings.ReplaceAll(text, root, "<ROOT>")
			}
			gotStdout, wantStdout := normalize(stdout.String()), test.Stdout
			if strings.HasPrefix(wantStdout, "{") {
				gotStdout, wantStdout = canonicalScopeJSON(gotStdout), canonicalScopeJSON(wantStdout)
			}
			gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")
			gomega.Expect(gotStdout).To(gomega.Equal(wantStdout), test.Name+": stdout")
			gomega.Expect(scrubSessionScope(normalize(stderr.String()))).
				To(gomega.Equal(scrubSessionScope(test.Stderr)), test.Name+": stderr")
		}
		gomega.Expect(heldOut).To(gomega.Equal(1), "exactly one held-out case")
	})

	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("session-scope"))
	})
})
