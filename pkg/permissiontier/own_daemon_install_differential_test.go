// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"sort"
	"strings"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// baselinePath is the golden tier table recorded from origin/master's classifier
// over differentialCorpus.
const baselinePath = "testdata/own_daemon_install_baseline.json"

// differentialCorpus is the broad command set the differential spec compares
// against origin/master: the shared fixture commands, the own-daemon install
// table, redirects to production paths and secret/settings files, globs, loops,
// xargs and wrappers.
func differentialCorpus() []string {
	seen := map[string]bool{}
	corpus := make([]string, 0, 800)
	add := func(cmd string) {
		if cmd == "" || seen[cmd] {
			return
		}
		seen[cmd] = true
		corpus = append(corpus, cmd)
	}
	for _, testCase := range loadFixture() {
		if testCase.Tool != "Bash" {
			continue
		}
		if command, ok := testCase.Input["command"].(string); ok {
			add(command)
		}
	}
	for _, cmd := range generatedOwnDaemonCommands() {
		add(cmd)
	}
	for _, cmd := range []string{
		"echo x > /srv/app-prod/config",
		"echo x > ~/.netrc",
		"echo x > ~/.netr?",
		"echo x > ~/.claude",
		"echo x > ~/.claude/settings.json",
		"echo x > ~/.ssh/id_rsa",
		"echo x > ~/.ss*",
		"echo x > ~/Library/Keychains/login.keychain-db",
		"git config --global user.name x > ~/.claude/settings.json",
		"cat < /etc/prod-config",
		"> /srv/app-prod/config echo x",
		"echo x 2>&1",
		"brew --cache $FORMULA",
		"brew --prefix $FORMULA",
		"brew info attention-controller",
		"brew info --json=v2 $FORMULA",
		"brew list --cask attention-controller",
		"brew upgrade --formula",
		"brew upgrade --formulae",
		"brew upgrade firefox",
		"brew install --cask firefox",
		"for f in out; do > $f; done",
		"for c in brew; do $c upgrade >/dev/null; done",
		"for c in brew; do $c upgrade; done",
		"xargs -n 1 brew upgrade >/dev/null",
		"find . -name x -exec brew upgrade \\; >/dev/null",
		"time brew upgrade >/dev/null",
		"nohup brew upgrade --cask >/dev/null",
		"command brew upgrade --cask attention-controller",
		"/opt/homebrew/bin/brew upgrade --cask attention-controller",
		"sh -c 'brew upgrade --cask attention-controller'",
	} {
		add(cmd)
	}
	sort.Strings(corpus)
	return corpus
}

// generatedOwnDaemonCommands builds the verbs x wrappers x redirects x operands
// table as command strings.
func generatedOwnDaemonCommands() []string {
	verbs := []string{"install", "upgrade", "reinstall"}
	wrappers := []string{"none", "env", "command", "time", "nohup", "timeout", "xargs", "find", "loop"}
	redirects := []string{"none", "before", "after", "same", "stderr"}
	operands := []string{
		" --cask attention-controller",
		" --cask claude-wrapper",
		" --cask firefox",
		"",
		" --cask $CASKS",
	}
	commands := make([]string, 0, 3*9*5*5)
	for _, verb := range verbs {
		for _, wrapper := range wrappers {
			for _, redirect := range redirects {
				for _, suffix := range operands {
					core := "brew " + verb + suffix
					target := "/tmp/r.log"
					if suffix != "" {
						target = strings.TrimPrefix(strings.TrimSpace(suffix), "--cask ")
					}
					before, after := "", ""
					switch redirect {
					case "before":
						before = "> " + target + " "
					case "after", "same":
						after = " >" + target
					case "stderr":
						after = " 2>&1"
					}
					var cmd string
					switch wrapper {
					case "none":
						cmd = before + core + after
					case "env":
						cmd = before + "env FOO=1 " + core + after
					case "command":
						cmd = before + "command " + core + after
					case "time":
						cmd = before + "time " + core + after
					case "nohup":
						cmd = before + "nohup " + core + after
					case "timeout":
						cmd = before + "timeout 5 " + core + after
					case "xargs":
						cmd = before + "xargs -n 1 " + core + after
					case "find":
						cmd = before + "find . -name x -exec " + core + ` \;` + after
					case "loop":
						cmd = "for c in brew; do " + before +
							strings.Replace(core, "brew", "$c", 1) + after + "; done"
					}
					commands = append(commands, cmd)
				}
			}
		}
	}
	return commands
}

// compactBaseline stores the origin/master golden table without repeating the
// 540 generated commands' common tier: generated cases default to
// GeneratedDefault with only their overrides stored, and the remaining corpus
// rows are grouped by tier.
type compactBaseline struct {
	Source             string              `json:"source"`
	GeneratedDefault   string              `json:"generated_default"`
	GeneratedOverrides map[string]string   `json:"generated_overrides"`
	OtherTiers         map[string][]string `json:"other_tiers"`
}

