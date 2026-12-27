// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// Asserted against fixtures captured from `scripts/resolve-task-file.py` at
// claude-supervisor 77a383fe. The fixture tree is rebuilt here so the paths in the
// expectations are the same shape the capture saw.

type resolveFixture struct {
	Resolve []struct {
		In        string   `json:"in"`
		Path      string   `json:"path"`
		Ambiguous []string `json:"ambiguous"`
	} `json:"resolve"`
}

func loadResolveFixture() resolveFixture {
	raw, err := os.ReadFile("../testdata/leafport/resolve_task_file.json")
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var fixture resolveFixture
	gomega.Expect(json.Unmarshal(raw, &fixture)).To(gomega.Succeed())
	return fixture
}

func writeFixtureFile(root, rel string) {
	full := filepath.Join(root, rel)
	gomega.Expect(os.MkdirAll(filepath.Dir(full), 0o755)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(full, []byte("---\n---\n"), 0o600)).To(gomega.Succeed())
}

var _ = ginkgo.Describe("resolve task file", func() {
	var root string

	ginkgo.BeforeEach(func() {
		var err error
		root, err = os.MkdirTemp("", "leafport-vaults-")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		for _, rel := range []string{
			"vault-a/tasks/Alpha.md",
			"vault-a/tasks/Gamma Task.md",
			"vault-a/tasks/Some Long Goal Name Here And Then Some.md",
			"vault-a/goals/Goal One.md",
			"vault-a/goals/Some Long Goal Name Here.md",
			"vault-b/tasks/Alpha.md",
			"vault-b/tasks/Delta.md",
		} {
			writeFixtureFile(root, rel)
		}
	})

	ginkgo.AfterEach(func() {
		gomega.Expect(os.RemoveAll(root)).To(gomega.Succeed())
	})

	ginkgo.It("resolves every captured name the same way the Python does", func() {
		fixture := loadResolveFixture()
		gomega.Expect(fixture.Resolve).NotTo(gomega.BeEmpty())

		vaults := []VaultRef{
			{Path: filepath.Join(root, "vault-a"), TasksDir: "tasks", GoalsDir: "goals"},
			{Path: filepath.Join(root, "vault-b"), TasksDir: "tasks", GoalsDir: ""},
		}

		for _, row := range fixture.Resolve {
			path, ambiguous := Resolve(row.In, vaults)

			gotPath := ""
			if path != "" {
				rel, err := filepath.Rel(root, path)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				gotPath = rel
			}
			gotAmbiguous := make([]string, 0, len(ambiguous))
			for _, candidate := range ambiguous {
				rel, err := filepath.Rel(root, candidate)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				gotAmbiguous = append(gotAmbiguous, rel)
			}
			sort.Strings(gotAmbiguous)

			gomega.Expect(gotPath).To(gomega.Equal(row.Path), "name %q", row.In)
			gomega.Expect(gotAmbiguous).To(gomega.Equal(row.Ambiguous), "name %q", row.In)
		}
	})
})

