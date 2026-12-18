// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package whoneedsmyhelp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/whoneedsmyhelp"
)

// parityCase is one captured run of the Python script before deletion.
type parityCase struct {
	Name   string            `json:"name"`
	Argv   []string          `json:"argv"`
	Env    map[string]string `json:"env"`
	Files  map[string]string `json:"files"`
	Dirs   []string          `json:"dirs"`
	Mtimes map[string]int    `json:"mtimes"`
	Store  *parityStore      `json:"store"`
	Stdout string            `json:"stdout"`
	Stderr string            `json:"stderr"`
	Exit   int               `json:"exit"`
}

// parityStore is the attention store response a case served.
type parityStore struct {
	Status int    `json:"status"`
	Body   string `json:"body"`
}

// parityFixture is the captured fixture file.
type parityFixture struct {
	SetupFiles map[string]string `json:"setup_files"`
	Cases      []parityCase      `json:"cases"`
}

// parityEnvKeys are every environment key the sweep reads; each is cleared
// before a case so one case cannot leak into the next.
var parityEnvKeys = []string{
	"HOME", "FIXTURE_ROOT", "PATH", "TZ", "LC_ALL", "PYTHONIOENCODING",
	"ATTENTION_POSTED_CLOSER_TTL", "ATTENTION_STORE_URL", "ATTENTION_STORE_TIMEOUT",
	"FIXTURE_WEZTERM_FAIL", "FIXTURE_JUMP_OK", "CLAUDE_CODE_SESSION_ID",
	"ATTENTION_STATE_DIR", "SESSIONS_DIR", "PROJECTS_DIR", "ATTENTION_WATCHER_DIR",
	"WHO_NEEDS_ME_STATE_DIR", "SUPERVISOR_SESSIONS_DIR", "SUPERVISOR_START_CACHE",
	"CLAUDE_WRAPPER_BIN", "SUPERVISOR_WRAPPER_URL", "VAULT_API_URL",
}

// normalizeParity scrubs the temp root from both sides.
func normalizeParity(text, root, realRoot string) string {
	if realRoot != "" {
		text = strings.ReplaceAll(text, realRoot, "<ROOT>")
	}
	if root != "" {
		text = strings.ReplaceAll(text, root, "<ROOT>")
	}
	return text
}

// setParityEnv clears the sweep's env keys and applies the case's env.
func setParityEnv(env map[string]string, root, storeURL string) func() {
	saved := map[string]*string{}
	for _, key := range parityEnvKeys {
		if value, ok := os.LookupEnv(key); ok {
			copied := value
			saved[key] = &copied
		} else {
			saved[key] = nil
		}
		Expect(os.Unsetenv(key)).To(Succeed())
	}
	for key, value := range env {
		value = strings.ReplaceAll(value, "<ROOT>", root)
		value = strings.ReplaceAll(value, "<STORE>", storeURL)
		Expect(os.Setenv(key, value)).To(Succeed())
	}
	return func() {
		for key, value := range saved {
			if value == nil {
				_ = os.Unsetenv(key)
			} else {
				_ = os.Setenv(key, *value)
			}
		}
	}
}

// writeParityFile writes one fixture file with its mode.
func writeParityFile(root, rel, content string) {
	path := filepath.Join(root, rel)
	Expect(os.MkdirAll(filepath.Dir(path), 0o700)).To(Succeed())
	Expect(os.WriteFile(path, []byte(strings.ReplaceAll(content, "<ROOT>", root)), 0o600)).To(Succeed())
	if strings.HasPrefix(rel, "bin/") {
		Expect(os.Chmod(path, 0o755)).To(Succeed())
	}
}

// startParityStore serves the case's captured store response.
func startParityStore(store *parityStore) *httptest.Server {
	if store == nil {
		return nil
	}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(store.Status)
		_, _ = writer.Write([]byte(store.Body))
	}))
	return server
}

// startParityWrapper serves the fixture's pane listing and pane text through
// the claude-wrapper pane routes.
func startParityWrapper(root string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		if request.URL.Path == "/api/1.0/panes" {
			if os.Getenv("FIXTURE_WEZTERM_FAIL") != "" {
				http.Error(writer, "mux not running", http.StatusInternalServerError)
				return
			}
			raw, err := os.ReadFile(filepath.Join(root, "wezterm-list.json"))
			if err != nil {
				_, _ = writer.Write([]byte(`{"panes":[]}`))
				return
			}
			var panes []json.RawMessage
			if err := json.Unmarshal(raw, &panes); err != nil {
				http.Error(writer, "bad listing", http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(writer).Encode(map[string]any{"panes": panes})
			return
		}
		if strings.HasPrefix(request.URL.Path, "/api/1.0/panes/") &&
			strings.HasSuffix(request.URL.Path, "/text") {
			trimmed := strings.TrimPrefix(request.URL.Path, "/api/1.0/panes/")
			pane := strings.TrimSuffix(trimmed, "/text")
			raw, err := os.ReadFile(filepath.Join(root, "gettext", pane+".txt"))
			if err != nil {
				http.Error(writer, "no such pane text", http.StatusNotFound)
				return
			}
			_ = json.NewEncoder(writer).Encode(map[string]string{"text": string(raw)})
			return
		}
		http.NotFound(writer, request)
	}))
}

