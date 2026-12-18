// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/progresswindow"
)

// progressWindowVaultRows serves the fixture vaults' task pages as the vault-api
// task projection, so the anchor-goals lookup reads rows instead of disk.
func progressWindowVaultRows(root string) []map[string]any {
	rows := []map[string]any{}
	repos, _ := os.ReadDir(root)
	for _, repo := range repos {
		if !repo.IsDir() {
			continue
		}
		repoPath := filepath.Join(root, repo.Name())
		for _, sub := range []string{"25 Tasks", "24 Tasks", "tasks"} {
			entries, err := os.ReadDir(filepath.Join(repoPath, sub))
			if err != nil {
				continue
			}
			for _, entry := range entries {
				if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
					continue
				}
				raw, err := os.ReadFile(filepath.Join(repoPath, sub, entry.Name()))
				if err != nil {
					continue
				}
				rows = append(rows, map[string]any{
					"vault": repo.Name(),
					"path":  sub + "/" + entry.Name(),
					"title": strings.TrimSuffix(entry.Name(), ".md"),
					"goals": progressWindowFixtureGoals(string(raw)),
				})
			}
		}
	}
	return rows
}

// fixtureGoals reads a fixture page's `goals:` wikilinks.
func progressWindowFixtureGoals(text string) []string {
	goals := []string{}
	if !strings.HasPrefix(text, "---") {
		return goals
	}
	end := strings.Index(text[3:], "\n---")
	if end < 0 {
		return goals
	}
	inGoals := false
	for _, line := range strings.Split(text[3:3+end], "\n") {
		if strings.HasPrefix(line, "goals:") {
			inGoals = true
			continue
		}
		if !inGoals {
			continue
		}
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") || strings.HasPrefix(line, "-") {
			if idx := strings.Index(line, "[["); idx >= 0 {
				rest := line[idx:]
				if closeIdx := strings.Index(rest, "]]"); closeIdx > 0 {
					goals = append(goals, rest[:closeIdx+2])
				}
			}
			continue
		}
		inGoals = false
	}
	return goals
}

// Parity test for `progress-window`, asserted against the fixture captured from the
// Python (`testdata/cmdhelpers/capture_batch31.py`) before deletion. Never regenerate it.

type progressWindowCommit struct {
	Message string            `json:"message"`
	When    string            `json:"when"`
	Files   map[string]string `json:"files"`
}

type progressWindowCase struct {
	Name       string                            `json:"name"`
	HeldOut    bool                              `json:"held_out"`
	Argv       []string                          `json:"argv"`
	Env        map[string]string                 `json:"env"`
	Stub       string                            `json:"stub"`
	Repos      map[string][]progressWindowCommit `json:"repos"`
	Transcript []map[string]any                  `json:"transcript"`
	Registry   map[string]any                    `json:"registry"`
	Coverage   *string                           `json:"coverage"`
	Stdout     string                            `json:"stdout"`
	Stderr     string                            `json:"stderr"`
	Exit       int                               `json:"exit"`
}

func scrubProgressWindow(text string) string {
	text = strings.ReplaceAll(text, "progress-window.py", "progress-window")
	text = strings.ReplaceAll(text, "claude-wrapper progress-window", "progress-window")
	if strings.HasPrefix(text, "usage:") {
		if idx := strings.Index(text, ": error:"); idx >= 0 {
			text = "<USAGE>" + text[idx:]
		} else {
			text = "<USAGE>"
		}
	}
	return text
}

func gitInRepo(repo string, when string, args ...string) string {
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = repo
	env := append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	if when != "" {
		parsed, err := time.Parse(time.RFC3339, when)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		stamp := parsed.UTC().Format("2006-01-02 15:04:05 +0000")
		env = append(env, "GIT_AUTHOR_DATE="+stamp, "GIT_COMMITTER_DATE="+stamp)
	}
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	gomega.Expect(err).NotTo(gomega.HaveOccurred(), string(out))
	return strings.TrimSpace(string(out))
}

func marshalNoEscape(value any) []byte {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	gomega.Expect(encoder.Encode(value)).To(gomega.Succeed())
	return bytes.TrimRight(buf.Bytes(), "\n")
}

