// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// closeFixture is one captured oracle — the same shape pkg/managerfleet replays.
type closeFixture struct {
	Args            []string       `json:"args"`
	Env             map[string]any `json:"env"`
	StdoutFirstLine string         `json:"stdout_first_line"`
	StdoutTokens    []string       `json:"stdout_tokens"`
	ExitCode        int            `json:"exit_code"`
}

// sandboxProfile denies exec of any Python interpreter while allowing everything
// else. The binary must not need one; if the close path ever shelled out again,
// the run would fail here rather than quietly pass through Python.
const sandboxProfile = `(version 1)
(allow default)
(deny process-exec (regex #"/python[0-9.]*$"))
(deny process-exec (literal "/usr/bin/env"))
`

var pidPattern = regexp.MustCompile(`pid \d+`)

// TestEveryFixtureThroughTheBuiltBinary runs the BUILT cmd/close-worker binary
// against every captured fixture.
//
// Where `sandbox-exec` exists (macOS) the run is wrapped in a profile that denies
// Python exec, so a surviving shell-out fails rather than passes. It is NOT
// required: the Go close path names no interpreter at all, and a Linux CI runner
// has no sandbox-exec — a hard requirement there failed the whole suite for a
// property this test does not need to prove twice.
func TestEveryFixtureThroughTheBuiltBinary(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "close-worker")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		t.Fatalf("build cmd/close-worker: %v", err)
	}

	prefix := sandboxPrefix(t)

	paths, err := filepath.Glob("../../pkg/managerfleet/testdata/close/*.json")
	if err != nil || len(paths) == 0 {
		t.Fatalf("no fixtures: %v", err)
	}
	for _, path := range paths {
		path := path
		name := strings.TrimSuffix(filepath.Base(path), ".json")
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			runFixture(t, prefix, bin, path, name)
		})
	}
}

// sandboxPrefix is the command prefix that runs a binary under the denying profile,
// or nil where sandbox-exec is absent.
func sandboxPrefix(t *testing.T) []string {
	t.Helper()
	if _, err := exec.LookPath("sandbox-exec"); err != nil {
		return nil
	}
	profile := filepath.Join(t.TempDir(), "close.sb")
	if err := os.WriteFile(profile, []byte(sandboxProfile), 0o600); err != nil {
		t.Fatalf("write sandbox profile: %v", err)
	}
	// `-f` is the profile FILE; `-p` takes the profile text inline.
	return []string{"sandbox-exec", "-f", profile}
}

// TestSandboxDeniesPython proves the profile is not a no-op: without this, a
// sandboxed run would pass under a profile that allows everything, and the
// "Python unreachable" claim would be decoration.
func TestSandboxDeniesPython(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3 on PATH to deny")
	}
	profile := filepath.Join(t.TempDir(), "deny.sb")
	if err := os.WriteFile(profile, []byte(sandboxProfile), 0o600); err != nil {
		t.Fatalf("write sandbox profile: %v", err)
	}
	cmd := exec.Command("sandbox-exec", "-f", profile, python, "-c", "print(1)")
	out, runErr := cmd.CombinedOutput()
	if _, lookErr := exec.LookPath("sandbox-exec"); lookErr != nil {
		t.Skip("no sandbox-exec on this host")
	}
	if runErr == nil {
		t.Fatalf("sandbox allowed python to run:\n%s", out)
	}
}

