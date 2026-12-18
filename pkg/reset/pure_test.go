// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package reset_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/reset"
)

func TestReset(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "reset helpers")
}

var _ = ginkgo.Describe("the reset helpers", func() {
	ginkgo.It("slugs and reads members the way the Python did", func() {
		data, err := os.ReadFile(filepath.Join("testdata", "pure.json"))
		gomega.Expect(err).To(gomega.BeNil())
		var fixture struct {
			Slug []struct {
				In  string `json:"in"`
				Out string `json:"out"`
			} `json:"slug"`
			MembersOf []struct {
				Name string   `json:"name"`
				Page string   `json:"page"`
				Out  []string `json:"out"`
			} `json:"members_of"`
		}
		gomega.Expect(json.Unmarshal(data, &fixture)).To(gomega.BeNil())
		gomega.Expect(fixture.Slug).NotTo(gomega.BeEmpty())
		gomega.Expect(fixture.MembersOf).NotTo(gomega.BeEmpty())

		// ⚠️ Assert the spread before trusting the loop: a fixture whose every expectation is
		// the same value passes against a port that returns that constant.
		distinct := map[string]struct{}{}
		for _, c := range fixture.Slug {
			distinct[c.Out] = struct{}{}
			gomega.Expect(reset.Slug(c.In)).To(gomega.Equal(c.Out), "slug(%q)", c.In)
		}
		gomega.Expect(len(distinct)).To(gomega.BeNumerically(">", 1), "the slug fixture must not be constant")

		memberSpread := map[int]struct{}{}
		for _, c := range fixture.MembersOf {
			memberSpread[len(c.Out)] = struct{}{}
			got := reset.MembersOfText(c.Page)
			if len(c.Out) == 0 {
				gomega.Expect(got).To(gomega.BeEmpty(), "members_of(%s)", c.Name)
				continue
			}
			gomega.Expect(got).To(gomega.Equal(c.Out), "members_of(%s)", c.Name)
		}
		gomega.Expect(len(memberSpread)).To(gomega.BeNumerically(">", 1), "the members_of fixture must not be constant")
	})

	ginkgo.It("keeps ### notes inside the section but stops at ##", func() {
		text := "## Goals\n- [[A]]\n### note\n- [[B]]\n## End\n- [[C]]\n"
		gomega.Expect(reset.MembersOfText(text)).To(gomega.Equal([]string{"A", "B"}))
	})
})

var _ = ginkgo.Describe("the reset I/O helpers", func() {
	ginkgo.It("reads JSON as an empty object on every failure", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(reset.ReadJSON(filepath.Join(dir, "absent.json"))).To(gomega.BeEmpty())

		bad := filepath.Join(dir, "bad.json")
		gomega.Expect(os.WriteFile(bad, []byte("not json"), 0o644)).To(gomega.BeNil())
		gomega.Expect(reset.ReadJSON(bad)).To(gomega.BeEmpty())

		arr := filepath.Join(dir, "arr.json")
		gomega.Expect(os.WriteFile(arr, []byte("[1,2]"), 0o644)).To(gomega.BeNil())
		gomega.Expect(reset.ReadJSON(arr)).To(gomega.BeEmpty())

		good := filepath.Join(dir, "good.json")
		gomega.Expect(os.WriteFile(good, []byte(`{"digest":"x"}`), 0o644)).To(gomega.BeNil())
		gomega.Expect(reset.ReadJSON(good)["digest"]).To(gomega.Equal("x"))
	})

	ginkgo.It("writes JSON atomically and round-trips it", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "nested", "state.json")
		gomega.Expect(reset.WriteJSON(path, map[string]any{"digest": "reset-1"})).To(gomega.BeNil())
		gomega.Expect(reset.ReadJSON(path)["digest"]).To(gomega.Equal("reset-1"))
		_, err := os.Stat(path + ".tmp")
		gomega.Expect(os.IsNotExist(err)).To(gomega.BeTrue(), "the tmp file must not survive")
	})

	ginkgo.It("resolves a topic page before a goal page", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.MkdirAll(filepath.Join(dir, "23 Topics"), 0o755)).To(gomega.BeNil())
		gomega.Expect(os.MkdirAll(filepath.Join(dir, "24 Goals"), 0o755)).To(gomega.BeNil())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "23 Topics", "Both.md"), []byte("x"), 0o644)).To(gomega.BeNil())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "24 Goals", "Both.md"), []byte("x"), 0o644)).To(gomega.BeNil())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "24 Goals", "Only Goal.md"), []byte("x"), 0o644)).To(gomega.BeNil())

		cfg := reset.VaultConfig{Path: dir, TopicsDir: "23 Topics", GoalsDir: "24 Goals"}
		branch, _ := reset.PageFor("Both", cfg)
		gomega.Expect(branch).To(gomega.Equal("topic"), "a name in both resolves to the topic")
		branch, _ = reset.PageFor("Only Goal", cfg)
		gomega.Expect(branch).To(gomega.Equal("goal"))
		branch, path := reset.PageFor("Absent", cfg)
		gomega.Expect(branch).To(gomega.BeEmpty())
		gomega.Expect(path).To(gomega.BeEmpty())
	})

	ginkgo.It("reads the task status from the frontmatter only", func() {
		dir := ginkgo.GinkgoT().TempDir()
		page := filepath.Join(dir, "t.md")
		gomega.Expect(os.WriteFile(page, []byte("---\nstatus: in_progress\nphase: execution\n---\nbody\n"), 0o644)).To(gomega.BeNil())
		gomega.Expect(reset.TaskStatus(page)).To(gomega.Equal("in_progress"))

		quoted := filepath.Join(dir, "q.md")
		gomega.Expect(os.WriteFile(quoted, []byte("---\ntitle: x\n---\n# Progress\nstatus: completed\n"), 0o644)).To(gomega.BeNil())
		gomega.Expect(reset.TaskStatus(quoted)).To(gomega.BeEmpty(), "a status in Progress is not the task's state")
	})
})

