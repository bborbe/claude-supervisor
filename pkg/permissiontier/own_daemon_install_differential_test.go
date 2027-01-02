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

// ownDaemonInstallShape reports whether a command names a brew install verb
// (or a brew expansion that could resolve to one), so an unverifiable upward
// move is attributable to the own-daemon form and not some other rule.
func ownDaemonInstallShape(cmd string) bool {
	hasVerb := strings.Contains(cmd, "install") || strings.Contains(cmd, "upgrade") ||
		strings.Contains(cmd, "reinstall")
	hasOwnCask := strings.Contains(cmd, "attention-controller") ||
		strings.Contains(cmd, "claude-wrapper")
	hasExpansion := strings.Contains(cmd, "$") || strings.Contains(cmd, "__SUBST__")
	hasGlob := strings.ContainsAny(cmd, "*?[")
	if strings.Contains(cmd, "brew") {
		if strings.Contains(cmd, "brew bundle") {
			return true
		}
		if hasVerb && (hasOwnCask || hasExpansion || hasGlob) {
			return true
		}
		if strings.Contains(cmd, "xargs") && hasVerb {
			return true
		}
		return strings.Contains(cmd, "$VERB") || strings.Contains(cmd, "$CASKS")
	}
	return hasExpansion && (hasVerb || hasOwnCask)
}

// quotedBracketLowered are the fixture commands whose origin/master verdict was a false
// `operator` / `secret`: a quoted `[` … `]` was read as a shell glob (a jq array filter, or a
// bracketed file name). The quoted-bracket fix deliberately lowers exactly these to `manager`.
var quotedBracketLowered = map[string]bool{
	`jq -c '.a[]' f.json`:         true,
	`jq -c '.a[0]' f.json`:        true,
	`jq -r '.items | .[]' f.json`: true,
	`cat f.json | jq '.[]'`:       true,
	`jq '.a' 'b[1].json'`:         true,
	`jq '.["a"]' f.json`:          true,
	`jq '.x | map(.)[]' f.json`:   true,
}