func runFixture(t *testing.T, prefix []string, bin, path, name string) {
	t.Helper()

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var fixture closeFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("parse fixture: %v", err)
	}

	root := t.TempDir()
	registryDir := filepath.Join(root, "registry")
	mustMkdir(t, registryDir)

	if fixture.Env["dirty_repo"] == true {
		makeDirtyRepo(t, filepath.Join(root, "dirtyrepo"))
	}
	writeRegistry(t, root, registryDir, fixture.Env)
	writeHolds(t, root, fixture.Env)
	writeProjects(t, root, fixture.Env)

	vault := newFakeVaultAPI(t, fixture.Env)
	storeURL := newFakeStore(t, fixture.Env)

	args := make([]string, 0, len(prefix)+len(fixture.Args)+1)
	args = append(args, prefix...)
	args = append(args, bin)
	for _, arg := range fixture.Args {
		args = append(args, strings.ReplaceAll(arg, "{root}", root))
	}

	// The prefix is empty where sandbox-exec is absent, so args[0] is the binary.
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Env = []string{
		"HOME=" + t.TempDir(),
		"PATH=/usr/bin:/bin",
		"SUPERVISOR_SESSIONS_DIR=" + registryDir,
		"SUPERVISOR_SESSION_HOLDS=" + filepath.Join(root, "holds.json"),
		"PROJECTS_DIR=" + filepath.Join(root, "projects"),
		"VAULT_API_URL=" + vault,
		"ATTENTION_STORE_URL=" + storeURL,
	}
	// `--self` compares the target against the caller's own session id, which the
	// captured fixture records.
	if own, ok := fixture.Env["own_session_id"].(string); ok && own != "" {
		cmd.Env = append(cmd.Env, "CLAUDE_CODE_SESSION_ID="+own)
	}
	out, runErr := cmd.Output()

	exitCode := 0
	if runErr != nil {
		exit, ok := runErr.(*exec.ExitError)
		if !ok {
			t.Fatalf("%s: run: %v", name, runErr)
		}
		exitCode = exit.ExitCode()
	}

	if exitCode != fixture.ExitCode {
		t.Fatalf("%s: exit %d, want %d\nstdout:\n%s", name, exitCode, fixture.ExitCode, out)
	}

	firstLine := strings.SplitN(string(out), "\n", 2)[0]
	// The header embeds a live pid; it is normalized on both sides.
	got := pidPattern.ReplaceAllString(firstLine, "pid <pid>")
	if got != fixture.StdoutFirstLine {
		t.Fatalf("%s: first line %q, want %q\nstdout:\n%s",
			name, got, fixture.StdoutFirstLine, out)
	}
	for _, token := range fixture.StdoutTokens {
		if !strings.Contains(string(out), token) {
			t.Fatalf("%s: token %q missing\nstdout:\n%s", name, token, out)
		}
	}
}

func mustMkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
}

// writeRegistry materializes the fixture's registry records, substituting the
// `{root}` path and the `{{PID}}` placeholder.
func writeRegistry(t *testing.T, root, dir string, env map[string]any) {
	t.Helper()
	registry, _ := env["registry"].(map[string]any)
	for name, raw := range registry {
		record, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("registry record %s is not an object", name)
		}
		for key, value := range record {
			if text, isStr := value.(string); isStr {
				record[key] = strings.ReplaceAll(text, "{root}", root)
			}
		}
		if placeholder, isStr := record["pid"].(string); isStr {
			// A dry-run close signals nothing, so the test's own pid is a safe
			// stand-in for the captured live one.
			record["pid"] = os.Getpid()
			_ = placeholder
		}
		blob, err := json.Marshal(record)
		if err != nil {
			t.Fatalf("marshal registry record: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), blob, 0o600); err != nil {
			t.Fatalf("write registry record: %v", err)
		}
	}
}

func writeHolds(t *testing.T, root string, env map[string]any) {
	t.Helper()
	holds, ok := env["holds"]
	if !ok {
		holds = map[string]any{"holds": map[string]any{}}
	}
	blob, err := json.Marshal(holds)
	if err != nil {
		t.Fatalf("marshal holds: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "holds.json"), blob, 0o600); err != nil {
		t.Fatalf("write holds: %v", err)
	}
}

func writeProjects(t *testing.T, root string, env map[string]any) {
	t.Helper()
	mustMkdir(t, filepath.Join(root, "projects"))
	projects, _ := env["projects"].(map[string]any)
	for rel, content := range projects {
		path := filepath.Join(root, "projects", rel)
		mustMkdir(t, filepath.Dir(path))
		text, _ := content.(string)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatalf("write project file: %v", err)
		}
	}
}

