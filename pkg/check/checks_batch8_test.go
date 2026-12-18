// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var spawnKeysTestAxes = [][2]string{
	{"maxSessionsSoft", "maxSessionsHard"},
	{"maxWorkerSoft", "maxWorkerHard"},
	{"maxHeadlessSoft", "maxHeadlessHard"},
	{"maxInteractiveSoft", "maxInteractiveHard"},
	{"maxManagersSoft", "maxManagersHard"},
	{"maxTopicManagersSoft", "maxTopicManagersHard"},
	{"maxGoalManagersSoft", "maxGoalManagersHard"},
}

var spawnKeysTestRenamed = [][2]string{
	{"maxWorkerSoft", "maxConcurrent"},
	{"maxWorkerHard", "maxConcurrentHard"},
	{"maxManagersSoft", "maxManagers"},
	{"maxSessionsSoft", "maxSessions"},
	{"maxHeadlessSoft", "maxHeadless"},
	{"maxInteractiveSoft", "maxInteractive"},
	{"maxTopicManagersSoft", "maxTopicManagers"},
	{"maxGoalManagersSoft", "maxGoalManagers"},
}

func spawnKeysAxesGo(pairs [][2]string) string {
	var b strings.Builder
	b.WriteString("package pkg\n\nvar axisKeys = map[string][2]string{\n")
	for i, p := range pairs {
		b.WriteString("	Axis" + itoa(i) + ": {\"" + p[0] + "\", \"" + p[1] + "\"},\n")
	}
	b.WriteString("}\n")
	return b.String()
}

func spawnKeysLimitsGo(renamed [][2]string, tags []string, foldCalls int) string {
	if tags == nil {
		for _, p := range spawnKeysTestAxes {
			tags = append(tags, p[0], p[1])
		}
		for _, r := range renamed {
			tags = append(tags, r[1])
		}
	}
	var b strings.Builder
	b.WriteString("package pkg\n\nvar renamedSpawnKeys = []struct{ current, legacy string }{\n")
	for _, r := range renamed {
		b.WriteString("	{\"" + r[0] + "\", \"" + r[1] + "\"},\n")
	}
	b.WriteString("}\n\ntype SpawnConfigFile struct {\n	Spawn struct {\n")
	for i, t := range tags {
		b.WriteString("		F" + itoa(i) + " json.RawMessage `json:\"" + t + "\"`\n")
	}
	b.WriteString("	} `json:\"spawn\"`\n}\n\nfunc load() {\n")
	for i := 0; i < foldCalls; i++ {
		b.WriteString("	f.applyLegacySpawnKeys(path)\n")
	}
	b.WriteString("}\n\nfunc (f *SpawnConfigFile) applyLegacySpawnKeys(path string) {\n}\n")
	return b.String()
}

func itoa(i int) string {
	if i < 10 {
		return string(rune('0' + i))
	}
	return string(rune('0'+i/10)) + string(rune('0'+i%10))
}

func spawnKeysFullSet() []string {
	var keys []string
	for _, p := range spawnKeysTestAxes {
		keys = append(keys, p[0], p[1])
	}
	for _, r := range spawnKeysTestRenamed {
		keys = append(keys, r[1])
	}
	return append(keys, spawnKeysNonAxis...)
}

func spawnKeysWriteJS(root string, keys []string) {
	body := "const KNOWN_SPAWN_KEYS = [\n"
	for i, k := range keys {
		body += "  '" + k + "'"
		if i < len(keys)-1 {
			body += ","
		}
		body += "\n"
	}
	body += "]\n"
	writeFixture(root, spawnKeysServerMode, body)
}