// The rule cases the deleted `test_resolve_task_file.py` pinned. They are kept here
// rather than in the captured fixture because each one needs a tree SHAPE the capture
// never had (a directory named like a page, an attachment sharing a title's prefix, two
// titles under one prefix) — and a fixture row cannot express "this must not resolve".
var _ = ginkgo.Describe("resolve task file — the rule the Python pinned", func() {
	const longTitle = "A Renamed Task's Session Becomes Unaddressable, Because the Registry " +
		"Name Is Write-Once and the Title Is Not"
	const truncated = "⚙ A Renamed Task's Session Becomes Unaddressable"

	var root string
	var vaults []VaultRef

	ginkgo.BeforeEach(func() {
		var err error
		root, err = os.MkdirTemp("", "leafport-rules-")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		for _, rel := range []string{
			"25 Tasks/" + longTitle + ".md",
			"25 Tasks/" + longTitle + ".png",
			"25 Tasks/" + longTitle + ".md.gpg",
			"25 Tasks/boss of nothing in particular.md",
			"25 Tasks/Notes.md",
			"25 Tasks/- Notes.md",
			"25 Tasks/Shared Prefix That Is Long Enough One.md",
			"25 Tasks/Shared Prefix That Is Long Enough Two.md",
			"25 Tasks/Some Task.md",
			"25 Tasks/Some Task And A Much Longer Suffix.md",
			"25 Tasks/BRO-22032 MDM Merge of Parties based on names.md",
			"24 Goals/BRO-22032 MDM Merge of Parties Based on Names.md",
		} {
			full := filepath.Join(root, rel)
			gomega.Expect(os.MkdirAll(filepath.Dir(full), 0o755)).To(gomega.Succeed())
			gomega.Expect(os.WriteFile(full, []byte("---\n---\n"), 0o600)).To(gomega.Succeed())
		}
		// A DIRECTORY whose name is a page name: it must not resolve, because a caller
		// that got it would run `grep` and `date -r` against a directory.
		gomega.Expect(os.MkdirAll(filepath.Join(root, "25 Tasks", "Directory Named Like A Task.md"), 0o755)).
			To(gomega.Succeed())

		vaults = []VaultRef{{Path: root, TasksDir: "25 Tasks", GoalsDir: "24 Goals"}}
	})

	ginkgo.AfterEach(func() {
		gomega.Expect(os.RemoveAll(root)).To(gomega.Succeed())
	})

	path := func(rel string) string { return filepath.Join(root, rel) }

	ginkgo.It("resolves a truncated registry name to its full title", func() {
		got, candidates := Resolve(truncated, vaults)
		gomega.Expect(got).To(gomega.Equal(path("25 Tasks/" + longTitle + ".md")))
		gomega.Expect(candidates).To(gomega.BeEmpty())
	})

	ginkgo.It("does not read a short name as a truncation, because the floor is 20 runes", func() {
		got, _ := Resolve("boss", vaults)
		gomega.Expect(got).To(gomega.BeEmpty())
	})

	ginkgo.It("keeps the exact tier exact, so a decorated filename is not folded into its twin", func() {
		got, candidates := Resolve("Notes", vaults)
		gomega.Expect(got).To(gomega.Equal(path("25 Tasks/Notes.md")))
		gomega.Expect(candidates).To(gomega.BeEmpty())
	})

	ginkgo.It("does not read a non-markdown attachment as a truncation", func() {
		// Same title, `.png` instead of `.md`: the prefix tier requires the `.md` suffix.
		got, _ := Resolve(truncated, vaults)
		gomega.Expect(got).To(gomega.Equal(path("25 Tasks/"+longTitle+".md")),
			"the .png is excluded, and the .md still resolves")
	})

	ginkgo.It("does not read a sibling suffix after .md as a truncation", func() {
		// `….md.gpg` starts with the stem and contains `.md`, but does not END in it.
		got, _ := Resolve(truncated, vaults)
		gomega.Expect(got).To(gomega.Equal(path("25 Tasks/" + longTitle + ".md")))
	})

	ginkgo.It("resolves nothing for an ambiguous truncation, and names both candidates", func() {
		got, candidates := Resolve("Shared Prefix That Is Long Enough", vaults)
		gomega.Expect(got).To(gomega.BeEmpty())
		gomega.Expect(candidates).To(gomega.ConsistOf(
			path("25 Tasks/Shared Prefix That Is Long Enough One.md"),
			path("25 Tasks/Shared Prefix That Is Long Enough Two.md"),
		))
	})

	ginkgo.It("never lets a prefix hit displace an exact one", func() {
		got, _ := Resolve("Some Task", vaults)
		gomega.Expect(got).To(gomega.Equal(path("25 Tasks/Some Task.md")))
	})

	ginkgo.It("resolves a task ahead of a same-named goal in one vault, without an ambiguity", func() {
		got, candidates := Resolve("BRO-22032 MDM Merge of Parties based on names", vaults)
		gomega.Expect(got).To(gomega.Equal(path("25 Tasks/BRO-22032 MDM Merge of Parties based on names.md")))
		gomega.Expect(candidates).To(gomega.BeEmpty())
	})

	ginkgo.It("does not resolve a directory that is named like a page", func() {
		got, _ := Resolve("Directory Named Like A Task", vaults)
		gomega.Expect(got).To(gomega.BeEmpty())
	})

	ginkgo.It("resolves a symlinked page as a regular file and ignores a symlink to a directory", func() {
		gomega.Expect(os.Symlink(
			filepath.Join(root, "25 Tasks", "Some Task.md"),
			filepath.Join(root, "25 Tasks", "Linked Task.md"),
		)).To(gomega.Succeed())
		gomega.Expect(os.Symlink(
			filepath.Join(root, "25 Tasks"),
			filepath.Join(root, "25 Tasks", "Linked Dir.md"),
		)).To(gomega.Succeed())

		got, candidates := Resolve("Linked Task", vaults)
		gomega.Expect(got).To(gomega.Equal(path("25 Tasks/Linked Task.md")))
		gomega.Expect(candidates).To(gomega.BeEmpty())

		got, _ = Resolve("Linked Dir", vaults)
		gomega.Expect(got).To(gomega.BeEmpty(), "a symlink to a directory is not a page")
	})

	ginkgo.It("announces only the tasks tier when that tier is ambiguous, never the goals", func() {
		// The tier condition is `not tasks`, not "tasks had no unique hit": a caller given
		// a goal path here would attribute the session to the wrong page entirely. The
		// ambiguity needs two VAULTS — two files in one folder cannot share a name.
		second, err := os.MkdirTemp("", "leafport-rules-b-")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		ginkgo.DeferCleanup(func() { gomega.Expect(os.RemoveAll(second)).To(gomega.Succeed()) })

		for _, pair := range [][2]string{
			{filepath.Join(root, "25 Tasks", "Collide.md"), "---\n---\n"},
			{filepath.Join(root, "24 Goals", "Collide.md"), "---\n---\n"},
			{filepath.Join(second, "25 Tasks", "Collide.md"), "---\n---\n"},
		} {
			gomega.Expect(os.MkdirAll(filepath.Dir(pair[0]), 0o755)).To(gomega.Succeed())
			gomega.Expect(os.WriteFile(pair[0], []byte(pair[1]), 0o600)).To(gomega.Succeed())
		}

		got, candidates := Resolve("Collide", []VaultRef{
			{Path: root, TasksDir: "25 Tasks", GoalsDir: "24 Goals"},
			{Path: second, TasksDir: "25 Tasks", GoalsDir: "24 Goals"},
		})
		gomega.Expect(got).To(gomega.BeEmpty())
		gomega.Expect(candidates).To(gomega.ConsistOf(
			path("25 Tasks/Collide.md"),
			filepath.Join(second, "25 Tasks", "Collide.md"),
		), "the goal must not be announced for an ambiguous tasks tier")
	})

	ginkgo.It("skips a vault that configures no folder, rather than probing its root", func() {
		got, _ := Resolve("Notes", []VaultRef{{Path: root}})
		gomega.Expect(got).To(gomega.BeEmpty())
	})

	ginkgo.It("refuses an absolute or ..-bearing folder, so a vault cannot probe outside itself", func() {
		for _, folder := range []string{"/etc", "../elsewhere"} {
			got, _ := Resolve("Notes", []VaultRef{{Path: root, TasksDir: folder}})
			gomega.Expect(got).To(gomega.BeEmpty(), "tasks_dir %q must be refused", folder)
		}
	})
})

