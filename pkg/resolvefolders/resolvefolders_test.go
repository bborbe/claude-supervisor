// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package resolvefolders

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

func TestResolveFolders(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "resolvefolders suite")
}

// parityScenario is one captured invocation: the layout, the fake vault-cli's
// behaviour, the cwd and argv, and the Python's exit code and stdout.
type parityScenario struct {
	Code     int              `json:"code"`
	Lines    []string         `json:"lines"`
	CwdRel   string           `json:"cwd_rel"`
	Argv     []string         `json:"argv"`
	OnPath   bool             `json:"on_path"`
	FakeMode string           `json:"fake_mode"`
	Config   []map[string]any `json:"config"`
}

var _ = ginkgo.Describe("the ported resolver", func() {
	var (
		fixture map[string]parityScenario
		root    string
	)

	ginkgo.BeforeEach(func() {
		raw, err := os.ReadFile(filepath.Join("testdata", "parity.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(json.Unmarshal(raw, &fixture)).To(gomega.Succeed())

		// The fixture folds the temp root to `$ROOT`, and the Python's
		// `os.path.realpath` is what its output carried — so the Go side must build
		// under the RESOLVED root or macOS's /var → /private/var alias would make
		// every path differ by a prefix.
		dir := ginkgo.GinkgoT().TempDir()
		resolved, err := filepath.EvalSymlinks(dir)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		root = resolved
		layout(root)
	})

	// Every captured scenario is replayed and must agree on stdout and exit code.
	ginkgo.DescribeTable("matches the Python byte for byte",
		func(name string) {
			scenario, present := fixture[name]
			gomega.Expect(present).To(gomega.BeTrue(), "scenario %s missing from the fixture", name)

			deps := Deps{
				VaultCLI: "vault-cli",
				Timeout:  10 * time.Second,
				Getwd: func() (string, error) {
					return filepath.Join(root, scenario.CwdRel), nil
				},
				Run: fakeVaultCLI(scenario, root),
			}
			argv := make([]string, 0, len(scenario.Argv))
			for _, arg := range scenario.Argv {
				argv = append(argv, substitute(arg, root))
			}

			var out, errOut strings.Builder
			code := Run(context.Background(), deps, argv, &out, &errOut)

			gomega.Expect(code).To(gomega.Equal(scenario.Code), "exit code; stdout=%q", out.String())
			want := make([]string, 0, len(scenario.Lines))
			for _, line := range scenario.Lines {
				want = append(want, substitute(line, root))
			}
			gomega.Expect(splitLines(out.String())).To(gomega.Equal(want), "stdout")
		},
		ginkgo.Entry("cwd-at-vault-root", "cwd-at-vault-root"),
		ginkgo.Entry("cwd-in-subfolder", "cwd-in-subfolder"),
		ginkgo.Entry("cwd-outside-any-vault", "cwd-outside-any-vault"),
		ginkgo.Entry("renumbered-vault-resolves", "renumbered-vault-resolves"),
		ginkgo.Entry("vault-flag-picks-named-vault", "vault-flag-picks-named-vault"),
		ginkgo.Entry("require-subset-leaves-empty-field", "require-subset-leaves-empty-field"),
		ginkgo.Entry("required-key-absent-is-refused", "required-key-absent-is-refused"),
		ginkgo.Entry("stale-key-names-a-missing-folder", "stale-key-names-a-missing-folder"),
		ginkgo.Entry("vault-cli-absent", "vault-cli-absent"),
		ginkgo.Entry("vault-cli-exits-nonzero", "vault-cli-exits-nonzero"),
		ginkgo.Entry("vault-cli-prints-nonjson", "vault-cli-prints-nonjson"),
		ginkgo.Entry("vault-cli-returns-not-a-list", "vault-cli-returns-not-a-list"),
		ginkgo.Entry("blank-path-entry-is-filtered", "blank-path-entry-is-filtered"),
		ginkgo.Entry("no-vault-with-a-path", "no-vault-with-a-path"),
		ginkgo.Entry("vault-without-a-name-is-refused", "vault-without-a-name-is-refused"),
		ginkgo.Entry("name-with-pipe-is-refused", "name-with-pipe-is-refused"),
		ginkgo.Entry("usage-three-args", "usage-three-args"),
		ginkgo.Entry("usage-unknown-key", "usage-unknown-key"),
		ginkgo.Entry("two-vaults-one-root-is-ambiguous", "two-vaults-one-root-is-ambiguous"),
	)
})

var _ = ginkgo.Describe("the producer line", func() {
	ginkgo.It("reads result=none when vault-cli answers with a list", func() {
		deps := Deps{
			VaultCLI: "vault-cli",
			Timeout:  time.Second,
			Getwd:    os.Getwd,
			Run: func(context.Context, string, ...string) (string, string, int, error) {
				return `[{"name":"v","path":"/v"}]`, "", 0, nil
			},
		}
		gomega.Expect(Probe(context.Background(), deps)).To(gomega.Succeed())
		gomega.Expect(ActionLine(nil)).To(gomega.Equal("action=resolve-folders result=none"))
	})

	// The flip SC2/SC3 demand: broken predicate → result=error, restored → result=none.
	ginkgo.It("flips to result=error when vault-cli fails, then back", func() {
		broken := Deps{
			VaultCLI: "vault-cli",
			Timeout:  time.Second,
			Getwd:    os.Getwd,
			Run: func(context.Context, string, ...string) (string, string, int, error) {
				return "", "config is locked", 3, nil
			},
		}
		err := Probe(context.Background(), broken)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(ActionLine(err)).To(gomega.HavePrefix("action=resolve-folders result=error"))

		restored := broken
		restored.Run = func(context.Context, string, ...string) (string, string, int, error) {
			return `[{"name":"v","path":"/v"}]`, "", 0, nil
		}
		gomega.Expect(ActionLine(Probe(context.Background(), restored))).
			To(gomega.Equal("action=resolve-folders result=none"))
	})

	ginkgo.It("treats non-JSON output as a broken predicate", func() {
		deps := Deps{
			VaultCLI: "vault-cli",
			Timeout:  time.Second,
			Getwd:    os.Getwd,
			Run: func(context.Context, string, ...string) (string, string, int, error) {
				return "not json at all", "", 0, nil
			},
		}
		gomega.Expect(Probe(context.Background(), deps)).To(gomega.HaveOccurred())
	})
})

// layout builds the vault tree every scenario reads.
func layout(root string) {
	for _, folder := range []string{
		"personal/23 Topics", "personal/24 Goals", "personal/25 Tasks",
		"other/23 Topics", "other/23 Goals", "other/24 Tasks",
		"narrow/24 Goals", "narrow/25 Tasks",
		"stale",
		"nameless/23 Topics", "nameless/24 Goals", "nameless/25 Tasks",
		"piped/23 Topics", "piped/24 Goals", "piped/25 Tasks",
	} {
		_ = os.MkdirAll(filepath.Join(root, folder), 0o750)
	}
}

// fakeVaultCLI reproduces the capture script's fake executable through the seam.
func fakeVaultCLI(
	scenario parityScenario, root string,
) func(ctx context.Context, name string, args ...string) (string, string, int, error) {
	return func(ctx context.Context, name string, args ...string) (string, string, int, error) {
		if !scenario.OnPath {
			return "", "", -1, exec.ErrNotFound
		}
		switch scenario.FakeMode {
		case "exit1":
			return "", "config is locked\n", 3, nil
		case "nonjson":
			return "not json at all\n", "", 0, nil
		case "notlist":
			return `{"vaults": []}` + "\n", "", 0, nil
		}
		config := substituteConfig(scenario.Config, root)
		payload, err := json.Marshal(config)
		if err != nil {
			return "", "", -1, err
		}
		return string(payload) + "\n", "", 0, nil
	}
}

// substituteConfig replaces `$ROOT` in every string value of the config.
func substituteConfig(config []map[string]any, root string) []map[string]any {
	substituted := make([]map[string]any, 0, len(config))
	for _, entry := range config {
		object := make(map[string]any, len(entry))
		for key, value := range entry {
			if text, ok := value.(string); ok {
				object[key] = substitute(text, root)
				continue
			}
			object[key] = value
		}
		substituted = append(substituted, object)
	}
	return substituted
}

// substitute replaces the fixture's `$ROOT` placeholder.
func substitute(value, root string) string {
	return strings.ReplaceAll(value, "$ROOT", root)
}

// splitLines is the capture script's `strip().splitlines()`.
func splitLines(output string) []string {
	trimmed := strings.TrimSpace(output)
	if trimmed == "" {
		return []string{}
	}
	return strings.Split(trimmed, "\n")
}