var _ = ginkgo.Describe("spawn-keys", func() {
	ginkgo.Describe("derived keys", func() {
		var root string
		ginkgo.BeforeEach(func() {
			root = ginkgo.GinkgoT().TempDir()
			writeFixture(root, "pkg/spawn_axes.go", spawnKeysAxesGo(spawnKeysTestAxes))
			writeFixture(root, "pkg/spawn_limits.go", spawnKeysLimitsGo(spawnKeysTestRenamed, nil, 1))
		})

		ginkgo.It("derives the full set", func() {
			axis, legacy, fail := spawnKeysDerived(root)
			gomega.Expect(fail).To(gomega.BeEmpty())
			gomega.Expect(axis).To(gomega.HaveLen(14))
			gomega.Expect(legacy).To(gomega.HaveLen(8))
		})

		ginkgo.It("fails loudly when the axisKeys block is missing", func() {
			writeFixture(root, "pkg/spawn_axes.go", "package pkg\n\nvar somethingElse = 1\n")
			_, _, fail := spawnKeysDerived(root)
			gomega.Expect(fail).To(gomega.ContainSubstring("no `var axisKeys` block"))
		})

		ginkgo.It("fails rather than comparing a partial set when the axis table is short", func() {
			writeFixture(root, "pkg/spawn_axes.go", spawnKeysAxesGo(spawnKeysTestAxes[:3]))
			_, _, fail := spawnKeysDerived(root)
			gomega.Expect(fail).To(gomega.ContainSubstring("expected 14"))
		})

		ginkgo.It("fails loudly when the renamedSpawnKeys block is missing", func() {
			writeFixture(root, "pkg/spawn_limits.go",
				"package pkg\n\nfunc (f *SpawnConfigFile) applyLegacySpawnKeys(p string) {}\n")
			_, _, fail := spawnKeysDerived(root)
			gomega.Expect(fail).To(gomega.ContainSubstring("no `var renamedSpawnKeys` block"))
		})

		ginkgo.It("fails when a renamed key has no json tag", func() {
			var tags []string
			for _, p := range spawnKeysTestAxes {
				tags = append(tags, p[0], p[1])
			}
			writeFixture(root, "pkg/spawn_limits.go", spawnKeysLimitsGo(spawnKeysTestRenamed, tags, 1))
			_, _, fail := spawnKeysDerived(root)
			gomega.Expect(fail).To(gomega.ContainSubstring("declares no json tag"))
		})

		ginkgo.It("fails when the legacy fold is defined but never called", func() {
			writeFixture(root, "pkg/spawn_limits.go", spawnKeysLimitsGo(spawnKeysTestRenamed, nil, 0))
			_, _, fail := spawnKeysDerived(root)
			gomega.Expect(fail).To(gomega.ContainSubstring("never calls it"))
		})
	})

	ginkgo.Describe("main", func() {
		var root, wrapper string
		var prev string
		var hadPrev bool

		ginkgo.BeforeEach(func() {
			root = ginkgo.GinkgoT().TempDir()
			wrapper = filepath.Join(root, "wrapper")
			writeFixture(wrapper, "pkg/spawn_axes.go", spawnKeysAxesGo(spawnKeysTestAxes))
			writeFixture(wrapper, "pkg/spawn_limits.go", spawnKeysLimitsGo(spawnKeysTestRenamed, nil, 1))
			prev, hadPrev = os.LookupEnv("CLAUDE_WRAPPER_SRC")
			gomega.Expect(os.Setenv("CLAUDE_WRAPPER_SRC", wrapper)).To(gomega.Succeed())
		})

		ginkgo.AfterEach(func() {
			if hadPrev {
				_ = os.Setenv("CLAUDE_WRAPPER_SRC", prev)
			} else {
				_ = os.Unsetenv("CLAUDE_WRAPPER_SRC")
			}
		})

		ginkgo.It("passes when the list matches", func() {
			spawnKeysWriteJS(root, spawnKeysFullSet())
			stdout, stderr, code := runCheck(runSpawnKeys, root)
			gomega.Expect(code).To(gomega.Equal(0), stderr)
			gomega.Expect(stdout).To(gomega.ContainSubstring("spawn-keys ok: 24 keys"))
		})

		ginkgo.It("fails naming a missing key", func() {
			var keys []string
			for _, k := range spawnKeysFullSet() {
				if k != "maxSessionsSoft" {
					keys = append(keys, k)
				}
			}
			spawnKeysWriteJS(root, keys)
			_, stderr, code := runCheck(runSpawnKeys, root)
			gomega.Expect(code).To(gomega.Equal(1))
			gomega.Expect(stderr).To(gomega.ContainSubstring("maxSessionsSoft"))
		})

		ginkgo.It("fails on a duplicate key", func() {
			spawnKeysWriteJS(root, append(spawnKeysFullSet(), "maxWorkerSoft"))
			_, stderr, code := runCheck(runSpawnKeys, root)
			gomega.Expect(code).To(gomega.Equal(1))
			gomega.Expect(stderr).To(gomega.ContainSubstring("more than once"))
		})

		ginkgo.It("fails on an unknown key", func() {
			spawnKeysWriteJS(root, append(spawnKeysFullSet(), "maxTypo"))
			_, stderr, code := runCheck(runSpawnKeys, root)
			gomega.Expect(code).To(gomega.Equal(1))
			gomega.Expect(stderr).To(gomega.ContainSubstring("maxTypo"))
		})

		ginkgo.It("skips loudly when no wrapper checkout is present", func() {
			// Point the env var at a directory with no pkg/spawn_axes.go and use a root
			// that has none either.
			bare := ginkgo.GinkgoT().TempDir()
			gomega.Expect(os.Setenv("CLAUDE_WRAPPER_SRC", filepath.Join(bare, "nope"))).To(gomega.Succeed())
			// The repo root candidate is the bare root; no sibling claude-wrapper there.
			spawnKeysWriteJS(bare, spawnKeysFullSet())
			_, stderr, code := runCheck(runSpawnKeys, bare)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(stderr).To(gomega.ContainSubstring("SKIP"))
		})
	})
})