var _ = ginkgo.Describe("the digest reset", func() {
	now := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)

	ginkgo.It("reports an absent digest without writing", func() {
		dir := ginkgo.GinkgoT().TempDir()
		lines, err := reset.ResetDigest(dir, "Some Topic", "private-personal", false, now)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(lines).To(gomega.HaveLen(2))
		gomega.Expect(lines[1]).To(gomega.ContainSubstring("first-run full sweep"))
	})

	ginkgo.It("resets the digest and keeps busy_since", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := reset.DigestPath(dir, "Some Topic", "private-personal")
		gomega.Expect(reset.WriteJSON(path, map[string]any{
			"digest":     "old-digest",
			"busy_since": map[string]any{"a": 1, "b": 2},
		})).To(gomega.BeNil())

		lines, err := reset.ResetDigest(dir, "Some Topic", "private-personal", false, now)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(lines).To(gomega.HaveLen(3))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("old-digest"))
		gomega.Expect(lines[2]).To(gomega.ContainSubstring("(2 entries)"))

		data := reset.ReadJSON(path)
		gomega.Expect(data["digest"]).To(gomega.Equal("reset-2026-12-13T18:00:00+00:00"))
		gomega.Expect(data["busy_since"]).NotTo(gomega.BeNil(), "busy_since must be kept")
	})

	ginkgo.It("does not write on a dry run but reports the same value", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := reset.DigestPath(dir, "Some Topic", "private-personal")
		gomega.Expect(reset.WriteJSON(path, map[string]any{"digest": "old"})).To(gomega.BeNil())

		lines, err := reset.ResetDigest(dir, "Some Topic", "private-personal", true, now)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(lines[1]).To(gomega.ContainSubstring("dry-run, not written"))
		gomega.Expect(reset.ReadJSON(path)["digest"]).To(gomega.Equal("old"), "a dry run must not write")
	})
})

var _ = ginkgo.Describe("VaultConfigByName", func() {
	ginkgo.It("matches the name case-insensitively", func() {
		out := `[{"name":"Personal","path":"/v/p"},{"name":"Work","path":"/v/w"}]`
		cfg, err := reset.VaultConfigByName("personal", func() (string, error) { return out, nil })
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(cfg).NotTo(gomega.BeNil())
		gomega.Expect(cfg.Path).To(gomega.Equal("/v/p"))
	})

	ginkgo.It("returns an error on failure and nil for an absent vault", func() {
		cfg, err := reset.VaultConfigByName("x", func() (string, error) {
			return "", errors.New("vault-cli absent")
		})
		gomega.Expect(err).NotTo(gomega.BeNil(), "a failed lookup must not read as 'no such vault'")
		gomega.Expect(cfg).To(gomega.BeNil())
		cfg, err = reset.VaultConfigByName("x", func() (string, error) {
			return "not json", nil
		})
		gomega.Expect(err).NotTo(gomega.BeNil())
		gomega.Expect(cfg).To(gomega.BeNil())
		cfg, err = reset.VaultConfigByName("missing", func() (string, error) {
			return `[{"name":"Other"}]`, nil
		})
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(cfg).To(gomega.BeNil())
	})
})