// generatedSet is the generated command set the compact baseline defaults.
func generatedSet() map[string]bool {
	set := map[string]bool{}
	for _, cmd := range generatedOwnDaemonCommands() {
		set[cmd] = true
	}
	return set
}

// loadBaseline reconstructs the full command -> tier table from the compact
// golden file and proves the reconstruction covers differentialCorpus exactly.
func loadBaseline() map[string]string {
	raw, err := os.ReadFile(baselinePath)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var compact compactBaseline
	gomega.Expect(json.Unmarshal(raw, &compact)).To(gomega.Succeed())
	generated := generatedSet()
	table := make(map[string]string, len(generated)+128)
	for cmd := range generated {
		tier := compact.GeneratedDefault
		if override, ok := compact.GeneratedOverrides[cmd]; ok {
			tier = override
		}
		table[cmd] = tier
	}
	for tier, commands := range compact.OtherTiers {
		for _, cmd := range commands {
			gomega.Expect(generated[cmd]).To(gomega.BeFalse(),
				"other_tiers must not list generated command %q", cmd)
			_, duplicate := table[cmd]
			gomega.Expect(duplicate).To(gomega.BeFalse(), "duplicate baseline row %q", cmd)
			table[cmd] = tier
		}
	}
	corpus := differentialCorpus()
	gomega.Expect(len(table)).To(gomega.Equal(len(corpus)),
		"baseline must cover the whole corpus")
	for _, cmd := range corpus {
		_, ok := table[cmd]
		gomega.Expect(ok).To(gomega.BeTrue(), "baseline missing %q", cmd)
	}
	return table
}

// TestGenerateOwnDaemonBaseline writes the compact origin/master golden table
// when BASELINE_BIN names a classifier built from origin/master.
func TestGenerateOwnDaemonBaseline(t *testing.T) {
	bin := os.Getenv("BASELINE_BIN")
	if bin == "" {
		t.Skip("BASELINE_BIN not set")
	}
	gomega.RegisterTestingT(t)
	corpus := differentialCorpus()
	generated := generatedSet()
	compact := compactBaseline{
		Source: "origin/master 494d94f95 (v0.604.3) built with `go build` and queried " +
			"via `permission-tier --tool Bash --input -`",
		GeneratedDefault:   "manager",
		GeneratedOverrides: map[string]string{},
		OtherTiers:         map[string][]string{"manager": {}, "operator": {}, "allowlist": {}},
	}
	for _, cmd := range corpus {
		command := exec.Command(bin, "permission-tier", "--tool", "Bash", "--input", "-")
		command.Stdin = strings.NewReader(cmd)
		var out, errOut bytes.Buffer
		command.Stdout = &out
		command.Stderr = &errOut
		if err := command.Run(); err != nil {
			t.Fatalf("baseline failed for %q: %v %s", cmd, err, errOut.String())
		}
		var verdict struct {
			Tier string `json:"tier"`
		}
		if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &verdict); err != nil {
			t.Fatalf("parse baseline for %q: %v (%s)", cmd, err, out.String())
		}
		if generated[cmd] {
			if verdict.Tier != compact.GeneratedDefault {
				compact.GeneratedOverrides[cmd] = verdict.Tier
			}
			continue
		}
		compact.OtherTiers[verdict.Tier] = append(compact.OtherTiers[verdict.Tier], cmd)
	}
	for tier := range compact.OtherTiers {
		sort.Strings(compact.OtherTiers[tier])
	}
	if err := os.MkdirAll("testdata", 0o755); err != nil {
		t.Fatal(err)
	}
	payload, err := json.MarshalIndent(compact, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(baselinePath, payload, 0o644); err != nil {
		t.Fatal(err)
	}
}

var _ = ginkgo.Describe("differential against origin/master", func() {
	ginkgo.It("never lowers a tier and only moves own-daemon installs up to operator", func() {
		baseline := loadBaseline()
		entries := loadAllowlist()
		corpus := differentialCorpus()
		for _, cmd := range corpus {
			base := baseline[cmd]
			verdict := TierFor("Bash", map[string]any{"command": cmd}, entries, Context{})
			if verdict.Tier == base {
				continue
			}
			gomega.Expect(verdict.Tier).To(gomega.Equal("operator"),
				"command %q moved from %s to %s", cmd, base, verdict.Tier)
			gomega.Expect(verdict.Form).NotTo(gomega.BeNil(), "command %q", cmd)
			gomega.Expect(*verdict.Form == "own-daemon-install" ||
				(*verdict.Form == "unverifiable" && strings.Contains(cmd, "brew"))).
				To(gomega.BeTrue(),
					"non own-daemon command %q moved from %s to %s", cmd, base, verdict.Tier)
		}
	})
})
