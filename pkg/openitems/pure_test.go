// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package openitems_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/openitems"
)

var _ = Describe("open-items", func() {
	It("agrees with the Python on every filename_candidates case", func() {
		raw, err := os.ReadFile("testdata/filename_candidates.json")
		Expect(err).To(BeNil())
		var cases []struct {
			Title    string   `json:"title"`
			Expected []string `json:"expected"`
		}
		Expect(json.Unmarshal(raw, &cases)).To(BeNil())
		Expect(len(cases)).To(BeNumerically(">=", 4))
		for _, c := range cases {
			Expect(openitems.FilenameCandidates(c.Title)).To(Equal(c.Expected), c.Title)
		}
	})

	It("agrees with the Python on every target_state case, all four states covered", func() {
		raw, err := os.ReadFile("testdata/target_state.json")
		Expect(err).To(BeNil())
		var cases []struct {
			Label string         `json:"label"`
			Item  map[string]any `json:"item"`
			Dirs  []string       `json:"dirs"`
			State string         `json:"state"`
			Path  *string        `json:"path"`
		}
		Expect(json.Unmarshal(raw, &cases)).To(BeNil())

		// ⚠️ Assert the fixture covers all four states before trusting the loop: three of
		// four `unknown` would pass against a port that always returns unknown.
		states := map[string]bool{}
		for _, c := range cases {
			states[c.State] = true
		}
		Expect(states).To(HaveLen(4), "none/ok/unresolvable/unknown must all appear")

		// The fixture's `path` is a basename captured from a temp dir that no longer
		// exists, so the probe matches on the expected basename rather than the real
		// filesystem. `stored-path-ok` resolves via `task_path`, the rest via `dirs`.
		for _, c := range cases {
			exists := func(p string) bool {
				return c.Path != nil && filepath.Base(p) == *c.Path
			}
			state, path := openitems.TargetState(c.Item, c.Dirs, exists)
			Expect(string(state)).To(Equal(c.State), c.Label)
			if c.Path == nil {
				Expect(path).To(BeEmpty(), c.Label)
			} else {
				Expect(filepath.Base(path)).To(Equal(*c.Path), c.Label)
			}
		}
	})
})

var _ = Describe("Migrate", func() {
	It("agrees with the Python on every captured case", func() {
		raw, err := os.ReadFile("testdata/migrate.json")
		Expect(err).To(BeNil())
		var cases []struct {
			Label    string         `json:"label"`
			Input    map[string]any `json:"input"`
			Changed  bool           `json:"changed"`
			Expected map[string]any `json:"expected"`
		}
		Expect(json.Unmarshal(raw, &cases)).To(BeNil())
		Expect(len(cases)).To(BeNumerically(">=", 3))

		for _, c := range cases {
			item := map[string]any{}
			for key, value := range c.Input {
				item[key] = value
			}
			Expect(openitems.Migrate(item)).To(Equal(c.Changed), c.Label+": changed")
			Expect(item["state"]).To(Equal(c.Expected["state"]), c.Label+": state")
			Expect(len(item)).To(Equal(len(c.Expected)), c.Label+": key count")
		}
	})

	It("heals a legacy asked-of-you answered entry to closed", func() {
		item := map[string]any{
			"id": "a", "kind": "asked-of-you", "state": "answered", "answer": "yes",
		}
		Expect(openitems.Migrate(item)).To(BeTrue())
		Expect(item["state"]).To(Equal("closed"),
			"an answered asked-of-you is closed, never still answered")
		Expect(item["closed_evidence"]).To(Equal("operator answered in session: yes"))
	})
})

var _ = Describe("Load and Save", func() {
	It("round-trips a ledger and heals on read", func() {
		dir := GinkgoT().TempDir()
		old := openitems.Root
		openitems.Root = dir
		defer func() { openitems.Root = old }()

		data := map[string]any{
			"session_id": "s1",
			"items": []any{
				map[string]any{"id": "a", "kind": "asked-of-you", "state": "answered", "answer": "yes"},
			},
		}
		Expect(openitems.Save(data, func() string { return "T0" })).To(BeNil())
		Expect(data["origin_session_id"]).To(Equal("s1"), "set on first save")

		loaded, err := openitems.Load("s1", func() string { return "T1" })
		Expect(err).To(BeNil())
		Expect(loaded["session_id"]).To(Equal("s1"))

		items, _ := loaded["items"].([]any)
		Expect(items).To(HaveLen(1))
		item, _ := items[0].(map[string]any)
		Expect(item["state"]).To(Equal("closed"), "the legacy answered entry is healed on read")
	})

	It("returns an empty ledger for a session with no file", func() {
		dir := GinkgoT().TempDir()
		old := openitems.Root
		openitems.Root = dir
		defer func() { openitems.Root = old }()

		data, err := openitems.Load("absent", func() string { return "T" })
		Expect(err).To(BeNil())
		Expect(data["session_id"]).To(Equal("absent"))
		Expect(data["items"]).To(BeEmpty())
	})

	It("takes the FILENAME as the authority, not the stored session_id", func() {
		dir := GinkgoT().TempDir()
		old := openitems.Root
		openitems.Root = dir
		defer func() { openitems.Root = old }()

		// A copied file carrying a foreign id must not redirect writes.
		Expect(openitems.Save(map[string]any{"session_id": "foreign", "items": []any{}},
			func() string { return "T" })).To(BeNil())
		Expect(openitems.PathFor("foreign")).To(BeAnExistingFile())

		data, err := openitems.Load("mine", func() string { return "T" })
		Expect(err).To(BeNil())
		Expect(data["session_id"]).To(Equal("mine"))
	})
})

var _ = Describe("ConfiguredTaskDirs", func() {
	It("joins each vault's path and tasks_dir", func() {
		out := `[{"path":"/v/a","tasks_dir":"25 Tasks"},{"path":"/v/b","tasks_dir":"24 Tasks"}]`
		dirs := openitems.ConfiguredTaskDirs(func() (string, error) { return out, nil })
		Expect(dirs).To(Equal([]string{"/v/a/25 Tasks", "/v/b/24 Tasks"}))
	})

	It("returns empty on failure, never a partial answer", func() {
		Expect(openitems.ConfiguredTaskDirs(func() (string, error) {
			return "", errors.New("vault-cli absent")
		})).To(BeEmpty(), "a failed lookup must not read as a resolved one")
		Expect(openitems.ConfiguredTaskDirs(func() (string, error) {
			return "not json", nil
		})).To(BeEmpty())
	})

	It("skips a vault missing either half", func() {
		out := `[{"path":"/v/a","tasks_dir":""},{"path":"","tasks_dir":"25 Tasks"}]`
		Expect(openitems.ConfiguredTaskDirs(func() (string, error) { return out, nil })).To(BeEmpty())
	})
})