var _ = ginkgo.Describe("Revalidate", func() {
	deps := func(items []any, dirs []string, exists func(string) bool, saved *bool) reset.RevalidateDeps {
		return reset.RevalidateDeps{
			Load: func(string) (map[string]any, error) {
				return map[string]any{"session_id": "s", "items": items}, nil
			},
			Save:     func(map[string]any) error { *saved = true; return nil },
			TaskDirs: func() []string { return dirs },
			Exists:   exists,
			Now:      func() string { return "T" },
		}
	}

	ginkgo.It("closes an open entry whose task reads completed", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "Done.md")
		gomega.Expect(os.WriteFile(path, []byte("---\nstatus: completed\n---\n"), 0o644)).To(gomega.BeNil())
		items := []any{map[string]any{"id": "a", "kind": "asked-of-me", "state": "open", "task": "Done"}}
		saved := false
		lines, err := reset.Revalidate("s", false, deps(items, []string{dir}, func(string) bool { return true }, &saved))
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(saved).To(gomega.BeTrue())
		gomega.Expect(lines[1]).To(gomega.ContainSubstring("CLOSED"))
	})

	ginkgo.It("says dirs-not-searchable, never file-not-found, for unknown", func() {
		items := []any{map[string]any{"id": "a", "kind": "asked-of-me", "state": "open", "task": "X"}}
		saved := false
		lines, err := reset.Revalidate("s", false, deps(items, nil, func(string) bool { return false }, &saved))
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(lines[1]).To(gomega.ContainSubstring("task dirs not searchable"),
			"unknown and unresolvable send the operator to different places")
		gomega.Expect(lines[1]).NotTo(gomega.ContainSubstring("not found"))
	})

	ginkgo.It("does not write on a dry run", func() {
		items := []any{map[string]any{"id": "a", "kind": "asked-of-me", "state": "open", "task": "X"}}
		saved := false
		lines, err := reset.Revalidate("s", true, deps(items, nil, func(string) bool { return false }, &saved))
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(saved).To(gomega.BeFalse(), "dry-run must not write")
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("dry-run, not written"))
	})
})

var _ = ginkgo.Describe("ResolveSubject", func() {
	pages := map[string][2]string{
		"Real Topic": {"topic", "/v/23 Topics/Real Topic.md"},
	}
	pageFor := func(subject string) (string, string) {
		if p, ok := pages[subject]; ok {
			return p[0], p[1]
		}
		return "", ""
	}

	ginkgo.It("picks the first candidate with a real page", func() {
		res, ok := reset.ResolveSubject(reset.SubjectDeps{
			Explicit: "Ghost", ExplicitFrom: "flag",
			SessionSubject: "Real Topic",
			PageFor:        pageFor,
		})
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(res.Subject).To(gomega.Equal("Real Topic"))
		gomega.Expect(res.Source).To(gomega.Equal("session"))
	})

	ginkgo.It("never treats the last-file subject as a candidate", func() {
		// ⚠️ If `Held` became a candidate, reset would keep resetting whatever it reset
		// last time instead of what the session is on.
		res, ok := reset.ResolveSubject(reset.SubjectDeps{
			Held: "Real Topic", HeldLabel: "last-personal.json",
			PageFor: pageFor,
		})
		gomega.Expect(ok).To(gomega.BeFalse(), "Held must not be chosen")
		gomega.Expect(res.Subject).To(gomega.BeEmpty())
		joined := ""
		for _, line := range res.Lines {
			joined += line
		}
		gomega.Expect(joined).To(gomega.ContainSubstring("skipped"))
		gomega.Expect(joined).To(gomega.ContainSubstring("reset never reads it"))
	})

	ginkgo.It("reports miss before a winner and unused after", func() {
		res, _ := reset.ResolveSubject(reset.SubjectDeps{
			Explicit: "Ghost", ExplicitFrom: "flag",
			SessionSubject: "Real Topic",
			PaneName:       "●  Some Other",
			PageFor:        pageFor,
		})
		gomega.Expect(res.Lines[0]).To(gomega.ContainSubstring("miss"))
		gomega.Expect(res.Lines[1]).To(gomega.ContainSubstring("used"))
		gomega.Expect(res.Lines[2]).To(gomega.ContainSubstring("unused"))
	})
})

