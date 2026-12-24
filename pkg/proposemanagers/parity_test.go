// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package proposemanagers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/proposemanagers"
)

func TestProposeManagers(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "propose-managers suite")
}

type fixtureFile struct {
	Content string `json:"content"`
	Mode    string `json:"mode"`
}

type fixtureCase struct {
	Name       string                 `json:"name"`
	Argv       []string               `json:"argv"`
	Env        map[string]string      `json:"env"`
	Before     map[string]fixtureFile `json:"before"`
	BeforeDirs []string               `json:"before_dirs"`
	Stdout     string                 `json:"stdout"`
	Stderr     string                 `json:"stderr"`
	Exit       int                    `json:"exit"`
	After      map[string]fixtureFile `json:"after"`
}

type fixtureDoc struct {
	Cases []fixtureCase `json:"cases"`
}

// envKeys are the environment keys the fixture controls; a key absent from a case is
// unset so one case cannot leak into the next.
var envKeys = []string{
	"HOME", "XDG_CONFIG_HOME", "SUPERVISOR_CONFIG", "CLAUDE_WRAPPER_BIN",
	"WORKER_MANAGER_STATE_DIR", "PROPOSE_MANAGERS_SCRIPTS_DIR", "VAULT_CLI_OUT",
	"FLEET_BOARD_OUT", "FLEET_BOARD_EXIT", "LIVENESS_TABLE", "ATTENTION_ASK_LOG",
	"ATTENTION_ASK_COUNTER", "ATTENTION_ASK_MODE", "VAULT_CLI_EXIT", "PATH", "TZ",
}

// unreadableDetail normalises the decoder's own prose inside an unreadable-state
// refusal; the contract is the prefix and the "`--clear --goal`" tail.
var unreadableDetail = regexp.MustCompile(`is unreadable \(.*?\); run`)

func normalize(text, root string) string {
	text = strings.ReplaceAll(text, root, "<ROOT>")
	text = unreadableDetail.ReplaceAllString(text, "is unreadable (<DETAIL>); run")
	if idx := strings.Index(text, "propose-managers: error:"); idx > 0 &&
		strings.HasPrefix(text, "usage:") {
		text = text[idx:]
	}
	return text
}

func loadFixture() fixtureDoc {
	body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "cmdhelpers", "propose_managers.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var doc fixtureDoc
	gomega.Expect(json.Unmarshal(body, &doc)).To(gomega.Succeed())
	gomega.Expect(doc.Cases).NotTo(gomega.BeEmpty())
	return doc
}

func writeTree(root string, files map[string]fixtureFile) {
	for rel, file := range files {
		target := filepath.Join(root, rel)
		gomega.Expect(os.MkdirAll(filepath.Dir(target), 0o755)).To(gomega.Succeed())
		mode, err := strconv.ParseUint(file.Mode, 8, 32)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		content := strings.ReplaceAll(file.Content, "<ROOT>", root)
		gomega.Expect(os.WriteFile(target, []byte(content), os.FileMode(mode))).To(gomega.Succeed())
		gomega.Expect(os.Chmod(target, os.FileMode(mode))).To(gomega.Succeed())
	}
}

func readTree(root string) map[string]string {
	files := map[string]string{}
	gomega.Expect(filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		body, readErr := os.ReadFile(path)
		gomega.Expect(readErr).NotTo(gomega.HaveOccurred())
		rel, relErr := filepath.Rel(root, path)
		gomega.Expect(relErr).NotTo(gomega.HaveOccurred())
		files[rel] = string(body)
		return nil
	})).To(gomega.Succeed())
	return files
}

func applyEnv(env map[string]string, root string) func() {
	saved := map[string]*string{}
	for _, key := range envKeys {
		if value, present := os.LookupEnv(key); present {
			copied := value
			saved[key] = &copied
		} else {
			saved[key] = nil
		}
	}
	for _, key := range envKeys {
		if value, present := env[key]; present {
			gomega.Expect(os.Setenv(key, strings.ReplaceAll(value, "<ROOT>", root))).To(gomega.Succeed())
		} else {
			gomega.Expect(os.Unsetenv(key)).To(gomega.Succeed())
		}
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

func loadFixtureFile(name string) fixtureDoc {
	body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "cmdhelpers", name))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var doc fixtureDoc
	gomega.Expect(json.Unmarshal(body, &doc)).To(gomega.Succeed())
	gomega.Expect(doc.Cases).NotTo(gomega.BeEmpty())
	return doc
}

