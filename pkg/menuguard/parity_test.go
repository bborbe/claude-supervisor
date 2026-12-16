// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package menuguard

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type parityFixture struct {
	Predicate []struct {
		Label        string   `json:"label"`
		PageTitles   []string `json:"page_titles"`
		Verb         *string  `json:"verb"`
		NoTaskTitles bool     `json:"no_task_titles"`
	} `json:"predicate"`
	Cases []struct {
		Name     string            `json:"name"`
		Stdin    string            `json:"stdin"`
		Env      map[string]string `json:"env"`
		Store    string            `json:"store"`
		Files    map[string]string `json:"files"`
		Expected struct {
			Exit    int              `json:"exit"`
			Stderr  string           `json:"stderr"`
			Records []map[string]any `json:"records"`
		} `json:"expected"`
	} `json:"cases"`
}

var _ = Describe("manager-menu-guard parity", func() {
	It("matches the Python predicate on every captured case", func() {
		data, err := os.ReadFile("testdata/parity.json")
		Expect(err).NotTo(HaveOccurred())
		var fixture parityFixture
		Expect(json.Unmarshal(data, &fixture)).To(Succeed())
		Expect(fixture.Predicate).NotTo(BeEmpty())
		for _, tc := range fixture.Predicate {
			taskAtHead := func(head string) bool {
				if tc.NoTaskTitles || head == "" {
					return false
				}
				lowered := strings.ToLower(head)
				fields := strings.Fields(lowered)
				if len(fields) == 0 || fields[0] != "alpha" {
					return false
				}
				return strings.HasPrefix(lowered, "alpha widget")
			}
			verb, ok := NamesManagerOwnedAction(tc.Label, tc.PageTitles, taskAtHead)
			if tc.Verb == nil {
				Expect(ok).To(BeFalse(), "label %q should not name a manager-owned action", tc.Label)
			} else {
				Expect(ok).To(BeTrue(), "label %q should name a manager-owned action", tc.Label)
				Expect(verb).To(Equal(*tc.Verb), "label %q", tc.Label)
			}
		}
	})

	It("matches the Python hook on every captured case", func() {
		data, err := os.ReadFile("testdata/parity.json")
		Expect(err).NotTo(HaveOccurred())
		var fixture parityFixture
		Expect(json.Unmarshal(data, &fixture)).To(Succeed())
		Expect(fixture.Cases).NotTo(BeEmpty())
		for _, tc := range fixture.Cases {
			root := GinkgoT().TempDir()
			for rel, content := range tc.Files {
				path := filepath.Join(root, rel)
				Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(Succeed())
				Expect(os.WriteFile(path, []byte(content), 0o644)).To(Succeed())
			}
			for _, dir := range []string{"sessions", "projects", "obsidian", "state"} {
				Expect(os.MkdirAll(filepath.Join(root, dir), 0o755)).To(Succeed())
			}
			stdin := strings.ReplaceAll(tc.Stdin, "$ROOT", root)
			GinkgoT().Setenv("CLAUDE_SESSIONS_DIR", filepath.Join(root, "sessions"))
			GinkgoT().Setenv("OBSIDIAN_DIR", filepath.Join(root, "obsidian"))
			GinkgoT().Setenv("CLAUDE_PROJECTS_DIR", filepath.Join(root, "projects"))
			GinkgoT().Setenv("SUPERVISOR_MANAGER_MENU_GUARD_STATE_DIR", filepath.Join(root, "state"))
			GinkgoT().Setenv("CLAUDE_CODE_SESSION_ID", "")
			GinkgoT().Setenv("SUPERVISOR_MANAGER_MENU_GUARD", "")
			for key, value := range tc.Env {
				GinkgoT().Setenv(key, value)
			}
			storeOK := tc.Store == "ok"
			deps := EnvDeps(strings.NewReader(stdin), nil, func() bool { return storeOK })
			var stderr strings.Builder
			code := Main(strings.NewReader(stdin), &stderr, deps)
			Expect(code).To(Equal(tc.Expected.Exit), "case %s", tc.Name)
			Expect(stderr.String()).To(Equal(tc.Expected.Stderr), "case %s", tc.Name)
			records := readRecords(filepath.Join(root, "state"))
			Expect(records).To(Equal(tc.Expected.Records), "case %s", tc.Name)
		}
	})
})

func readRecords(dir string) []map[string]any {
	records := []map[string]any{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return records
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".jsonl") {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(data), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			var record map[string]any
			if err := json.Unmarshal([]byte(line), &record); err != nil {
				continue
			}
			delete(record, "ts")
			records = append(records, record)
		}
	}
	return records
}
