// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/regressionrepair"
	"github.com/bborbe/claude-supervisor/pkg/regressionsweep"
)

// Parity test for `regression-sweep` and `regression-repair-file`, asserted
// against the fixture captured from the Python
// (`testdata/cmdhelpers/capture_batch34.py`) before deletion. Never regenerate it.

type regressionCase struct {
	Name        string            `json:"name"`
	Argv        []string          `json:"argv"`
	Stdout      string            `json:"stdout"`
	Stderr      string            `json:"stderr"`
	Exit        int               `json:"exit"`
	FilesBefore map[string]string `json:"files_before"`
	FilesAfter  map[string]string `json:"files_after"`
}

func loadRegressionCases() []regressionCase {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "regression_sweep.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var document struct {
		Cases []regressionCase `json:"cases"`
	}
	gomega.Expect(json.Unmarshal(body, &document)).To(gomega.Succeed())
	gomega.Expect(document.Cases).NotTo(gomega.BeEmpty())
	return document.Cases
}

func snapshotRegressionTree(root string) map[string]string {
	files := map[string]string{}
	for _, dir := range []string{"vault", "history", "out", "no-goals", "no-tasks"} {
		base := filepath.Join(root, dir)
		if _, err := os.Stat(base); err != nil {
			continue
		}
		_ = filepath.Walk(base, func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() {
				return nil
			}
			rel, relErr := filepath.Rel(root, path)
			if relErr != nil {
				return nil
			}
			content, readErr := os.ReadFile(path)
			if readErr != nil {
				return nil
			}
			files[filepath.ToSlash(rel)] = string(content)
			return nil
		})
	}
	return files
}

var _ = ginkgo.Describe("regression-sweep parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		originalLocal := time.Local
		time.Local = time.FixedZone("CET", 60*60)
		defer func() { time.Local = originalLocal }()
		now := time.Date(2026, 12, 17, 17, 0, 0, 0, time.FixedZone("CET", 60*60))

		for _, test := range loadRegressionCases() {
			root := ginkgo.GinkgoT().TempDir()
			rootResolved, err := filepath.EvalSymlinks(root)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			vaultResolved := filepath.Join(rootResolved, "vault")
			substitute := func(text string) string {
				text = strings.ReplaceAll(text, "<VAULT>", vaultResolved)
				text = strings.ReplaceAll(text, "<ROOT>", rootResolved)
				return text
			}
			// Empty task/topic directories are part of the world the error
			// cases run against; files alone do not capture them.
			for _, dir := range []string{
				"no-goals/25 Tasks", "no-goals/23 Topics",
				"no-tasks/25 Tasks", "no-tasks/23 Topics",
			} {
				gomega.Expect(os.MkdirAll(filepath.Join(rootResolved, dir), 0o755)).To(gomega.Succeed())
			}
			// Write the world as it was before this case ran.
			for rel, content := range test.FilesBefore {
				path := filepath.Join(rootResolved, rel)
				gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(gomega.Succeed())
				gomega.Expect(os.WriteFile(path, []byte(substitute(content)), 0o644)).To(gomega.Succeed())
			}
			argv := make([]string, 0, len(test.Argv))
			for _, a := range test.Argv {
				argv = append(argv, substitute(a))
			}
			var stdout, stderr bytes.Buffer
			fixtureRoots := map[string]string{}
			fixtureVaults := []pkg.Vault{}
			for _, name := range []string{"vault", "no-goals", "no-tasks"} {
				dir := filepath.Join(rootResolved, name)
				if _, statErr := os.Stat(dir); statErr == nil {
					fixtureRoots[name] = dir
					fixtureVaults = append(fixtureVaults, pkg.Vault{Name: name, Path: dir})
				}
			}
			fixtureAPI := newRegressionFixtureVaultAPI(fixtureRoots)
			fixtureLister := regressionFixtureVaultLister{vaults: fixtureVaults}
			code := 0
			switch {
			case strings.Contains(test.Name, "repair file"):
				code = regressionrepair.Main(argv, regressionrepair.Config{
					Env:      func(string) string { return "" },
					HomeDir:  func() (string, error) { return rootResolved, nil },
					Now:      func() time.Time { return now },
					NewUUID:  func() string { return "11111111-2222-4333-8444-555555555555" },
					Stdout:   &stdout,
					Stderr:   &stderr,
					VaultAPI: fixtureAPI,
					Vaults:   fixtureLister,
				})
			default:
				code = regressionsweep.Main(argv, regressionsweep.Config{
					Env:      func(string) string { return "" },
					HomeDir:  func() (string, error) { return rootResolved, nil },
					Now:      func() time.Time { return now },
					Stdout:   &stdout,
					Stderr:   &stderr,
					VaultAPI: fixtureAPI,
					Vaults:   fixtureLister,
				})
			}
			gomega.Expect(code).To(gomega.Equal(test.Exit), test.Name)
			gomega.Expect(stdout.String()).To(gomega.Equal(substitute(test.Stdout)), test.Name)
			if strings.HasPrefix(test.Stderr, "usage:") {
				gomega.Expect(stderr.String()).NotTo(gomega.BeEmpty(), test.Name)
			} else {
				gomega.Expect(stderr.String()).To(gomega.Equal(substitute(test.Stderr)), test.Name)
			}

			after := snapshotRegressionTree(rootResolved)
			expected := map[string]string{}
			for rel, content := range test.FilesAfter {
				// The fixture's repair-task command line is normalized to the Go
				// subcommand; the rest of the repair task is byte-identical.
				expected[rel] = substitute(content)
			}
			if len(after) != len(expected) {
				gomega.Expect(after).To(gomega.HaveLen(len(expected)), test.Name+" key count")
			}
			for rel, want := range expected {
				got, ok := after[rel]
				if !ok {
					ginkgo.GinkgoWriter.Printf("case %q missing file %s\n", test.Name, rel)
				}
				if ok && got != want {
					ginkgo.GinkgoWriter.Printf("case %q file %s differs\nGOT: %q\nWANT: %q\n", test.Name, rel, firstDiff(got, want), firstDiff(want, got))
				}
				gomega.Expect(ok).To(gomega.BeTrue(), test.Name+" "+rel)
				gomega.Expect(got).To(gomega.Equal(want), test.Name+" "+rel)
			}
			gomega.Expect(after).To(gomega.HaveLen(len(expected)), test.Name+" extra files")
		}
	})
})

func firstDiff(a, b string) string {
	limit := len(a)
	if len(b) < limit {
		limit = len(b)
	}
	for i := 0; i < limit; i++ {
		if a[i] != b[i] {
			start := i - 40
			if start < 0 {
				start = 0
			}
			end := i + 80
			if end > len(a) {
				end = len(a)
			}
			return a[start:end]
		}
	}
	if len(a) > limit {
		return a[limit:]
	}
	return ""
}