// readOnlyProdLowered is the explicit set of corpus commands the read-only prod rule of
// 2027-01-02 lowers from operator to manager: a read-only `kubectlnukeprod` command or a
// metadata-only `git` in a `*-prod` checkout. Listed here rather than derived from the
// fixture, so a fixture mistake cannot widen the differential guard.
var readOnlyProdLowered = map[string]bool{
	"kubectlnukeprod -n prod logs -f deploy/x":           true,
	"for c in kubectlnukeprod; do $c -n monitoring get --raw \"/api/v1/namespaces/monitoring/services/prometheus:9090/proxy/api/v1/query?query=$Q\"; done": true,
	"kubectlnukeprod -n prod get pods": true,
	"for w in kubectlquant kubectlnukedev kubectlnukeprod; do printf '%s: ' \"$w\"; timeout 8 $w -n default get ns --request-timeout=5s >/dev/null 2>&1 && echo UP || echo DOWN; done": true,
	"for c in \"kubectlnukeprod -n prod get pods\"; do $c; done":           true,
	"for c in \"timeout 8 kubectlnukeprod -n prod get pods\"; do $c; done": true,
	"kubectlnukeprod -n agent get pods":                                    true,
	"kubectlnukeprod -n agent describe pod agent-0":                        true,
	"kubectlnukeprod -n prod logs deploy/k8s-apply --tail=100":             true,
	"kubectlnukeprod -n agent top pods":                                    true,
	"kubectlnukeprod api-resources":                                        true,
	"kubectlnukeprod version":                                              true,
	"kubectlnukeprod -n agent get pods -o wide":                            true,
	"kubectlnukeprod -n agent get pods -o name":                            true,
	"kubectlnukeprod -n monitoring get --raw \"/api/v1/namespaces/monitoring/pods/prometheus-0:9090/proxy/api/v1/query?query=up\"":   true,
	"kubectlnukeprod -n monitoring get --raw \"/api/v1/namespaces/monitoring/services/prometheus:9090/proxy/api/v1/query?query=$Q\"": true,
	"kubectlnukeprod get --raw \"/api/v1/namespaces/monitoring/services/prometheus:9090/proxy/api/v1/rules\"":                        true,
	"kubectlnukeprod get --raw \"/api/v1/namespaces/monitoring/services/prometheus:9090/proxy/api/v1/label/__name__/values\"":        true,
	"git -C /srv/nuke-prod status -sb":                                                          true,
	"git -C /srv/nuke-prod log --oneline -1":                                                    true,
	"git -C /srv/nuke-prod branch --show-current":                                               true,
	"git -C /srv/nuke-prod branch -a":                                                           true,
	"git -C /srv/nuke-prod branch --list 'fix/*'":                                               true,
	"git -C /srv/nuke-prod rev-parse HEAD":                                                      true,
	"git -C /srv/nuke-prod describe --tags":                                                     true,
	"git -C /srv/nuke-prod ls-files":                                                            true,
	"kubectlnukeprod -n prod get pods; kubectlnukeprod -n prod logs deploy/k8s-apply --tail=10": true,
	"git -C /srv/nuke-prod status -sb; git -C /srv/nuke-prod log --oneline -1":                  true,
	"attention-ask poll 2553faa96be57d124977721c111c02f5 2>&1 | head -5; echo ---; kubectlnukeprod -n prod get pods -l app=k8s-apply 2>&1 | tail -3; kubectlnukeprod -n prod logs deploy/k8s-apply --tail=100 2>/dev/null | grep -E \"checkout HEAD|stage 'prod'\" | tail -3": true,
	"kubectlnukeprod get alerts": true,
	"for QRY in 'kube_statefulset_status_replicas_ready{namespace=\"agent\", statefulset=\"github-release-watcher\"}' 'kafka_consumer_current_offset{app=\"github-release-watcher\",kubernetes_namespace=\"agent\"}' 'github_api_calls_total{service=\"github-release-watcher\", outcome=\"success\"}' 'agent_job_last_run_timestamp_seconds{status=\"failed\"}' 'ALERTS{alertname=~\"GithubReleaseWatcher.*\"}'; do echo \"Q: $QRY\"; Q=$(python3 -c \"import urllib.parse,sys;print(urllib.parse.quote(sys.argv[1]))\" \"$QRY\"); kubectlnukeprod -n monitoring get --raw \"/api/v1/namespaces/monitoring/pods/prometheus-0:9090/proxy/api/v1/query?query=$Q\" 2>/dev/null | python3 -c 'import json,sys'; done": true,
	"kubectlnukeprod -n monitoring get --raw=\"/api/v1/namespaces/monitoring/pods/prometheus-0:9090/proxy/api/v1/query?query=up\"": true,
	"kubectlnukeprod -n prod get pods -l 'app=*'": true,
	"git -C /srv/nuke-prod log --stat -3":        true,
	"timeout 8 kubectlnukeprod -n prod get pods": true,
	"then ionice kubectlnukeprod -n prod get pods":                      true,
	"for i in 1; do watch kubectlnukeprod -n prod get pods; done":       true,
	"ionice kubectlnukeprod -n prod get pods":                           true,
	"git -C /srv/nuke-prod status -uall":                                true,
	"git -C /srv/nuke-prod status --porcelain=v1":                       true,
	"git -C /srv/nuke-prod log --format=%H -1":                          true,
	"for c in kubectlnukeprod; do $c -n prod get pods -l 'app=*'; done": true,
	"for c in kubectlnukeprod; do $c -n prod get pods; done":            true,
	"8 kubectlnukeprod -n prod get pods":                                true,
	"watch 'kubectlnukeprod -n prod get pods'":                          true,
	`git -C /srv/nuke-prod status >|"/tmp/out file"`:                    true,
}

// guardTightened are the corpus commands the 2027-01-02 hardening moves UP to operator /
// unverifiable: an export of a GIT_*/HOME/XDG_CONFIG_HOME variable inside a loop bound word (a
// cross-segment environment the classifier cannot track), which used to grade manager.
var guardTightened = map[string]bool{
	`for c in "export GIT_CONFIG_PARAMETERS=x"; do $c; done`: true,
	`env -S 'trap "export GIT_CONFIG_PARAMETERS=x" DEBUG; git -C /srv/nuke-prod status'`:            true,
	`env -S 'alias git="GIT_CONFIG_PARAMETERS=x git"; git -C /srv/nuke-prod status'`:                true,
	`shopt -s expand_aliases; alias g='echo x; git -c core.fsmonitor=/tmp/x'; g status`:            true,
	`shopt -s expand_aliases; alias g='then git -c core.fsmonitor=/tmp/x'; g status`:                true,
}

