// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/unarmedgoals"
)

// unarmedFixtureVaultAPI serves the fixture's task files through the vault-api
// task row shape the report reads. It is test code: the fixture pages are
// parsed here, in a _test.go file.
type unarmedFixtureVaultAPI struct {
	tasksDir string
	vault    string
}

type unarmedFixtureVaultLister struct {
	vault pkg.Vault
}

func (l unarmedFixtureVaultLister) List(context.Context) ([]pkg.Vault, error) {
	return []pkg.Vault{l.vault}, nil
}

var (
	unarmedFixtureFenceRe   = regexp.MustCompile(`(?s)\A---\r?\n(.*?)\r?\n---`)
	unarmedFixtureScalarRe  = regexp.MustCompile(`(?m)^([A-Za-z_][A-Za-z0-9_]*):[ \t]*(.*)$`)
	unarmedFixtureItemRe    = regexp.MustCompile(`^[ \t]+-[ \t]+(.*)$`)
	unarmedFixtureSessionRe = regexp.MustCompile(`\bsession_id:\s*(\S+)`)
)

func (f *unarmedFixtureVaultAPI) ListVault(
	_ context.Context, kind, vault string,
) ([]pkg.VaultAPIRow, error) {
	if vault != f.vault || kind != "task" {
		return []pkg.VaultAPIRow{}, nil
	}
	entries, err := os.ReadDir(f.tasksDir)
	if err != nil {
		return []pkg.VaultAPIRow{}, nil
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".md") {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	rows := []pkg.VaultAPIRow{}
	for _, name := range names {
		raw, readErr := os.ReadFile(filepath.Join(f.tasksDir, name))
		if readErr != nil {
			continue
		}
		block := unarmedFixtureBlock(string(raw))
		stem := strings.TrimSuffix(name, ".md")
		rows = append(rows, pkg.VaultAPIRow{
			ID:              stem,
			Title:           stem,
			Path:            "25 Tasks/" + name,
			Vault:           vault,
			Status:          unarmedFixtureScalar(block, "status"),
			SessionID:       unarmedFixtureScalar(block, "claude_session_id"),
			MetricsSessions: unarmedFixtureSessionIDs(block),
			Goals:           unarmedFixtureList(block, "goals"),
			Topics:          unarmedFixtureList(block, "topics"),
		})
	}
	return rows, nil
}

func unarmedFixtureBlock(text string) string {
	match := unarmedFixtureFenceRe.FindStringSubmatch(text)
	if match == nil {
		return ""
	}
	return match[1]
}

func unarmedFixtureScalar(block, key string) string {
	for _, match := range unarmedFixtureScalarRe.FindAllStringSubmatch(block, -1) {
		if match[1] != key {
			continue
		}
		value := strings.TrimSpace(match[2])
		value = strings.Trim(value, `"`)
		value = strings.Trim(value, `'`)
		return value
	}
	return ""
}

func unarmedFixtureList(block, key string) []string {
	out := []string{}
	collecting := false
	for line := range strings.SplitSeq(block, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") {
			collecting = strings.HasPrefix(line, key+":")
			continue
		}
		if !collecting {
			continue
		}
		if match := unarmedFixtureItemRe.FindStringSubmatch(line); match != nil {
			value := strings.Trim(strings.TrimSpace(match[1]), `'"`)
			out = append(out, value)
		}
	}
	return out
}

func unarmedFixtureSessionIDs(block string) []string {
	out := []string{}
	inBlock := false
	for line := range strings.SplitSeq(block, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line != "" && line[0] != ' ' && line[0] != '\t' {
			before, _, _ := strings.Cut(line, ":")
			inBlock = strings.TrimSpace(before) == "metrics_sessions"
			continue
		}
		if !inBlock {
			continue
		}
		if match := unarmedFixtureSessionRe.FindStringSubmatch(line); match != nil {
			value := strings.Trim(strings.TrimSpace(match[1]), `'"`)
			if value != "" {
				out = append(out, value)
			}
		}
	}
	return out
}

// Parity test for `unarmed-goals`, asserted against the fixture captured from the Python
// (`testdata/cmdhelpers/capture_batch15.py`) before it was deleted.
//
// ⚠️ The fixture is the oracle and is never regenerated from this code — that would make
// the comparison self-referential.
//
// The fixture records the INPUTS as well as the run: the task files it was built from, the
// live records the oracle returned, and the verdict the `manager-liveness` stub gave per
// subject. The test rebuilds the tree and feeds those straight into the dependency seams, so
// it never execs a Python script and never reads a registry of its own.

// unarmedCase is one fixture case.
type unarmedCase struct {
	Name            string                    `json:"name"`
	Args            []string                  `json:"args"`
	Tasks           map[string]string         `json:"tasks"`
	RegistryMissing bool                      `json:"registry_missing"`
	Live            []unarmedgoals.LiveRecord `json:"live"`
	State           map[string]string         `json:"state"`
	Stdout          string                    `json:"stdout"`
	Stderr          string                    `json:"stderr"`
	Exit            int                       `json:"exit"`
}

// loadUnarmedCases decodes the fifteenth-batch fixture file.
func loadUnarmedCases() []unarmedCase {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "unarmed_goals.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []unarmedCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

var _ = ginkgo.Describe("unarmed-goals parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		for _, test := range loadUnarmedCases() {
			root := ginkgo.GinkgoT().TempDir()
			tasksDir := filepath.Join(root, "25 Tasks")
			gomega.Expect(os.MkdirAll(tasksDir, 0o700)).To(gomega.Succeed())
			for name, body := range test.Tasks {
				gomega.Expect(os.WriteFile(filepath.Join(tasksDir, name), []byte(body), 0o600)).
					To(gomega.Succeed())
			}
			args := make([]string, 0, len(test.Args))
			for _, arg := range test.Args {
				args = append(args, strings.ReplaceAll(arg, "<ROOT>", root))
			}

			deps := unarmedgoals.Deps{
				ReadLive: func(_, _ string) ([]unarmedgoals.LiveRecord, bool) {
					if test.RegistryMissing {
						return nil, false
					}
					return test.Live, true
				},
				State: func(goal, _ string) (string, bool) {
					verdict, ok := test.State[goal]
					return verdict, ok
				},
				VaultAPI: &unarmedFixtureVaultAPI{tasksDir: tasksDir, vault: "fixture-vault"},
				Vaults: unarmedFixtureVaultLister{vault: pkg.Vault{
					Name: "fixture-vault", Path: root,
				}},
			}

			var stdout, stderr bytes.Buffer
			exit := unarmedgoals.Run(context.Background(), args, &stdout, &stderr, deps)

			scrub := func(text string) string {
				return strings.ReplaceAll(text, root, "<ROOT>")
			}
			gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")
			gomega.Expect(scrub(stdout.String())).To(gomega.Equal(test.Stdout), test.Name+": stdout")
			gomega.Expect(scrub(stderr.String())).To(gomega.Equal(test.Stderr), test.Name+": stderr")
		}
	})

	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("unarmed-goals"))
	})
})
