// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package topiccandidates_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/topiccandidates"
)

func TestTopicCandidates(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Topic Candidates Suite")
}

// dataDir holds the goldens captured from the Python reader before it was deleted: a topics dir (one resolvable, one not) and the Python's exact
// stdout, stderr and exit code.
const dataDir = "../../scripts/tests/testdata/topic-candidates"

const vaultPlaceholder = "{{vault}}"

// fixedWiring answers every edge from a map, so a test can state the verdicts it
// means to exercise.
func fixedWiring(reasons map[string]string, ladder func(string) string) topiccandidates.Wiring {
	return topiccandidates.Wiring{
		Resolve: func(_, explicit string) (string, string) { return explicit, "" },
		Bind: func(_, _ string) (topiccandidates.VerdictFunc, topiccandidates.LadderFunc) {
			return func(subject string) string { return reasons[subject] }, ladder
		},
	}
}

// run invokes the command over `wiring`.
func run(wiring topiccandidates.Wiring, argv ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := topiccandidates.Run(argv, &out, &errOut, wiring)
	return code, out.String(), errOut.String()
}

var _ = ginkgo.Describe("Candidates", func() {
	writeVault := func(files map[string]string) string {
		dir := ginkgo.GinkgoT().TempDir()
		topics := filepath.Join(dir, "Topics")
		gomega.Expect(os.MkdirAll(topics, 0o700)).To(gomega.Succeed())
		for name, content := range files {
			gomega.Expect(os.WriteFile(filepath.Join(topics, name), []byte(content), 0o600)).
				To(gomega.Succeed())
		}
		return dir
	}

	ginkgo.It("selects every page whose verdict is not loop-stopped", func() {
		vault := writeVault(map[string]string{"A.md": "x", "B.md": "x", "C.md": "x"})
		reasons := map[string]string{"A": "loop-stopped", "B": "no-session", "C": "cannot-tell"}
		rows := topiccandidates.Candidates(vault, "Topics",
			func(subject string) string { return reasons[subject] },
			func(subject string) string { return subject + "-head" })
		gomega.Expect(rows).To(gomega.Equal([]topiccandidates.Row{
			{Name: "B", Head: "B-head"}, {Name: "C", Head: "C-head"},
		}))
	})

	ginkgo.It("never matches a dotfile, as bash `*.md` would not", func() {
		vault := writeVault(map[string]string{".hidden.md": "x", "A.md": "x"})
		rows := topiccandidates.Candidates(vault, "Topics",
			func(string) string { return "" },
			func(string) string { return "" })
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Name).To(gomega.Equal("A"))
	})

	ginkgo.It("returns nothing when the directory is absent", func() {
		rows := topiccandidates.Candidates(ginkgo.GinkgoT().TempDir(), "Topics",
			func(string) string { return "" }, func(string) string { return "" })
		gomega.Expect(rows).To(gomega.BeEmpty())
	})

	ginkgo.It("uses an absolute topics directory as given, not joined under the vault", func() {
		// Python's `Path(vault) / directory` discards the vault for an absolute path.
		vault := writeVault(map[string]string{"A.md": "x"})
		rows := topiccandidates.Candidates(vault, filepath.Join(vault, "Topics"),
			func(string) string { return "" }, func(string) string { return "" })
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Name).To(gomega.Equal("A"))
	})
})

var _ = ginkgo.Describe("Run", func() {
	ginkgo.It("renders each candidate as one tab-separated line", func() {
		vault := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.MkdirAll(filepath.Join(vault, "Topics"), 0o700)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(vault, "Topics", "A.md"), []byte("x"), 0o600)).
			To(gomega.Succeed())

		code, stdout, stderr := run(
			fixedWiring(map[string]string{"A": "no-session"},
				func(string) string { return "ladder one\nladder two\n" }),
			"--vault", vault, "--dir", "Topics")
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stderr).To(gomega.BeEmpty())
		// A third ladder line leaves a trailing tab, so the rendered row keeps its
		// field count.
		gomega.Expect(stdout).To(gomega.Equal("A\tladder one\tladder two\t\n"))
	})

	ginkgo.It("exits 2 and names the reason when the topics dir cannot be resolved", func() {
		code, stdout, stderr := run(topiccandidates.Wiring{
			Resolve: func(_, _ string) (string, string) { return "", "UNKNOWN no vault" },
			Bind: func(_, _ string) (topiccandidates.VerdictFunc, topiccandidates.LadderFunc) {
				return func(string) string { return "" }, func(string) string { return "" }
			},
		}, "--vault", ginkgo.GinkgoT().TempDir())
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(stdout).To(gomega.BeEmpty())
		gomega.Expect(stderr).To(gomega.Equal("folders: UNKNOWN no vault\n"))
	})
})