// The listing budget: `resolve-task-file --stdin` resolves a whole batch of names in
// one call, so each task and goal folder must be listed once per call and an unmatched
// entry must never be statted for every name. Measured on the 215-name list before the
// fix: 20 ReadDirs, 10 archive walks and 73,335 stats per name.
var _ = ginkgo.Describe("resolve task file — folder listing budget", func() {
	const fillerCount = 60

	var root string
	var vaults []VaultRef
	var readCounts, walkCounts, statCounts map[string]int
	var totalStats int

	names := []string{
		"Alpha", "Delta", "Goal One", "Shared Goal", "Archived Task",
		"Gamma Task", "Some Long Task Name That Needs The Prefix", "No Such Task At All",
		"Alpha", "Delta", "Goal One", "No Such Task At All",
	}

	ginkgo.BeforeEach(func() {
		var err error
		root, err = os.MkdirTemp("", "leafport-list-once-")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		for _, rel := range []string{
			"vault-a/tasks/Alpha.md",
			"vault-a/tasks/Gamma Task.md",
			"vault-a/tasks/Some Long Task Name That Needs The Prefix Tier.md",
			"vault-a/tasks/archive/2026/12/01/Archived Task.md",
			"vault-a/goals/Goal One.md",
			"vault-b/tasks/Delta.md",
			"vault-b/goals/Shared Goal.md",
		} {
			writeFixtureFile(root, rel)
		}
		for i := 0; i < fillerCount; i++ {
			writeFixtureFile(root, filepath.Join("vault-a/tasks", "Filler "+string(rune('A'+i%26))+string(rune('0'+i/26))+".md"))
		}
		gomega.Expect(os.MkdirAll(filepath.Join(root, "vault-a/tasks/Directory Named Like A Task.md"), 0o755)).
			To(gomega.Succeed())

		vaults = []VaultRef{
			{Path: filepath.Join(root, "vault-a"), TasksDir: "tasks", GoalsDir: "goals"},
			{Path: filepath.Join(root, "vault-b"), TasksDir: "tasks", GoalsDir: "goals"},
		}
		readCounts, walkCounts, statCounts, totalStats = map[string]int{}, map[string]int{}, map[string]int{}, 0
		previousRead, previousWalk, previousStat := resolveReadDir, resolveWalkDir, resolveStat
		resolveReadDir = func(name string) ([]os.DirEntry, error) {
			readCounts[name]++
			return os.ReadDir(name)
		}
		resolveWalkDir = func(name string, fn fs.WalkDirFunc) error {
			walkCounts[name]++
			return filepath.WalkDir(name, fn)
		}
		resolveStat = func(name string) (os.FileInfo, error) {
			statCounts[name]++
			totalStats++
			return os.Stat(name)
		}
		ginkgo.DeferCleanup(func() {
			resolveReadDir, resolveWalkDir, resolveStat = previousRead, previousWalk, previousStat
			gomega.Expect(os.RemoveAll(root)).To(gomega.Succeed())
		})
	})

	ginkgo.It("lists each task and goal folder once for a multi-name input, and stats no unmatched entry", func() {
		index := NewResolveIndex(vaults)
		for _, name := range names {
			index.Resolve(name)
		}

		gomega.Expect(readCounts).NotTo(gomega.BeEmpty())
		for folder, count := range readCounts {
			gomega.Expect(count).To(gomega.Equal(1), "folder %s was listed %d times", folder, count)
		}
		for folder, count := range walkCounts {
			gomega.Expect(count).To(gomega.Equal(1), "archive %s was walked %d times", folder, count)
		}
		// A matched entry is statted; the 60 unmatched filler pages are not, so the
		// file-check count stays proportional to the matches, not to entries × names.
		gomega.Expect(totalStats).To(gomega.BeNumerically("<=", 4*len(names)),
			"stat calls must not scale with folder entries × names")
		gomega.Expect(statCounts[filepath.Join(root, "vault-a/tasks", "Filler A0.md")]).
			To(gomega.Equal(0), "an unmatched filler page is never statted")
	})

	ginkgo.It("lists each folder at most once for a single-name Resolve too", func() {
		for _, name := range names {
			readCounts, walkCounts, statCounts, totalStats = map[string]int{}, map[string]int{}, map[string]int{}, 0
			Resolve(name, vaults)
			for folder, count := range readCounts {
				gomega.Expect(count).To(gomega.Equal(1), "name %q listed %s %d times", name, folder, count)
			}
			for folder, count := range walkCounts {
				gomega.Expect(count).To(gomega.Equal(1), "name %q walked %s %d times", name, folder, count)
			}
			gomega.Expect(totalStats).To(gomega.BeNumerically("<=", 4),
				"name %q made %d stat calls", name, totalStats)
		}
	})
})