func loadProgressWindowCases() []progressWindowCase {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "progress_window.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []progressWindowCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

var _ = ginkgo.Describe("progress-window parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		// The fixture's ⏱ Window HH:MM lines were captured in CEST (UTC+2); pin the
		// local zone so CI's UTC runner renders the same local times.
		originalLocal := time.Local
		time.Local = time.FixedZone("CEST", 2*60*60)
		defer func() { time.Local = originalLocal }()
		heldOut := 0
		originalVaultAPI, hadVaultAPI := os.LookupEnv("VAULT_API_URL")
		defer func() {
			if hadVaultAPI {
				_ = os.Setenv("VAULT_API_URL", originalVaultAPI)
			} else {
				_ = os.Unsetenv("VAULT_API_URL")
			}
		}()
		for _, test := range loadProgressWindowCases() {
			if test.HeldOut {
				heldOut++
				continue
			}
			root := ginkgo.GinkgoT().TempDir()
			realRoot, err := filepath.EvalSymlinks(root)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			tickSHA := ""
			for repoName, commits := range test.Repos {
				if len(commits) == 0 {
					continue
				}
				repo := filepath.Join(root, repoName)
				gomega.Expect(os.MkdirAll(repo, 0o755)).To(gomega.Succeed())
				gitInRepo(repo, "", "init", "-q", "-b", "master")
				for _, commit := range commits {
					for rel, content := range commit.Files {
						path := filepath.Join(repo, rel)
						gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(gomega.Succeed())
						content = strings.ReplaceAll(content, "<ROOT>", root)
						gomega.Expect(os.WriteFile(path, []byte(content), 0o644)).To(gomega.Succeed())
						gitInRepo(repo, "", "add", "--", rel)
					}
					gitInRepo(repo, commit.When, "commit", "-q", "--allow-empty", "-m", commit.Message)
					if repoName == "vault" {
						tickSHA = gitInRepo(repo, "", "rev-parse", "HEAD")
					}
				}
			}
			substitute := func(text string) string {
				text = strings.ReplaceAll(text, "<ROOT>", root)
				return strings.ReplaceAll(text, "<TICK_SHA>", tickSHA)
			}
			if len(test.Transcript) > 0 {
				var lines []string
				for _, record := range test.Transcript {
					lines = append(lines, substitute(string(marshalNoEscape(record))))
				}
				dir := filepath.Join(root, "projects", "proj")
				gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
				gomega.Expect(os.WriteFile(filepath.Join(dir, "11111111-2222-3333-4444-555555555555.jsonl"),
					[]byte(strings.Join(lines, "\n")+"\n"), 0o644)).To(gomega.Succeed())
			}
			if test.Registry != nil {
				dir := filepath.Join(root, "sessions")
				gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
				gomega.Expect(os.WriteFile(filepath.Join(dir, "4242.json"),
					[]byte(substitute(string(marshalNoEscape(test.Registry)))), 0o644)).To(gomega.Succeed())
			}
			if test.Coverage != nil {
				gomega.Expect(os.WriteFile(filepath.Join(root, "coverage.txt"), []byte(*test.Coverage), 0o644)).To(gomega.Succeed())
			}
			if test.Stub != "" {
				cli := filepath.Join(root, "claude-wrapper")
				gomega.Expect(os.WriteFile(cli, []byte("#!/bin/sh\n"+test.Stub), 0o755)).To(gomega.Succeed())
			}
			for _, key := range []string{"SUPERVISOR_PROJECTS_DIR", "SUPERVISOR_SESSIONS_DIR", "SUPERVISOR_STATE_DIR", "OBSIDIAN_ROOT", "CLAUDE_WRAPPER_BIN", "ATTENTION_STATE_DIR", "VAULT_API_URL"} {
				gomega.Expect(os.Unsetenv(key)).To(gomega.Succeed())
			}
			for key, value := range test.Env {
				gomega.Expect(os.Setenv(key, substitute(value))).To(gomega.Succeed())
			}
			vaultAPI := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
				writer.Header().Set("Content-Type", "application/json")
				rows := progressWindowVaultRows(root)
				_ = json.NewEncoder(writer).Encode(map[string]any{"items": rows, "total": len(rows)})
			}))
			defer vaultAPI.Close()
			gomega.Expect(os.Setenv("VAULT_API_URL", vaultAPI.URL+"/api/v1")).To(gomega.Succeed())
			argv := make([]string, 0, len(test.Argv))
			for _, argument := range test.Argv {
				argv = append(argv, substitute(argument))
			}
			var stdout, stderr bytes.Buffer
			exit := progresswindow.Run(argv, &stdout, &stderr)

			normalize := func(text string) string {
				text = strings.ReplaceAll(text, realRoot, "<ROOT>")
				return strings.ReplaceAll(text, root, "<ROOT>")
			}
			gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")
			gomega.Expect(normalize(stdout.String())).To(gomega.Equal(test.Stdout), test.Name+": stdout")
			gomega.Expect(scrubProgressWindow(normalize(stderr.String()))).
				To(gomega.Equal(scrubProgressWindow(test.Stderr)), test.Name+": stderr")
		}
		gomega.Expect(heldOut).To(gomega.Equal(1), "exactly one held-out case")
	})

	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("progress-window"))
	})
})
