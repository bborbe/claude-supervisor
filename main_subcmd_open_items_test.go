// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/openitems"
)

// Parity test for `open-items`, asserted against the fixture captured from the Python
// (`testdata/cmdhelpers/capture_open_items.py`) before deletion.
//
// ⚠️ The fixture is the oracle and is never regenerated from this code.
//
// Each case records the input files and the env pointing at them, so the replay rebuilds
// exactly what the Python read. Timestamps, ages, the generated add id and the temp root
// are normalised on both sides; the fixture records the already-normalised oracle.

type openItemsCase struct {
	Name       string            `json:"name"`
	Argv       []string          `json:"argv"`
	Env        map[string]string `json:"env"`
	Files      map[string]string `json:"files"`
	FilesAfter map[string]string `json:"files_after"`
	Stdout     string            `json:"stdout"`
	Stderr     string            `json:"stderr"`
	Exit       int               `json:"exit"`
}

type openItemsFixture struct {
	SetupFiles map[string]string `json:"setup_files"`
	Cases      []openItemsCase   `json:"cases"`
}

var (
	openItemsTimestampRE = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z`)
	openItemsAgeRE       = regexp.MustCompile(` · \d+[mhd]( · |\n|$)`)
	openItemsGeneratedRE = []struct {
		pattern     *regexp.Regexp
		replacement string
	}{
		{regexp.MustCompile(`added ([0-9a-f]{8}) `), "added <ID> "},
		{regexp.MustCompile(`for entry ([0-9a-f]{8})`), "for entry <ID>"},
		{regexp.MustCompile(`entry ([0-9a-f]{8})`), "entry <ID>"},
		{regexp.MustCompile(`--id ([0-9a-f]{8})`), "--id <ID>"},
		{regexp.MustCompile(`could not post a card for ([0-9a-f]{8})`), "could not post a card for <ID>"},
		{regexp.MustCompile(`"id": "([0-9a-f]{8})"`), `"id": "<ID>"`},
		{regexp.MustCompile(`open-items:([0-9a-f]{8})`), "open-items:<ID>"},
	}
)

func normalizeOpenItemsText(text, dir string) string {
	text = strings.ReplaceAll(text, dir, "<ROOT>")
	text = openItemsTimestampRE.ReplaceAllString(text, "<TS>")
	for _, rule := range openItemsGeneratedRE {
		text = rule.pattern.ReplaceAllString(text, rule.replacement)
	}
	return text
}

func normalizeOpenItemsStdout(text, dir string) string {
	return openItemsAgeRE.ReplaceAllString(normalizeOpenItemsText(text, dir), " · <AGE>${1}")
}

func loadOpenItemsFixture() openItemsFixture {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "open_items.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var fixture openItemsFixture
	gomega.Expect(json.Unmarshal(body, &fixture)).To(gomega.Succeed())
	gomega.Expect(fixture.Cases).NotTo(gomega.BeEmpty())
	return fixture
}

func writeOpenItemsFile(dir, rel, content string) {
	path := filepath.Join(dir, rel)
	gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o700)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(path, []byte(strings.ReplaceAll(content, "<ROOT>", dir)), 0o700)).
		To(gomega.Succeed())
}

func snapshotOpenItemsFiles(dir string) map[string]string {
	files := map[string]string{}
	_ = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		rel, relErr := filepath.Rel(dir, path)
		if relErr != nil {
			return nil
		}
		if strings.HasPrefix(rel, "bin/") ||
			strings.HasPrefix(rel, "home/.claude/plugins/") {
			return nil
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil
		}
		files[rel] = normalizeOpenItemsText(string(raw), dir)
		return nil
	})
	return files
}

var openItemsEnvKeys = []string{
	"HOME", "FIXTURE_ROOT", "PATH", "LC_ALL", "TZ",
	"CLAUDE_CODE_SESSION_ID", "CLAUDE_SESSION_ID", "WEZTERM_PANE",
	"OPEN_ITEMS_ASK_TIMEOUT", "CLAUDE_PLUGIN_ROOT",
	"FAKE_ATTENTION_CONFIG", "FIXTURE_PANES", "FIXTURE_VAULT_CONFIG",
	"SUPERVISOR_WRAPPER_URL", "ATTENTION_ASK_BIN",
}

// startOpenItemsWrapper serves the fixture's FIXTURE_PANES through the
// claude-wrapper pane route.
func startOpenItemsWrapper() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		if r.URL.Path != "/api/1.0/panes" {
			http.NotFound(w, r)
			return
		}
		raw := os.Getenv("FIXTURE_PANES")
		if raw == "FAIL" {
			http.Error(w, "pane list failed", http.StatusInternalServerError)
			return
		}
		if raw == "" {
			_, _ = w.Write([]byte(`{"panes":[]}`))
			return
		}
		var panes []map[string]any
		if err := json.Unmarshal([]byte(raw), &panes); err != nil {
			http.Error(w, "bad panes", http.StatusInternalServerError)
			return
		}
		normalised := make([]map[string]any, 0, len(panes))
		for _, pane := range panes {
			id := 0
			switch typed := pane["pane_id"].(type) {
			case float64:
				id = int(typed)
			case string:
				id, _ = strconv.Atoi(typed)
			}
			normalised = append(normalised, map[string]any{
				"pane_id":  id,
				"title":    pane["title"],
				"tty_name": pane["tty_name"],
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"panes": normalised})
	}))
}

func runOpenItemsCase(fixture openItemsFixture, test openItemsCase) {
	dir := ginkgo.GinkgoT().TempDir()
	for rel, content := range fixture.SetupFiles {
		writeOpenItemsFile(dir, rel, content)
	}
	for rel, content := range test.Files {
		writeOpenItemsFile(dir, rel, content)
	}

	saved := map[string]*string{}
	for _, key := range openItemsEnvKeys {
		if value, ok := os.LookupEnv(key); ok {
			copied := value
			saved[key] = &copied
		} else {
			saved[key] = nil
		}
		gomega.Expect(os.Unsetenv(key)).To(gomega.Succeed())
	}
	oldRoot := openitems.Root
	openitems.Root = filepath.Join(dir, "home", ".claude", "state", "open-items")
	oldPoll := openitems.PollCard
	openitems.PollCard = func(_ context.Context, itemID string) string {
		if logPath := os.Getenv("FAKE_ATTENTION_LOG"); logPath != "" {
			if fh, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
				_, _ = fh.WriteString("CALL\nARG:poll\nARG:" + itemID + "\n")
				_ = fh.Close()
			}
		}
		values := map[string]string{}
		if body, err := os.ReadFile(os.Getenv("FAKE_ATTENTION_CONFIG")); err == nil {
			for _, line := range strings.Split(string(body), "\n") {
				if key, value, ok := strings.Cut(line, "="); ok {
					values[key] = value
				}
			}
		}
		out := values["poll_stdout_"+itemID]
		if out == "" {
			out = "OPEN"
		}
		return out + "\n"
	}
	defer func() {
		openitems.PollCard = oldPoll
		openitems.Root = oldRoot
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
	wrapper := startOpenItemsWrapper()
	defer wrapper.Close()
	gomega.Expect(os.Setenv("SUPERVISOR_WRAPPER_URL", wrapper.URL)).To(gomega.Succeed())
	// The fixture's attention-ask stub was invoked through the deleted Python
	// script; the Go port resolves the attention-ask binary instead.
	gomega.Expect(os.Setenv("ATTENTION_ASK_BIN",
		filepath.Join(dir, "home", ".claude", "plugins", "marketplaces",
			"claude-supervisor", "scripts", "attention-ask.py"))).To(gomega.Succeed())

	argv := make([]string, len(test.Argv))
	for index, arg := range test.Argv {
		argv[index] = strings.ReplaceAll(arg, "<ROOT>", dir)
	}
	var stdout, stderr bytes.Buffer
	exit := openitems.Run(context.Background(), argv, &stdout, &stderr)

	gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")
	gomega.Expect(normalizeOpenItemsStdout(stdout.String(), dir)).
		To(gomega.Equal(test.Stdout), test.Name+": stdout")

	gomega.Expect(normalizeOpenItemsText(stderr.String(), dir)).
		To(gomega.Equal(normalizeOpenItemsText(test.Stderr, dir)), test.Name+": stderr")

	after := snapshotOpenItemsFiles(dir)
	expected := test.FilesAfter
	if !reflect.DeepEqual(after, expected) {
		keys := map[string]bool{}
		for key := range after {
			keys[key] = true
		}
		for key := range expected {
			keys[key] = true
		}
		ordered := make([]string, 0, len(keys))
		for key := range keys {
			ordered = append(ordered, key)
		}
		sort.Strings(ordered)
		for _, key := range ordered {
			gomega.Expect(after[key]).To(gomega.Equal(expected[key]),
				test.Name+": file "+key)
		}
	}
}

var _ = ginkgo.Describe("open-items parity", func() {
	ginkgo.It("matches the captured Python output on every case", func() {
		fixture := loadOpenItemsFixture()
		gomega.Expect(len(fixture.Cases)).To(gomega.BeNumerically(">=", 60))
		for _, test := range fixture.Cases {
			runOpenItemsCase(fixture, test)
		}
	})

	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("open-items"))
	})
})