var _ = ginkgo.Describe("GoalNames and TrackedSet", func() {
	ginkgo.It("normalises the row's raw goals entries to goal names", func() {
		got := reset.GoalNames([]string{
			"[[Real Goal]]",
			"Bare Goal",
			"'[[Bob''s goal]]'",
			"[[Aliased Goal|alias]]",
			"[[Heading Goal#heading]]",
			"[[Real Goal]]",
			"[]",
			"",
		})
		gomega.Expect(got).To(gomega.Equal([]string{
			"Real Goal", "Bare Goal", "Bob's goal", "Aliased Goal", "Heading Goal",
		}))
	})

	ginkgo.It("reads only the row's goals, never a goals: quoted in the body", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.WriteFile(
			filepath.Join(dir, "Real.md"),
			[]byte("---\ngoals:\n  - [[Real Goal]]\n---\n\n# Progress\n\n- quoted: goals: [[Fake Goal]]\n"),
			0o644,
		)).To(gomega.BeNil())
		rows := []reset.TaskRow{
			{Name: "Real", Goals: []string{"[[Real Goal]]"}},
			{Name: "Other", Goals: []string{"[[Other Goal]]"}},
		}
		deps := reset.TrackedDeps{
			MembersOf: func(string) ([]string, error) { return nil, nil },
			TaskRows:  func() ([]reset.TaskRow, error) { return rows, nil },
		}
		lines, err := reset.TrackedSet("Real Goal", "goal", "", reset.VaultConfig{Path: dir}, deps)
		gomega.Expect(err).To(gomega.BeNil())
		joined := strings.Join(lines, "\n")
		gomega.Expect(joined).To(gomega.ContainSubstring("Real"))
		gomega.Expect(joined).NotTo(gomega.ContainSubstring("Other"))

		lines, err = reset.TrackedSet("Fake Goal", "goal", "", reset.VaultConfig{Path: dir}, deps)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(strings.Join(lines, "\n")).NotTo(gomega.ContainSubstring("Real"),
			"a goals: line inside a Progress entry is not a declaration")
	})

	ginkgo.It("joins a task by its row goals, not only by name", func() {
		dir := ginkgo.GinkgoT().TempDir()
		rows := []reset.TaskRow{
			{Name: "Member"},
			{Name: "ViaGoal", Goals: []string{"[[Member]]"}},
			{Name: "Other"},
		}
		lines, err := reset.TrackedSet("Member", "goal", "", reset.VaultConfig{Path: dir},
			reset.TrackedDeps{
				MembersOf: func(string) ([]string, error) { return nil, nil },
				TaskRows:  func() ([]reset.TaskRow, error) { return rows, nil },
			})
		gomega.Expect(err).To(gomega.BeNil())
		joined := strings.Join(lines, "\n")
		gomega.Expect(joined).To(gomega.ContainSubstring("Member"),
			"a task NAMED after the subject is tracked directly")
		gomega.Expect(joined).To(gomega.ContainSubstring("ViaGoal"),
			"a task declaring the member in goals: is tracked too")
		gomega.Expect(joined).NotTo(gomega.ContainSubstring("Other"))
	})

	ginkgo.It("takes the task goals from the vault-api rows over a disagreeing page on disk", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.WriteFile(
			filepath.Join(dir, "ViaGoal.md"),
			[]byte("---\ngoals:\n  - [[Member]]\n---\n"),
			0o644,
		)).To(gomega.BeNil())
		// The row declares no goal while the disk page does: the row wins.
		lines, err := reset.TrackedSet("Member", "goal", "", reset.VaultConfig{Path: dir},
			reset.TrackedDeps{
				MembersOf: func(string) ([]string, error) { return nil, nil },
				TaskRows:  func() ([]reset.TaskRow, error) { return []reset.TaskRow{{Name: "ViaGoal"}}, nil },
			})
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(strings.Join(lines, "\n")).NotTo(gomega.ContainSubstring("ViaGoal"))

		// The row declares the goal while no page exists on disk: the row wins.
		lines, err = reset.TrackedSet("Member", "goal", "", reset.VaultConfig{Path: dir},
			reset.TrackedDeps{
				MembersOf: func(string) ([]string, error) { return nil, nil },
				TaskRows: func() ([]reset.TaskRow, error) {
					return []reset.TaskRow{{Name: "ClientOnly", Goals: []string{"[[Member]]"}}}, nil
				},
			})
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(strings.Join(lines, "\n")).To(gomega.ContainSubstring("ClientOnly"))
	})

	ginkgo.It("returns an error when the task rows cannot be read", func() {
		lines, err := reset.TrackedSet("Member", "goal", "", reset.VaultConfig{},
			reset.TrackedDeps{
				MembersOf: func(string) ([]string, error) { return nil, nil },
				TaskRows: func() ([]reset.TaskRow, error) {
					return nil, errors.New("vault-api unavailable")
				},
			})
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(lines).To(gomega.BeNil())
	})

	ginkgo.It("answers an empty row set for a registered vault as no tasks", func() {
		lines, err := reset.TrackedSet("Member", "goal", "", reset.VaultConfig{},
			reset.TrackedDeps{
				MembersOf: func(string) ([]string, error) { return nil, nil },
				TaskRows:  func() ([]reset.TaskRow, error) { return nil, nil },
			})
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(strings.Join(lines, "\n")).To(gomega.ContainSubstring("tracked  0 tasks"))
	})
})