func loadHeldOutFixture() fixtureDoc {
	body, err := os.ReadFile(filepath.Join("testdata", "held_out.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var doc fixtureDoc
	gomega.Expect(json.Unmarshal(body, &doc)).To(gomega.Succeed())
	gomega.Expect(doc.Cases).NotTo(gomega.BeEmpty())
	return doc
}

// fakeFleetBoard emulates the fixture's fake fleet-board.py script: FLEET_BOARD_OUT
// names the JSON file to print and FLEET_BOARD_EXIT its exit code. Production runs
// pkg/fleetboard in-process.
func fakeFleetBoard(_ context.Context) (string, int) {
	exit := 0
	if raw := os.Getenv("FLEET_BOARD_EXIT"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil {
			exit = parsed
		}
	}
	outPath := os.Getenv("FLEET_BOARD_OUT")
	if outPath == "" {
		return "", exit
	}
	body, err := os.ReadFile(outPath)
	if err != nil {
		return "", exit
	}
	return string(body), exit
}

// vaultAPIFixtureRows turns the fixture's vault pages into the vault-api task
// and goal rows the scan reads: one task row per page under a tasks dir and one
// goal row per page under a goals dir, keyed by the vault directory name.
func vaultAPIFixtureRows(root string, before map[string]fixtureFile) (tasks, goals []map[string]any) {
	// Sorted keys: a Go map iterates in random order, and the scan preserves the
	// row order into the JSON startability key order — an unsorted walk made the
	// golden comparison flaky.
	rels := make([]string, 0, len(before))
	for rel := range before {
		rels = append(rels, rel)
	}
	sort.Strings(rels)
	for _, rel := range rels {
		file := before[rel]
		parts := strings.Split(filepath.ToSlash(rel), "/")
		if len(parts) != 3 || !strings.HasSuffix(parts[2], ".md") {
			continue
		}
		vault, dir, name := parts[0], parts[1], parts[2]
		text := strings.ReplaceAll(file.Content, "<ROOT>", root)
		row := map[string]any{
			"vault": vault,
			"path":  dir + "/" + name,
			"title": strings.TrimSuffix(name, ".md"),
		}
		switch dir {
		case "25 Tasks", "24 Tasks", "tasks":
			for key, value := range vaultAPIFixtureScalars(text) {
				row[key] = value
			}
			row["phase_set"] = vaultAPIFixtureHasKey(text, "phase")
			row["goals"] = vaultAPIFixtureGoals(text)
			tasks = append(tasks, row)
		case "24 Goals", "23 Goals":
			for key, value := range vaultAPIFixtureScalars(text) {
				row[key] = value
			}
			row["phase_set"] = vaultAPIFixtureHasKey(text, "phase")
			if raw := strings.TrimSpace(fmtString(row["priority"])); raw != "" {
				row["priority_set"] = true
				if priority, err := strconv.Atoi(raw); err == nil {
					row["priority"] = priority
				}
			}
			goals = append(goals, row)
		}
	}
	return tasks, goals
}

func fmtString(value any) string {
	text, _ := value.(string)
	return text
}

// vaultAPIFixtureScalars reads the scalar frontmatter keys the scan consumes.
func vaultAPIFixtureScalars(text string) map[string]any {
	out := map[string]any{}
	block := ""
	if strings.HasPrefix(text, "---\n") {
		if end := strings.Index(text[4:], "\n---"); end >= 0 {
			block = text[4 : 4+end]
		}
	}
	for _, line := range strings.Split(block, "\n") {
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		switch key {
		case "approved_at", "status", "phase", "priority":
			out[key] = value
		}
	}
	return out
}

// vaultAPIFixtureHasKey reports whether the fixture page's frontmatter carries
// the key at all (presence, not value — the `phase_set` projection).
func vaultAPIFixtureHasKey(text, key string) bool {
	block := ""
	if strings.HasPrefix(text, "---\n") {
		if end := strings.Index(text[4:], "\n---"); end >= 0 {
			block = text[4 : 4+end]
		}
	}
	for _, line := range strings.Split(block, "\n") {
		if strings.HasPrefix(line, key+":") {
			return true
		}
	}
	return false
}

// vaultAPIFixtureGoals reads the fixture page's `goals:` entries.
func vaultAPIFixtureGoals(text string) []string {
	goals := []string{}
	block := ""
	if strings.HasPrefix(text, "---\n") {
		if end := strings.Index(text[4:], "\n---"); end >= 0 {
			block = text[4 : 4+end]
		}
	}
	inGoals := false
	for _, line := range strings.Split(block, "\n") {
		if strings.HasPrefix(line, "goals:") {
			inGoals = true
			rest := strings.Trim(strings.TrimSpace(strings.TrimPrefix(line, "goals:")), "[]")
			for _, part := range strings.Split(rest, ",") {
				if item := strings.Trim(strings.TrimSpace(part), `"'`); item != "" {
					goals = append(goals, item)
				}
			}
			continue
		}
		if !inGoals {
			continue
		}
		item := strings.TrimSpace(line)
		if strings.HasPrefix(item, "- ") {
			goals = append(goals, strings.Trim(strings.TrimSpace(strings.TrimPrefix(item, "- ")), `"'`))
			continue
		}
		inGoals = false
	}
	return goals
}

// serveVaultAPI serves the fixture's vault rows so the scan reads rows instead
// of disk pages: the vault list (from the fixture's vault-cli.json), the task
// rows and the goal rows.
func serveVaultAPI(root string, before map[string]fixtureFile) *httptest.Server {
	tasks, goals := vaultAPIFixtureRows(root, before)
	vaults := vaultAPIFixtureVaults(root, before)
	return httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		items := []map[string]any{}
		switch {
		case strings.HasSuffix(request.URL.Path, "/vaults"):
			items = vaults
		case strings.HasSuffix(request.URL.Path, "/tasks"):
			vault := request.URL.Query().Get("vault")
			for _, row := range tasks {
				if vault == "" || row["vault"] == vault {
					items = append(items, row)
				}
			}
		case strings.HasSuffix(request.URL.Path, "/goals"):
			items = goals
		}
		_ = json.NewEncoder(writer).Encode(map[string]any{"items": items, "total": len(items)})
	}))
}

