// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package proposemanagers_test

import (
	"bytes"
	"context"
	"encoding/json"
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

func runFixtureCases(doc fixtureDoc) {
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

		gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")
		gomega.Expect(normalize(stdout.String(), root)).To(gomega.Equal(test.Stdout), test.Name+": stdout")
		gomega.Expect(normalize(stderr.String(), root)).To(gomega.Equal(normalize(test.Stderr, root)), test.Name+": stderr")

		actual := readTree(root)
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
}

var _ = ginkgo.Describe("propose-managers parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		runFixtureCases(loadFixture())
	})

	ginkgo.It("matches the held-out Python golden", func() {
		runFixtureCases(loadHeldOutFixture())
	})
})