var _ = ginkgo.Describe("Main", func() {
	base := func(out *bytes.Buffer, resolved bool) reset.MainDeps {
		return reset.MainDeps{
			Stdout: out, Stderr: &bytes.Buffer{},
			SessionID:  "abcdef123456",
			ReadState:  func(string) map[string]any { return map[string]any{"vault": "V"} },
			WriteState: func(string, map[string]any) error { return nil },
			VaultConfig: func(string) (*reset.VaultConfig, error) {
				return &reset.VaultConfig{Name: "V", Path: "/v"}, nil
			},
			Resolve: func(string, string, bool, reset.VaultConfig) (reset.Resolved, bool) {
				if !resolved {
					return reset.Resolved{Lines: []string{"  miss     explicit: Ghost"}}, false
				}
				return reset.Resolved{
					Subject: "S", Branch: "goal", Page: "/v/24 Goals/S.md", Source: "explicit",
					Lines: []string{"  used     explicit: S"},
				}, true
			},
			Digest:     func(string, string, bool) ([]string, error) { return []string{"digest"}, nil },
			Revalidate: func(string, bool) ([]string, error) { return []string{"reval"}, nil },
			Tracked:    func(string, string, string, reset.VaultConfig) ([]string, error) { return []string{"tracked"}, nil },
			StateDir:   func() string { return "/tmp/state" },
			Now:        func() string { return "T" },
		}
	}

	ginkgo.It("returns 3 when no subject resolves, distinct from a failure", func() {
		var out bytes.Buffer
		gomega.Expect(reset.Main(nil, base(&out, false))).To(gomega.Equal(3),
			"exit 3 means 'pass a subject', not 'something broke'")
		gomega.Expect(out.String()).To(gomega.ContainSubstring("No subject resolves"))
	})

	ginkgo.It("runs all four steps when a subject resolves", func() {
		var out bytes.Buffer
		gomega.Expect(reset.Main(nil, base(&out, true))).To(gomega.Equal(0))
		for _, step := range []string{"1. subject", "2. sweep-gate digest", "3. ledger re-validation", "4. tracked set"} {
			gomega.Expect(out.String()).To(gomega.ContainSubstring(step))
		}
	})

	ginkgo.It("refuses without a session id", func() {
		var out bytes.Buffer
		d := base(&out, true)
		d.SessionID = ""
		// ⚠️ 1, not 2: the Python's `sys.exit("error: …")` exits 1. My first spec
		// asserted 2 from memory, and the SC2 diff against the real Python corrected it.
		gomega.Expect(reset.Main(nil, d)).To(gomega.Equal(1))
	})
})