// stubVaultCLI puts a `vault-cli` on PATH that names no vault, so
// `resolve-folders.py`'s refusal is the same fixed string on every host.
func stubVaultCLI() {
	dir := ginkgo.GinkgoT().TempDir()
	path := filepath.Join(dir, "vault-cli")
	gomega.Expect(os.WriteFile(path, []byte("#!/bin/sh\necho \"[]\"\nexit 0\n"), 0o755)).
		To(gomega.Succeed())
	previous := os.Getenv("PATH")
	gomega.Expect(os.Setenv("PATH", dir+":"+previous)).To(gomega.Succeed())
	ginkgo.DeferCleanup(func() { _ = os.Setenv("PATH", previous) })
}

// productionWiring builds the real edges over this repo's scripts.
func productionWiring() topiccandidates.Wiring {
	pythonBin, err := exec.LookPath("python3")
	if err != nil {
		ginkgo.Skip("python3 is not on PATH")
	}
	scriptsDir, absErr := filepath.Abs("../../scripts")
	gomega.Expect(absErr).NotTo(gomega.HaveOccurred())
	return topiccandidates.DefaultWiring(pythonBin, scriptsDir)
}

var _ = ginkgo.Describe("parity with the captured Python output", func() {
	entries, err := os.ReadDir(dataDir)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		caseDir := filepath.Join(dataDir, entry.Name())
		ginkgo.It(entry.Name(), func() {
			if entry.Name() == "unresolvable" {
				stubVaultCLI()
			}
			vault := filepath.Join(caseDir, "vault")
			argv := readArgs(caseDir, vault)
			wantStdout := strings.ReplaceAll(readGolden(caseDir, "stdout"), vaultPlaceholder, vault)
			wantStderr := strings.ReplaceAll(readGolden(caseDir, "stderr"), vaultPlaceholder, vault)

			var stdout, stderr bytes.Buffer
			code := topiccandidates.Run(argv, &stdout, &stderr, productionWiring())

			gomega.Expect(code).To(gomega.Equal(readExit(caseDir)), "exit code")
			gomega.Expect(stdout.String()).To(gomega.Equal(wantStdout), "stdout")
			gomega.Expect(stderr.String()).To(gomega.Equal(wantStderr), "stderr")
		})
	}
})

// readArgs reads a case's argv, resolving the vault placeholder.
func readArgs(caseDir, vault string) []string {
	var raw []string
	gomega.Expect(json.Unmarshal([]byte(readGolden(caseDir, "args")), &raw)).To(gomega.Succeed())
	for index, arg := range raw {
		raw[index] = strings.ReplaceAll(arg, vaultPlaceholder, vault)
	}
	return raw
}

// readGolden reads one golden file of a case.
func readGolden(caseDir, name string) string {
	content, err := os.ReadFile(filepath.Join(caseDir, name))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return string(content)
}

// readExit reads a case's expected exit code.
func readExit(caseDir string) int {
	var code int
	gomega.Expect(json.Unmarshal([]byte(strings.TrimSpace(readGolden(caseDir, "exit"))), &code)).
		To(gomega.Succeed())
	return code
}

// TestSelectionIsDerivedFromTheConstructedVerdicts is SC1's held-out case: the
// selected set is computed from the pages and verdicts this test builds at run time,
// so a fixture lookup table cannot satisfy it.
func TestSelectionIsDerivedFromTheConstructedVerdicts(t *testing.T) {
	for _, refused := range []int{0, 1, 2, 4} {
		refused := refused
		t.Run(fmt.Sprintf("refused=%d", refused), func(t *testing.T) {
			gomega.RegisterTestingT(t)
			total := refused + 3
			vault := t.TempDir()
			topics := filepath.Join(vault, "Topics")
			gomega.Expect(os.MkdirAll(topics, 0o700)).To(gomega.Succeed())

			reasons := map[string]string{}
			want := make([]string, 0, total)
			for index := 0; index < total; index++ {
				name := fmt.Sprintf("Topic %02d", index)
				gomega.Expect(os.WriteFile(filepath.Join(topics, name+".md"), []byte("x"), 0o600)).
					To(gomega.Succeed())
				// The first `refused` pages are deliberately stood down; the rest are
				// every other state, which the ladder decides.
				reasons[name] = "no-session"
				if index < refused {
					reasons[name] = topiccandidates.RefusedReason
					continue
				}
				want = append(want, name)
			}
			// A dotfile must never join the population.
			gomega.Expect(os.WriteFile(filepath.Join(topics, ".hidden.md"), []byte("x"), 0o600)).
				To(gomega.Succeed())
			sort.Strings(want)

			var out, errOut bytes.Buffer
			code := topiccandidates.Run(
				[]string{"--vault", vault, "--dir", "Topics"}, &out, &errOut,
				fixedWiring(reasons, func(string) string { return "ladder" }))

			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(errOut.String()).To(gomega.BeEmpty())
			lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
			gomega.Expect(lines).To(gomega.HaveLen(len(want)))
			for index, name := range want {
				gomega.Expect(lines[index]).To(gomega.Equal(name + "\tladder"))
			}
		})
	}
}