// vaultAPIFixtureVaults reads the fixture's vault-cli.json as the vault list the
// vault-api /vaults route serves, so a --tasks-dir root resolves to its
// configured vault name by path.
func vaultAPIFixtureVaults(root string, before map[string]fixtureFile) []map[string]any {
	file, ok := before["vault-cli.json"]
	if !ok {
		return nil
	}
	text := strings.ReplaceAll(file.Content, "<ROOT>", root)
	var vaults []map[string]any
	if err := json.Unmarshal([]byte(text), &vaults); err != nil {
		return nil
	}
	return vaults
}

// writeAttentionAskStub writes a shell stub standing in for the attention-ask
// binary — the same log/counter/mode contract the fixture's bin/python3 stub
// carries for the former attention-ask.py script. It lives outside the fixture
// root so the captured after-tree stays byte-identical.
func writeAttentionAskStub(dir string) string {
	path := filepath.Join(dir, "attention-ask")
	script := `#!/bin/sh
if [ -n "$ATTENTION_ASK_LOG" ]; then printf '%s\n' "$*" >> "$ATTENTION_ASK_LOG"; fi
mode="${ATTENTION_ASK_MODE:-ok}"
case "$mode" in
  fail) echo "refused by store" >&2; exit 3 ;;
  noid) echo "posted ok"; exit 0 ;;
  *)
    count=$(cat "$ATTENTION_ASK_COUNTER" 2>/dev/null || echo 0)
    count=$((count+1))
    echo "$count" > "$ATTENTION_ASK_COUNTER"
    printf 'ITEM_ID: id-%s\nPOLL: poll it\n' "$count"
    exit 0
    ;;
esac
`
	gomega.Expect(os.WriteFile(path, []byte(script), 0o755)).To(gomega.Succeed())
	return path
}

// setAttentionAskBin points the attention-ask resolver at stub for one case and
// returns the restore function.
func setAttentionAskBin(stub string) func() {
	prior, had := os.LookupEnv("ATTENTION_ASK_BIN")
	gomega.Expect(os.Setenv("ATTENTION_ASK_BIN", stub)).To(gomega.Succeed())
	return func() {
		if had {
			_ = os.Setenv("ATTENTION_ASK_BIN", prior)
		} else {
			_ = os.Unsetenv("ATTENTION_ASK_BIN")
		}
	}
}

