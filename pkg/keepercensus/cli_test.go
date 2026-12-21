// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package keepercensus

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/bborbe/claude-supervisor/pkg"
)

// cliFixtureRow is one captured row from scripts/keeper-census.py's CLI.
type cliFixtureRow struct {
	Fn           string            `json:"fn"`
	Name         string            `json:"name"`
	PageTexts    map[string]string `json:"page_texts"`
	Live         map[string]string `json:"live"`
	States       map[string]string `json:"states"`
	LegsText     string            `json:"legs_text"`
	VaultMissing bool              `json:"vault_missing"`
	NoPageDirs   bool              `json:"no_page_dirs"`
	ReadLiveNone bool              `json:"read_live_none"`
	ArgvExtra    []string          `json:"argv_extra"`
	Now          *float64          `json:"now"`
	Want         struct {
		Code   int      `json:"code"`
		Stdout string   `json:"stdout"`
		Stderr string   `json:"stderr"`
		Posts  []string `json:"posts"`
	} `json:"want"`
}

// TestCLIParity replays the captured Python output for keeper-census's CLI
// against the Go port. The fixture was captured from the Python by
// testdata/capture_cli.py before this port existed.
func TestCLIParity(t *testing.T) {
	rows := loadCLIRows(t)
	seen := map[string]bool{}
	for _, row := range rows {
		seen[row.Name] = true
		t.Run(row.Name, func(t *testing.T) { runCLIRow(t, row) })
	}
	for _, name := range []string{
		"cli-missing-vault",
		"cli-unreadable-registry",
		"cli-no-page-dirs",
		"cli-clean-no-card",
		"cli-red-no-card",
		"cli-missing-required",
		"cli-bad-now",
		"cli-unknown-arg",
		"cli-help",
		"cli-card-posts",
	} {
		if !seen[name] {
			t.Fatalf("fixture is missing branch row %q", name)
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
	if err := os.MkdirAll(vault, 0o700); err != nil {
		t.Fatalf("mkdir vault: %v", err)
	}
	if !row.NoPageDirs {
		for _, dir := range []string{"23 Topics", "24 Goals", "25 Tasks"} {
			if err := os.MkdirAll(filepath.Join(vault, dir), 0o700); err != nil {
				t.Fatalf("mkdir %s: %v", dir, err)
			}
		}
	}
	for rel, text := range row.PageTexts {
		path := filepath.Join(vault, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	legsPath := filepath.Join(tmp, "legs.md")
	if err := os.WriteFile(legsPath, []byte(row.LegsText), 0o600); err != nil {
		t.Fatalf("write legs: %v", err)
	}
	var argv []string
	if row.ArgvExtra != nil {
		for _, arg := range row.ArgvExtra {
			arg = strings.ReplaceAll(arg, "<VAULT>", vault)
			arg = strings.ReplaceAll(arg, "<LEGS>", legsPath)
			argv = append(argv, arg)
		}
	} else {
		vaultArg := vault
		if row.VaultMissing {
			vaultArg = filepath.Join(tmp, "missing")
		}
		argv = []string{"--vault", vaultArg, "--no-card", "--leg-file", legsPath}
	}
	if row.Now != nil {
		argv = append(argv, "--now", strconv.FormatFloat(*row.Now, 'f', -1, 64))
	}
	live := map[string]map[string]any{}
	for sid, name := range row.Live {
		live[sid] = map[string]any{"sessionId": sid, "name": name}
	}
	var posts []string
	deps := CLIDeps{
		ReadLive: func() (map[string]map[string]any, bool) {
			if row.ReadLiveNone {
				return nil, false
			}
			return live, true
		},
		FleetSession: func() string { return "" },
		Cadence: func(subject, branch, vault string) string {
			if state, ok := row.States[branch+":"+subject]; ok {
				return state
			}
			return "UNREADABLE"
		},
		Notify: func(dedupKey, payload string, options []string, context string) string {
			posts = append(posts, dedupKey)
			return "item-" + strconv.Itoa(len(posts))
		},
		Now:          func() float64 { return 0 },
		EpisodesPath: filepath.Join(tmp, "episodes.json"),
		VaultAPI:     &fixtureVaultAPI{root: vault, vault: "fixture-vault"},
		Vaults: fixtureVaultLister{vault: pkg.Vault{
			Name: "fixture-vault", Path: vault,
		}},
	}
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), argv, &stdout, &stderr, deps)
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
	if len(posts) == 0 && len(row.Want.Posts) == 0 {
		return
	}
	if !reflect.DeepEqual(posts, row.Want.Posts) {
		t.Fatalf("posts = %v, want %v", posts, row.Want.Posts)
	}
}

// TestRunScanRefusal covers the vault-api refusal paths: a scan that cannot
// resolve the vault or read its rows exits 2 with the reason on stderr, never a
// fleet of zero.
func TestRunScanRefusal(t *testing.T) {
	vault := t.TempDir()
	for _, dir := range []string{"23 Topics", "24 Goals", "25 Tasks"} {
		if err := os.MkdirAll(filepath.Join(vault, dir), 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	checkScanRefusal(t, vault, "vault-api failure",
		&fixtureVaultAPI{root: vault, vault: "fixture-vault", err: errors.New("vault-api down")},
		fixtureVaultLister{vault: pkg.Vault{Name: "fixture-vault", Path: vault}},
		"vault-api down")
	checkScanRefusal(t, vault, "unresolvable vault",
		&fixtureVaultAPI{root: vault, vault: "fixture-vault"},
		fixtureVaultLister{vault: pkg.Vault{Name: "fixture-vault", Path: "/somewhere-else"}},
		"resolve vault")
}

// TestRunScanTopicPageRefusal covers a topic members read that fails: the scan
// refuses rather than dropping the topic's goal edges.
func TestRunScanTopicPageRefusal(t *testing.T) {
	vault := t.TempDir()
	for _, dir := range []string{"23 Topics", "24 Goals", "25 Tasks"} {
		if err := os.MkdirAll(filepath.Join(vault, dir), 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	topic := "---\npage_type: topic\nstatus: in_progress\n---\n## Goals\n- [[Goal One]]\n"
	if err := os.WriteFile(
		filepath.Join(vault, "23 Topics", "Topic A.md"), []byte(topic), 0o600,
	); err != nil {
		t.Fatalf("write topic: %v", err)
	}
	checkScanRefusal(t, vault, "topic page failure",
		&fixtureVaultAPI{root: vault, vault: "fixture-vault", pageErr: errors.New("page read failed")},
		fixtureVaultLister{vault: pkg.Vault{Name: "fixture-vault", Path: vault}},
		"read topic")
}

func checkScanRefusal(
	t *testing.T,
	vault, name string,
	client VaultAPI,
	vaults pkg.VaultLister,
	want string,
) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(
		context.Background(),
		[]string{"--vault", vault, "--no-card"},
		&stdout, &stderr,
		CLIDeps{
			ReadLive: func() (map[string]map[string]any, bool) {
				return map[string]map[string]any{}, true
			},
			FleetSession: func() string { return "" },
			VaultAPI:     client,
			Vaults:       vaults,
		},
	)
	if code != 2 {
		t.Fatalf("%s: exit code = %d, want 2 (stderr %q)", name, code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "keeper-census: refused") ||
		!strings.Contains(stderr.String(), want) {
		t.Fatalf("%s: stderr = %q, want refusal naming %q", name, stderr.String(), want)
	}
}
