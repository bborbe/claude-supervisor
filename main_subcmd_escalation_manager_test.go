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

	vaultAPI := serveEscalationManagerVaultAPI(filepath.Join(dir, "obsidian"))
	originalVaultAPI, hadVaultAPI := os.LookupEnv("VAULT_API_URL")
	gomega.Expect(os.Setenv("VAULT_API_URL", vaultAPI.URL+"/api/v1")).To(gomega.Succeed())
	defer func() {
		vaultAPI.Close()
		if hadVaultAPI {
			_ = os.Setenv("VAULT_API_URL", originalVaultAPI)
		} else {
			_ = os.Unsetenv("VAULT_API_URL")
		}
	}()

	var stdout, stderr bytes.Buffer
	exit := escalationmanager.Run(test.Argv, &stdout, &stderr)

	gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")
	gomega.Expect(stdout.String()).To(gomega.Equal(test.Stdout), test.Name+": stdout")

	// The only difference between the Python's stderr and the Go's is the program
	// name: argparse printed `escalation-manager.py`, the subcommand is
	// `escalation-manager`. The usage line and the error text are compared verbatim.
	scrub := func(text string) string {
		text = strings.ReplaceAll(text, dir, "<ROOT>")
		return strings.ReplaceAll(text, "escalation-manager.py", "escalation-manager")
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

// escalationManagerVaultAPI is the vault-api the fixture's vaults are served
// from: the fixture writes pages to disk, and the row reads go through this stub.
type escalationManagerVaultAPI struct {
	vaults  []map[string]any
	rows    map[string][]map[string]any
	members map[string][]string
}

func serveEscalationManagerVaultAPI(obsidianDir string) *httptest.Server {
	data := escalationManagerVaultAPI{
		rows:    map[string][]map[string]any{},
		members: map[string][]string{},
	}
	vaultDirs, _ := os.ReadDir(obsidianDir)
	for _, vaultDir := range vaultDirs {
		if !vaultDir.IsDir() {
			continue
		}
		vaultName := vaultDir.Name()
		vaultPath := filepath.Join(obsidianDir, vaultName)
		data.vaults = append(data.vaults, map[string]any{"name": vaultName, "path": vaultPath})
		for _, spec := range []struct{ dir, kind string }{
			{"23 Topics", "topic"}, {"24 Goals", "goal"}, {"25 Tasks", "task"},
		} {
			entries, err := os.ReadDir(filepath.Join(vaultPath, spec.dir))
			if err != nil {
				continue
			}
			for _, entry := range entries {
				if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
					continue
				}
				raw, readErr := os.ReadFile(filepath.Join(vaultPath, spec.dir, entry.Name()))
				if readErr != nil {
					continue
				}
				title := strings.TrimSuffix(entry.Name(), ".md")
				row := map[string]any{
					"id": title, "vault": vaultName, "title": title,
					"path": spec.dir + "/" + entry.Name(),
				}
				text := string(raw)
				switch spec.kind {
				case "task":
					row["goals"] = fixtureEscalationListField(text, "goals")
					if managed := fixtureEscalationFirstField(text, "managed_by"); managed != "" {
						row["managed_by"] = managed
					}
				case "topic":
					data.members[title] = fixtureEscalationGoalsSection(text)
				}
				data.rows[spec.kind] = append(data.rows[spec.kind], row)
			}
		}
	}
	return httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		path := request.URL.Path
		switch {
		case strings.HasSuffix(path, "/vaults"):
			_ = json.NewEncoder(writer).Encode(map[string]any{"items": data.vaults})
		case strings.HasSuffix(path, "/topics") || strings.HasSuffix(path, "/goals") ||
			strings.HasSuffix(path, "/tasks"):
			kind := "task"
			switch {
			case strings.HasSuffix(path, "/topics"):
				kind = "topic"
			case strings.HasSuffix(path, "/goals"):
				kind = "goal"
			}
			_ = json.NewEncoder(writer).Encode(map[string]any{"items": data.rows[kind]})
		case strings.HasSuffix(path, "/content"):
			parts := strings.Split(strings.Trim(path, "/"), "/")
			id := ""
			if len(parts) >= 2 {
				id = parts[len(parts)-2]
			}
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"frontmatter": map[string]any{},
				"body":        "",
				"members":     data.members[id],
			})
		default:
			_ = json.NewEncoder(writer).Encode(map[string]any{"items": []any{}})
		}
	}))
}

// fixtureEscalationFirstField reads a scalar frontmatter key or the first entry
// of its one-item list shape.
func fixtureEscalationFirstField(text, key string) string {
	if values := fixtureEscalationListField(text, key); len(values) > 0 {
		return values[0]
	}
	for _, line := range strings.Split(text, "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), key+":"); ok {
			return strings.Trim(strings.TrimSpace(rest), `"'`)
		}
	}
	return ""
}

// fixtureEscalationListField reads a block or inline list frontmatter key.
func fixtureEscalationListField(text, key string) []string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if !strings.HasPrefix(line, key+":") {
			continue
		}
		rest := strings.TrimSpace(strings.TrimPrefix(line, key+":"))
		if rest != "" {
			var out []string
			for _, part := range strings.Split(strings.Trim(rest, "[]"), ",") {
				if item := strings.Trim(strings.TrimSpace(part), `"'`); item != "" {
					out = append(out, item)
				}
			}
			return out
		}
		var out []string
		for _, next := range lines[i+1:] {
			if !strings.HasPrefix(next, " ") && !strings.HasPrefix(next, "\t") {
				break
			}
			item := strings.TrimSpace(next)
			if strings.HasPrefix(item, "- ") {
				out = append(out, strings.Trim(strings.TrimSpace(strings.TrimPrefix(item, "- ")), `"'`))
			}
		}
		return out
	}
	return nil
}

// fixtureEscalationGoalsSection reads a topic page's `## Goals` wikilink members.
func fixtureEscalationGoalsSection(text string) []string {
	var out []string
	inside := false
	re := regexp.MustCompile(`\[\[([^\]|#]+)`)
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "#") {
			inside = strings.TrimSpace(strings.TrimLeft(strings.ToLower(line), "#")) == "goals"
			continue
		}
		if !inside {
			continue
		}
		if match := re.FindStringSubmatch(line); match != nil {
			out = append(out, match[1])
		}
	}
	return out
}