// runFixtureCases replays the cases and returns how many posted cards the log held.
func runFixtureCases(doc fixtureDoc) int {
	logged := 0
	for _, test := range doc.Cases {
		root := ginkgo.GinkgoT().TempDir()
		resolved, err := filepath.EvalSymlinks(root)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		root = resolved
		for _, dir := range []string{"scripts", "server", "home", "xdg", "worker-manager"} {
			gomega.Expect(os.MkdirAll(filepath.Join(root, dir), 0o755)).To(gomega.Succeed())
		}
		for _, dir := range test.BeforeDirs {
			gomega.Expect(os.MkdirAll(filepath.Join(root, dir), 0o755)).To(gomega.Succeed())
		}
		writeTree(root, test.Before)
		vaultAPI := serveVaultAPI(root, test.Before)
		originalVaultAPI, hadVaultAPI := os.LookupEnv("VAULT_API_URL")
		gomega.Expect(os.Setenv("VAULT_API_URL", vaultAPI.URL+"/api/v1")).To(gomega.Succeed())
		restore := applyEnv(test.Env, root)
		restoreAsk := setAttentionAskBin(writeAttentionAskStub(ginkgo.GinkgoT().TempDir()))
		oldBoard := proposemanagers.FleetBoardJSON
		proposemanagers.FleetBoardJSON = fakeFleetBoard
		argv := make([]string, 0, len(test.Argv))
		for _, arg := range test.Argv {
			argv = append(argv, strings.ReplaceAll(arg, "<ROOT>", root))
		}
		var stdout, stderr bytes.Buffer
		exit := proposemanagers.Run(context.Background(), argv, &stdout, &stderr)
		proposemanagers.FleetBoardJSON = oldBoard
		restore()
		restoreAsk()
		vaultAPI.Close()
		if hadVaultAPI {
			_ = os.Setenv("VAULT_API_URL", originalVaultAPI)
		} else {
			_ = os.Unsetenv("VAULT_API_URL")
		}

		gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")
		gomega.Expect(normalize(stdout.String(), root)).To(gomega.Equal(test.Stdout), test.Name+": stdout")
		gomega.Expect(normalize(stderr.String(), root)).To(gomega.Equal(normalize(test.Stderr, root)), test.Name+": stderr")

		actual := readTree(root)
		// The card log is newer than the captured Python, so it is checked on its own: it
		// names the goal and the card of every state file this run wrote.
		cards := ""
		for rel, body := range actual {
			if filepath.Base(rel) == "cards.jsonl" {
				cards += body
				delete(actual, rel)
			}
		}
		for rel, body := range actual {
			if !strings.HasPrefix(filepath.Base(rel), "fleet-") || rel == "fleet-board.json" ||
				test.Before[rel].Content == body {
				continue
			}
			var posted struct {
				Goal string `json:"goal"`
				Card string `json:"card_item_id"`
			}
			gomega.Expect(json.Unmarshal([]byte(body), &posted)).To(gomega.Succeed(), test.Name)
			gomega.Expect(cards).To(gomega.ContainSubstring(
				fmt.Sprintf(`{"card_item_id":%q,"row_set":[%q]}`, posted.Card, posted.Goal)), test.Name+": card log")
			logged++
		}
		expected := map[string]string{}
		for rel, file := range test.After {
			expected[rel] = file.Content
		}
		actualKeys := make([]string, 0, len(actual))
		for rel := range actual {
			actualKeys = append(actualKeys, rel)
		}
		sort.Strings(actualKeys)
		expectedKeys := make([]string, 0, len(expected))
		for rel := range expected {
			expectedKeys = append(expectedKeys, rel)
		}
		sort.Strings(expectedKeys)
		gomega.Expect(actualKeys).To(gomega.Equal(expectedKeys), test.Name+": file set")
		for _, rel := range expectedKeys {
			gomega.Expect(normalize(actual[rel], root)).To(gomega.Equal(expected[rel]), test.Name+": file "+rel)
		}
	}
	return logged
}

var _ = ginkgo.Describe("propose-managers parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		gomega.Expect(runFixtureCases(loadFixture())).To(gomega.BeNumerically(">", 0), "no case posted a card")
	})

	ginkgo.It("matches the held-out Python golden", func() {
		runFixtureCases(loadHeldOutFixture())
	})
})