// newFakeVaultAPI serves the fixture's vault pages as rows and records.
//
// The fixture's `vaults` are FILES; the Go close path reads the index, so the files
// are projected into the rows the anchor would have received. A file whose
// directory names no known kind contributes nothing.
func newFakeVaultAPI(t *testing.T, env map[string]any) string {
	t.Helper()
	rows := map[string][]map[string]any{}
	pages := map[string]map[string]any{}

	vaults, _ := env["vaults"].(map[string]any)
	id := 0
	for rel, content := range vaults {
		text, _ := content.(string)
		kind := kindOfVaultPath(rel)
		if kind == "" {
			continue
		}
		sessionID, status, extra := frontmatterFields(text)
		if sessionID == "" {
			continue
		}
		id++
		rowID := kind + "-" + sessionID
		row := map[string]any{
			"id": rowID, "claude_session_id": sessionID, "status": status,
			"path": rel, "title": strings.TrimSuffix(filepath.Base(rel), ".md"),
		}
		for key, value := range extra {
			row[key] = value
		}
		rows[kind] = append(rows[kind], row)
		pages[rowID] = map[string]any{"frontmatter": map[string]any{}, "body": text}
	}

	// A vault whose `tasks_dir` is null is the UNPROVEN case: the capture recorded a
	// search that could prove nothing, so the index must fail rather than answer an
	// empty set — an empty set reads as "nothing anchors it", which is a different
	// and wrong verdict.
	unproven := false
	if config, ok := env["vault_config"].([]any); ok {
		for _, raw := range config {
			if entry, isObj := raw.(map[string]any); isObj && entry["tasks_dir"] == nil {
				unproven = true
			}
		}
	}

	server := httptest.NewServer(http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		if unproven {
			http.Error(resp, "index unavailable", http.StatusInternalServerError)
			return
		}
		path := strings.TrimPrefix(req.URL.Path, "/api/v1/")
		parts := strings.SplitN(path, "/", 2)
		segment := parts[0]
		kind := map[string]string{"tasks": "task", "goals": "goal", "topics": "topic"}[segment]
		if kind == "" {
			http.NotFound(resp, req)
			return
		}
		resp.Header().Set("Content-Type", "application/json")
		if len(parts) == 2 {
			page, ok := pages[parts[1]]
			if !ok {
				http.NotFound(resp, req)
				return
			}
			_ = json.NewEncoder(resp).Encode(page)
			return
		}
		items := rows[kind]
		if items == nil {
			items = []map[string]any{}
		}
		_ = json.NewEncoder(resp).Encode(map[string]any{"items": items})
	}))
	t.Cleanup(server.Close)
	return server.URL + "/api/v1"
}

// newFakeStore serves the fixture's ledger, or an unreachable URL when the fixture
// captured an outage (`store_url`).
func newFakeStore(t *testing.T, env map[string]any) string {
	t.Helper()
	if _, unreachable := env["store_url"]; unreachable {
		// Port 1 on loopback refuses immediately, which is the outage the fixture
		// recorded.
		return "http://127.0.0.1:1"
	}
	store, _ := env["store"].(map[string]any)
	ledger, _ := store["/api/1.0/session-ledger"].([]any)
	if ledger == nil {
		ledger = []any{}
	}
	server := httptest.NewServer(http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		resp.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(req.URL.Path, "/api/1.0/session-ledger") {
			_ = json.NewEncoder(resp).Encode(ledger)
			return
		}
		_ = json.NewEncoder(resp).Encode([]any{})
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func kindOfVaultPath(rel string) string {
	switch {
	case strings.Contains(rel, "25 Tasks/"), strings.Contains(rel, "24 Tasks/"):
		return "task"
	case strings.Contains(rel, "24 Goals/"), strings.Contains(rel, "23 Goals/"):
		return "goal"
	case strings.Contains(rel, "23 Topics/"):
		return "topic"
	}
	return ""
}

// frontmatterFields reads the keys the close path needs, plus the ones a row
// carries for the terminal rule.
func frontmatterFields(text string) (string, string, map[string]any) {
	extra := map[string]any{}
	if !strings.HasPrefix(text, "---") {
		return "", "", extra
	}
	end := strings.Index(text[3:], "\n---")
	if end < 0 {
		return "", "", extra
	}
	var sessionID, status string
	for _, line := range strings.Split(text[3:3+end], "\n") {
		line = strings.TrimSpace(line)
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		switch key {
		case "claude_session_id":
			sessionID = value
		case "status":
			status = value
		case "defer_date":
			extra["defer_date"] = value
		case "stopped":
			extra["stopped"] = value == "true"
		}
	}
	return sessionID, status, extra
}

func makeDirtyRepo(t *testing.T, dir string) {
	t.Helper()
	mustMkdir(t, dir)
	path := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(path, []byte("tracked\n"), 0o600); err != nil {
		t.Fatalf("write tracked file: %v", err)
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"add", "f.txt"},
		{"-c", "user.email=a@b", "-c", "user.name=a", "commit", "-qm", "init"},
	} {
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	if err := os.WriteFile(path, []byte("tracked\nchanged\n"), 0o600); err != nil {
		t.Fatalf("dirty the file: %v", err)
	}
}
