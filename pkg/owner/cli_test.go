// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package owner

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bborbe/claude-supervisor/pkg"
)

type cliFixtureRow struct {
	Fn        string            `json:"fn"`
	Name      string            `json:"name"`
	Argv      []string          `json:"argv"`
	PageTexts map[string]string `json:"page_texts"`
	Sessions  map[string]string `json:"sessions"`
	Loops     map[string]struct {
		State  string `json:"state"`
		Detail string `json:"detail"`
	} `json:"loops"`
	Want struct {
		Code   int    `json:"code"`
		Stdout string `json:"stdout"`
		Stderr string `json:"stderr"`
	} `json:"want"`
}

// TestCLIParity replays the captured Python output for owner.py's CLI against
// the Go port. The fixture was captured from scripts/owner.py at bda4163ae by
// testdata/capture_cli.py before the Go CLI existed.
func TestCLIParity(t *testing.T) {
	rows := loadCLIRows(t)
	seen := map[string]bool{}
	for _, row := range rows {
		seen[row.Name] = true
		t.Run(row.Name, func(t *testing.T) { runCLIRow(t, row) })
	}
	for _, name := range []string{
		"caller-owner",
		"caller-prefix",
		"caller-other-session",
		"caller-no-session",
		"caller-missing-page",
		"caller-topic-branch",
		"caller-task-branch",
		"caller-empty-session",
		"caller-empty-vault",
		"cli-no-args",
		"subject-without-vault",
		"keeper-goal",
		"keeper-topic",
		"keeper-fleet",
		"keeper-cannot-tell",
		"keeper-task-topic",
		"keeper-requires-vault",
	} {
		if !seen[name] {
			t.Fatalf("fixture is missing row %q", name)
		}
	}
}

func loadCLIRows(t *testing.T) []cliFixtureRow {
	t.Helper()
	file, err := os.Open("testdata/cli_golden.jsonl")
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	defer file.Close()
	var rows []cliFixtureRow
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var row cliFixtureRow
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatalf("decode fixture row %d: %v", len(rows)+1, err)
		}
		rows = append(rows, row)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan fixture: %v", err)
	}
	if len(rows) == 0 {
		t.Fatal("fixture is empty")
	}
	return rows
}

func runCLIRow(t *testing.T, row cliFixtureRow) {
	t.Helper()
	tmp := t.TempDir()
	vault := filepath.Join(tmp, "vault")
	writeCLIVault(t, vault, row.PageTexts)
	argv := make([]string, 0, len(row.Argv))
	for _, arg := range row.Argv {
		arg = strings.ReplaceAll(arg, "<VAULT>", vault)
		arg = strings.ReplaceAll(arg, "<TMP>", tmp)
		argv = append(argv, arg)
	}
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), argv, &stdout, &stderr, fixtureProbes(vault, row))
	normalise := func(text string) string {
		text = strings.ReplaceAll(text, vault, "<VAULT>")
		return strings.ReplaceAll(text, tmp, "<TMP>")
	}
	if code != row.Want.Code {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, row.Want.Code, stderr.String())
	}
	if got := normalise(stdout.String()); got != row.Want.Stdout {
		t.Fatalf("stdout =\n%q\nwant:\n%q", got, row.Want.Stdout)
	}
	if got := normalise(stderr.String()); got != row.Want.Stderr {
		t.Fatalf("stderr =\n%q\nwant:\n%q", got, row.Want.Stderr)
	}
}

func fixtureProbes(vault string, row cliFixtureRow) pkg.OwnershipProbes {
	return pkg.OwnershipProbes{
		SessionVerdict: func(_ context.Context, sid string) (string, error) {
			return row.Sessions[sid], nil
		},
		LoopState: func(_ context.Context, subject, branch, _ string) (string, string, error) {
			if loop, ok := row.Loops[subject+"|"+branch]; ok {
				return loop.State, loop.Detail, nil
			}
			return pkg.LoopStateNone, "", nil
		},
		PageLister: fixturePageLister{vaultName: filepath.Base(vault), rows: pageRows(row.PageTexts)},
	}
}

func writeCLIVault(t *testing.T, vault string, pageTexts map[string]string) {
	t.Helper()
	if err := os.MkdirAll(vault, 0o700); err != nil {
		t.Fatalf("mkdir vault: %v", err)
	}
	for rel, text := range pageTexts {
		path := filepath.Join(vault, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
}

// pageRows is what vault-api would answer for the fixture vault: one row per
// page, carrying the claude_session_id parsed from its frontmatter.
func pageRows(pageTexts map[string]string) map[string]string {
	rows := make(map[string]string, len(pageTexts))
	for rel, text := range pageTexts {
		rows[rel] = frontmatterSessionID(text)
	}
	return rows
}

func frontmatterSessionID(text string) string {
	if !strings.HasPrefix(text, "---") {
		return ""
	}
	end := strings.Index(text[3:], "\n---")
	if end < 0 {
		return ""
	}
	for _, line := range strings.Split(text[3:3+end], "\n") {
		key, value, found := strings.Cut(line, ":")
		if !found || strings.TrimSpace(key) != "claude_session_id" {
			continue
		}
		value = strings.TrimSpace(value)
		value = strings.Trim(value, `"'`)
		switch strings.ToLower(value) {
		case "", "[]", "null", "~":
			return ""
		}
		return value
	}
	return ""
}

type fixturePageLister struct {
	vaultName string
	rows      map[string]string
}

func (f fixturePageLister) ListAll(_ context.Context, _ string) ([]pkg.VaultAPIRow, error) {
	out := make([]pkg.VaultAPIRow, 0, len(f.rows))
	for path, sid := range f.rows {
		out = append(out, pkg.VaultAPIRow{Vault: f.vaultName, Path: path, SessionID: sid})
	}
	return out, nil
}

// TestCLIHeldOutDirectoryOverride is the held-out case not in the fixture table:
// the `--dir` override on the caller-anchored shape. Its expected output was
// captured from scripts/owner.py at bda4163ae beside the fixture sha256.
func TestCLIHeldOutDirectoryOverride(t *testing.T) {
	vault := t.TempDir()
	page := "---\nclaude_session_id: caller-1\n---\n"
	if err := os.MkdirAll(filepath.Join(vault, "custom-goals"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(
		filepath.Join(vault, "custom-goals", "A Goal.md"), []byte(page), 0o600,
	); err != nil {
		t.Fatalf("write: %v", err)
	}
	probes := pkg.OwnershipProbes{
		PageLister: fixturePageLister{
			vaultName: filepath.Base(vault),
			rows:      map[string]string{"custom-goals/A Goal.md": "caller-1"},
		},
	}
	argv := []string{
		"--session", "caller-1", "--subject", "A Goal", "--branch", "goal",
		"--vault", vault, "--dir", filepath.Join(vault, "custom-goals"),
	}
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), argv, &stdout, &stderr, probes)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr %q)", code, stderr.String())
	}
	want := "owner\tcaller-anchored\tNONE\tNONE\t<VAULT>/custom-goals/A Goal.md\n"
	if got := strings.ReplaceAll(stdout.String(), vault, "<VAULT>"); got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", stderr.String())
	}
}