// startParityVaultAPI serves the fixture vaults' task pages as the vault-api task
// projection, so the anchored-task status lookup reads rows instead of disk.
func startParityVaultAPI(root string) *httptest.Server {
	rows := make([]map[string]string, 0)
	obsidianRoot := filepath.Join(root, "home", "Documents", "Obsidian")
	vaults, _ := os.ReadDir(obsidianRoot)
	for _, vault := range vaults {
		if !vault.IsDir() {
			continue
		}
		for _, sub := range []string{"25 Tasks", "24 Tasks", "tasks"} {
			dir := filepath.Join(obsidianRoot, vault.Name(), sub)
			entries, err := os.ReadDir(dir)
			if err != nil {
				continue
			}
			for _, entry := range entries {
				if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
					continue
				}
				raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
				if err != nil {
					continue
				}
				rows = append(rows, map[string]string{
					"vault":  vault.Name(),
					"path":   sub + "/" + entry.Name(),
					"title":  strings.TrimSuffix(entry.Name(), ".md"),
					"status": fixtureFrontmatterScalar(string(raw), "status"),
				})
			}
		}
	}
	return httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(writer).Encode(map[string]any{"items": rows, "total": len(rows)})
	}))
}

// fixtureFrontmatterScalar reads one scalar from a fixture page's frontmatter.
func fixtureFrontmatterScalar(text, key string) string {
	if !strings.HasPrefix(text, "---") {
		return ""
	}
	end := strings.Index(text[3:], "\n---")
	if end < 0 {
		return ""
	}
	for _, line := range strings.Split(text[3:3+end], "\n") {
		if strings.HasPrefix(line, key+":") {
			return strings.Trim(strings.TrimSpace(strings.TrimPrefix(line, key+":")), `"'`)
		}
	}
	return ""
}

// runParityCase replays one captured case against the Go port.
func runParityCase(fixture parityFixture, test parityCase) (string, string, int) {
	root := GinkgoT().TempDir()
	realRoot, err := filepath.EvalSymlinks(root)
	Expect(err).NotTo(HaveOccurred())
	root = realRoot
	for _, rel := range test.Dirs {
		Expect(os.MkdirAll(filepath.Join(root, rel), 0o700)).To(Succeed())
	}
	for rel, content := range fixture.SetupFiles {
		writeParityFile(root, rel, content)
	}
	for rel, content := range test.Files {
		writeParityFile(root, rel, content)
	}
	now := time.Now()
	for rel, offset := range test.Mtimes {
		when := now.Add(time.Duration(offset) * time.Second)
		Expect(os.Chtimes(filepath.Join(root, rel), when, when)).To(Succeed())
	}
	server := startParityStore(test.Store)
	storeURL := ""
	if server != nil {
		defer server.Close()
		storeURL = server.URL
	}
	restore := setParityEnv(test.Env, root, storeURL)
	defer restore()
	// The pane list and pane text come from the claude-wrapper pane routes; the
	// fixture's fake `wezterm` bin/wezterm describes the same fixture files, so
	// serve them here as the routes do.
	wrapper := startParityWrapper(root)
	defer wrapper.Close()
	Expect(os.Setenv("SUPERVISOR_WRAPPER_URL", wrapper.URL)).To(Succeed())
	vaultAPI := startParityVaultAPI(root)
	defer vaultAPI.Close()
	Expect(os.Setenv("VAULT_API_URL", vaultAPI.URL+"/api/v1")).To(Succeed())

	argv := make([]string, len(test.Argv))
	for index, arg := range test.Argv {
		argv[index] = strings.ReplaceAll(arg, "<ROOT>", root)
	}
	var stdout, stderr bytes.Buffer
	exit := whoneedsmyhelp.Run(context.Background(), argv, &stdout, &stderr)
	return normalizeParity(stdout.String(), root, realRoot),
		normalizeParity(stderr.String(), root, realRoot), exit
}

var _ = Describe("who-needs-my-help parity", func() {
	It("matches every captured Python case", func() {
		body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "cmdhelpers", "who_needs_my_help.json"))
		Expect(err).NotTo(HaveOccurred())
		var fixture parityFixture
		Expect(json.Unmarshal(body, &fixture)).To(Succeed())
		Expect(fixture.Cases).NotTo(BeEmpty())

		matched := 0
		mismatches := make([]string, 0)
		for _, test := range fixture.Cases {
			stdout, stderr, exit := runParityCase(fixture, test)
			expectedStdout := normalizeParity(test.Stdout, "", "")
			expectedStderr := normalizeParity(test.Stderr, "", "")
			ok := exit == test.Exit && stdout == expectedStdout && stderr == expectedStderr
			if ok {
				matched++
				continue
			}
			mismatches = append(mismatches, fmt.Sprintf(
				"%s: exit %d want %d\n--- stdout ---\n%s\n--- want stdout ---\n%s\n--- stderr ---\n%s\n--- want stderr ---\n%s",
				test.Name, exit, test.Exit, stdout, expectedStdout, stderr, expectedStderr))
		}
		fmt.Printf("who-needs-my-help parity: %d/%d cases agree\n", matched, len(fixture.Cases))
		Expect(mismatches).To(BeEmpty(), strings.Join(mismatches, "\n\n"))
		Expect(matched).To(Equal(len(fixture.Cases)))
	})
})