// guardTightenedProd are the corpus commands the 2027-01-02 hardening moves UP to operator /
// prod: a read-only prod command hidden inside an `env -S` split string or under xargs, which
// used to grade manager because the master argv kept the split string as one word.
var guardTightenedProd = map[string]bool{
	`env -S 'git -C /srv/nuke-prod status --porcelain=v*'`:    true,
	`xargs -I{} env -S 'git -C /srv/nuke-prod status' {}`:     true,
	`env -S 'git -C /srv/nuke-prod log' -p`:                   true,
	`env -S 'git -C /srv/nuke-prod log' --show-signature`:     true,
	`env -S 'git -C /srv/nuke-prod status' --porcelain=v*`:    true,
	`env -S ' -i kubectlnukeprod delete pods'`:                true,
	`env -S 'git -C /srv/nuke-prod log --format' '#' -p`:      true,
	`env -S 'git -C /srv/nuke-prod log # -p'`:                 true,
}

// guardTightenedForcePush are the corpus commands the hardening moves UP to operator /
// force-push/ref-delete: a split string behind an attached-value env flag (`env -uFOO -S …`),
// which used to grade manager because envSplitString consumed the -S token as -u's value.
var guardTightenedForcePush = map[string]bool{
	`env -uFOO -S 'git push --force origin x'`:     true,
	`env -i env -S 'git push --force origin x'`:    true,
	`env --split 'git push --force origin x'`:      true,
	`env --spl 'git push --force origin x'`:        true,
	`env --argv0 x -S 'git push --force origin x'`: true,
	`env --uns FOO -S 'git push --force origin x'`: true,
	`env --chd /tmp -S 'git push --force origin x'`: true,
	`env --a x -S 'git push --force origin x'`:     true,
	`env -S '-i' 'git push --force origin x'`:      true,
	`env -S '--' 'git push --force origin x'`:      true,
	`watch 'git -C /srv/nuke-prod status; git push --force origin x'`: true,
	`env -S ' -i git push --force origin x'`:                          true,
}

// guardTightenedMerge are the corpus commands the hardening moves UP to operator /
// merge-to-protected: a nested env -S split string (`env -i env -S 'gh pr merge'`), which used
// to grade manager because envSplitString stopped at the outer env.
var guardTightenedMerge = map[string]bool{
	`env -i env -S 'gh pr merge'`: true,
}

var _ = ginkgo.Describe("differential against origin/master", func() {
	ginkgo.It("lowers only the quoted-bracket and read-only prod commands and only moves own-daemon installs up to operator", func() {
		baseline := loadBaseline()
		entries := loadAllowlist()
		corpus := differentialCorpus()
		movedDown := map[string]bool{}
		movedUp := map[string]bool{}
		for _, cmd := range corpus {
			base := baseline[cmd]
			verdict := TierFor("Bash", map[string]any{"command": cmd}, entries, Context{})
			if verdict.Tier == base {
				continue
			}
			if quotedBracketLowered[cmd] {
				gomega.Expect(verdict.Tier).To(gomega.Equal("manager"),
					"quoted-bracket command %q moved from %s to %s", cmd, base, verdict.Tier)
				gomega.Expect(verdict.Form).To(gomega.BeNil(), "command %q", cmd)
				movedDown[cmd] = true
				continue
			}
			if base == "operator" && verdict.Tier == "manager" && readOnlyProdLowered[cmd] {
				gomega.Expect(verdict.Form).To(gomega.BeNil(), "command %q", cmd)
				movedDown[cmd] = true
				continue
			}
			if base == "manager" && verdict.Tier == "operator" && guardTightened[cmd] {
				gomega.Expect(verdict.Form).NotTo(gomega.BeNil(), "command %q", cmd)
				gomega.Expect(*verdict.Form).To(gomega.Equal("unverifiable"), "command %q", cmd)
				movedUp[cmd] = true
				continue
			}
			if base == "manager" && verdict.Tier == "operator" && guardTightenedProd[cmd] {
				gomega.Expect(verdict.Form).NotTo(gomega.BeNil(), "command %q", cmd)
				gomega.Expect(*verdict.Form).To(gomega.Equal("prod"), "command %q", cmd)
				movedUp[cmd] = true
				continue
			}
			if base == "manager" && verdict.Tier == "operator" && guardTightenedForcePush[cmd] {
				gomega.Expect(verdict.Form).NotTo(gomega.BeNil(), "command %q", cmd)
				gomega.Expect(*verdict.Form).To(gomega.Equal("force-push/ref-delete"), "command %q", cmd)
				movedUp[cmd] = true
				continue
			}
			if base == "manager" && verdict.Tier == "operator" && guardTightenedMerge[cmd] {
				gomega.Expect(verdict.Form).NotTo(gomega.BeNil(), "command %q", cmd)
				gomega.Expect(*verdict.Form).To(gomega.Equal("merge-to-protected"), "command %q", cmd)
				movedUp[cmd] = true
				continue
			}
			gomega.Expect(verdict.Tier).To(gomega.Equal("operator"),
				"command %q moved from %s to %s", cmd, base, verdict.Tier)
			gomega.Expect(verdict.Form).NotTo(gomega.BeNil(), "command %q", cmd)
			gomega.Expect(*verdict.Form == "own-daemon-install" ||
				(*verdict.Form == "unverifiable" && ownDaemonInstallShape(cmd))).
				To(gomega.BeTrue(),
					"non own-daemon command %q moved from %s to %s", cmd, base, verdict.Tier)
		}
		for cmd := range quotedBracketLowered {
			gomega.Expect(movedDown[cmd]).To(gomega.BeTrue(),
				"quoted-bracket command %q must move down", cmd)
		}
		for cmd := range readOnlyProdLowered {
			gomega.Expect(movedDown[cmd]).To(gomega.BeTrue(),
				"read-only prod fixture command %q must move down", cmd)
		}
		for cmd := range guardTightened {
			gomega.Expect(movedUp[cmd]).To(gomega.BeTrue(),
				"guard-tightened command %q must move up", cmd)
		}
		for cmd := range guardTightenedProd {
			gomega.Expect(movedUp[cmd]).To(gomega.BeTrue(),
				"guard-tightened prod command %q must move up", cmd)
		}
		for cmd := range guardTightenedForcePush {
			gomega.Expect(movedUp[cmd]).To(gomega.BeTrue(),
				"guard-tightened force-push command %q must move up", cmd)
		}
		for cmd := range guardTightenedMerge {
			gomega.Expect(movedUp[cmd]).To(gomega.BeTrue(),
				"guard-tightened merge command %q must move up", cmd)
		}
		for cmd := range movedDown {
			gomega.Expect(quotedBracketLowered[cmd] || readOnlyProdLowered[cmd]).To(gomega.BeTrue(),
				"unexpected downward move %q", cmd)
		}
	})

	// The compact origin/master golden table is regenerated when BASELINE_BIN
	// names a classifier built from origin/master and BASELINE_SOURCE names the
	// revision it came from; the source is never hand-written.
	ginkgo.It("generates the compact baseline when BASELINE_BIN is set", func() {
		bin := os.Getenv("BASELINE_BIN")
		if bin == "" {
			ginkgo.Skip("BASELINE_BIN not set")
		}
		source := os.Getenv("BASELINE_SOURCE")
		gomega.Expect(source).NotTo(gomega.BeEmpty(),
			"BASELINE_SOURCE must name the origin/master revision the binary was built from")
		corpus := differentialCorpus()
		generated := generatedSet()
		compact := compactBaseline{
			Source:             source,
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
			err := command.Run()
			gomega.Expect(err).NotTo(gomega.HaveOccurred(),
				"baseline failed for %q: %s", cmd, errOut.String())
			var verdict struct {
				Tier string `json:"tier"`
			}
			gomega.Expect(json.Unmarshal(bytes.TrimSpace(out.Bytes()), &verdict)).
				To(gomega.Succeed(), "parse baseline for %q (%s)", cmd, out.String())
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
		gomega.Expect(os.MkdirAll("testdata", 0o755)).To(gomega.Succeed())
		payload, err := json.MarshalIndent(compact, "", "  ")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(baselinePath, payload, 0o644)).To(gomega.Succeed())
	})
})
