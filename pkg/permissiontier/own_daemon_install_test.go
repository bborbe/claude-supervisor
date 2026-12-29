// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The operator-only form for installing or upgrading one of our own daemons
// through Homebrew. The card that exposed the gap was an approve-run card for
// `brew upgrade --cask attention-controller`: the classifier rated it `manager`
// while gate-answer-check refused it to every manager, so the store sent it to
// the producer's goal manager and it climbed goal -> topic -> fleet -> operator.
var _ = ginkgo.Describe("own-daemon-install", func() {
	entries := loadAllowlist()

	ginkgo.DescribeTable("an install or upgrade of one of our own daemons is operator-only",
		func(command string) {
			verdict := TierFor("Bash", map[string]any{"command": command}, entries, Context{})
			gomega.Expect(verdict.Tier).To(gomega.Equal("operator"), command)
			gomega.Expect(verdict.Form).NotTo(gomega.BeNil(), command)
			gomega.Expect(*verdict.Form).To(gomega.Equal("own-daemon-install"), command)
		},
		ginkgo.Entry("upgrade attention-controller", "brew upgrade --cask attention-controller"),
		ginkgo.Entry("upgrade claude-wrapper", "brew upgrade --cask claude-wrapper"),
		ginkgo.Entry("install attention-controller", "brew install --cask attention-controller"),
		ginkgo.Entry("reinstall claude-wrapper", "brew reinstall --cask claude-wrapper"),
		ginkgo.Entry("upgrade both casks", "brew upgrade --cask attention-controller claude-wrapper"),
		ginkgo.Entry("cask flag equals form", "brew upgrade --cask=attention-controller"),
		ginkgo.Entry("bare operand without --cask", "brew upgrade claude-wrapper"),
	)

	// Controls: a read-only Homebrew command, a Homebrew install that names
	// nothing of ours, and a harmless read-only command keep the tier they had
	// before the form existed. The form must not widen the operator's board.
	ginkgo.DescribeTable("the control commands keep the tier they have today",
		func(command, wantTier string) {
			gomega.Expect(DeployForm(nil, strings.Fields(command))).To(gomega.BeEmpty(), command)

			verdict := TierFor("Bash", map[string]any{"command": command}, entries, Context{})
			gomega.Expect(verdict.Tier).To(gomega.Equal(wantTier), command)
			gomega.Expect(verdict.Form).To(gomega.BeNil(), command)
		},
		ginkgo.Entry("brew info names our cask but only reads", "brew info attention-controller", "manager"),
		ginkgo.Entry("brew list names our cask but only reads", "brew list --cask attention-controller", "manager"),
		ginkgo.Entry("brew install of another cask", "brew install --cask firefox", "manager"),
		ginkgo.Entry("brew upgrade of another cask", "brew upgrade --cask firefox", "manager"),
		ginkgo.Entry("brew upgrade of another cask without --cask", "brew upgrade firefox", "manager"),
		ginkgo.Entry("a lookalike cask name", "brew install --cask attention-controller-fork", "manager"),
		ginkgo.Entry("leading global flag on info", "brew --verbose info attention-controller", "manager"),
		ginkgo.Entry("leading global flag on another cask", "brew --verbose install --cask firefox", "manager"),
		ginkgo.Entry("formula-only upgrade", "brew upgrade --formula", "manager"),
		ginkgo.Entry("formulae-only upgrade", "brew upgrade --formulae", "manager"),
		ginkgo.Entry("formula-only upgrade of another formula", "brew upgrade --formula firefox", "manager"),
		ginkgo.Entry("brew cache with expansion", "brew --cache $FORMULA", "manager"),
		ginkgo.Entry("brew prefix with expansion", "brew --prefix $FORMULA", "manager"),
		ginkgo.Entry("brew info with expansion", "brew info --json=v2 $FORMULA", "manager"),
		ginkgo.Entry("value-taking flag on another formula", "brew upgrade --language en firefox", "manager"),
		ginkgo.Entry("foreign cask with spaced input redirect", "brew upgrade --cask firefox < /dev/null", "manager"),
		ginkgo.Entry("foreign cask with spaced both-stream redirect", "brew upgrade --cask firefox >& /dev/null", "manager"),
		ginkgo.Entry("foreign cask with attached input redirect", "brew install --cask firefox</dev/null", "manager"),
		ginkgo.Entry("foreign cask with attached both-stream redirect", "brew upgrade --cask firefox&>/dev/null", "manager"),
		ginkgo.Entry("brew info with attached input redirect", "brew info attention-controller</dev/null", "manager"),
		ginkgo.Entry("formula-only upgrade naming our cask", "brew upgrade --formula attention-controller", "manager"),
		ginkgo.Entry("formula-only install naming our cask", "brew install --formula claude-wrapper", "manager"),
		ginkgo.Entry("formulae-only upgrade naming our cask", "brew upgrade --formulae claude-wrapper", "manager"),
		ginkgo.Entry("env -S brew info", "env -S 'brew info attention-controller'", "manager"),
		ginkgo.Entry("xargs brew info", "xargs brew info attention-controller", "manager"),
		ginkgo.Entry("xargs formula-only upgrade", "xargs brew upgrade --formula", "manager"),
		ginkgo.Entry("xargs formula-only install", "xargs brew install --formula firefox", "manager"),
		ginkgo.Entry("interpreter text names another cask",
			`python3 -c "import os; os.system('brew upgrade --cask firefox')"`, "manager"),
		ginkgo.Entry("heredoc names another cask",
			"cat <<'EOF'\nbrew upgrade --cask firefox\nEOF", "manager"),
		ginkgo.Entry("env -iS brew info", "env -iS 'brew info attention-controller'", "manager"),
		ginkgo.Entry("timeout value flag with non-brew expansion",
			"timeout -s KILL $CMD ls", "manager"),
		ginkgo.Entry("empty appdir value with foreign cask",
			`brew install --appdir "" firefox`, "manager"),
		ginkgo.Entry("empty appdir value on foreign upgrade",
			`brew upgrade --appdir "" firefox`, "manager"),
		ginkgo.Entry("brew bundle dump", "brew bundle dump", "manager"),
		ginkgo.Entry("brew bundle cleanup", "brew bundle cleanup", "manager"),
		ginkgo.Entry("brew bundle list", "brew bundle list", "manager"),
		ginkgo.Entry("quoted redirect with foreign cask", `brew install ">" firefox`, "manager"),
		ginkgo.Entry("brew info quoted redirect", `brew info ">" attention-controller`, "manager"),
		ginkgo.Entry("harmless read-only command", "ls -la", "allowlist"),
	)

	ginkgo.DescribeTable("a tap-qualified name, an expansion operand or a leading global flag still reaches the operator",
		func(command, wantForm string) {
			verdict := TierFor("Bash", map[string]any{"command": command}, entries, Context{})
			gomega.Expect(verdict.Tier).To(gomega.Equal("operator"), command)
			if wantForm != "" {
				gomega.Expect(verdict.Form).NotTo(gomega.BeNil(), command)
				gomega.Expect(*verdict.Form).To(gomega.Equal(wantForm), command)
			}
		},
		ginkgo.Entry("tap-qualified claude-wrapper", "brew upgrade --cask bborbe/tap/claude-wrapper", "own-daemon-install"),
		ginkgo.Entry("tap-qualified attention-controller", "brew install --cask bborbe/tap/attention-controller", "own-daemon-install"),
		ginkgo.Entry("tap-qualified in --cask=", "brew upgrade --cask=bborbe/tap/claude-wrapper", "own-daemon-install"),
		ginkgo.Entry("leading global flag before upgrade", "brew --verbose upgrade --cask attention-controller", "own-daemon-install"),
		ginkgo.Entry("leading global flag before install", "brew --debug install --cask claude-wrapper", "own-daemon-install"),
		ginkgo.Entry("operand-less brew upgrade", "brew upgrade", "own-daemon-install"),
		ginkgo.Entry("operand-less brew upgrade --cask", "brew upgrade --cask", "own-daemon-install"),
		ginkgo.Entry("operand-less brew upgrade --cask with flag", "brew upgrade --cask --greedy", "own-daemon-install"),
		ginkgo.Entry("leading global flag on operand-less upgrade", "brew --verbose upgrade", "own-daemon-install"),
		ginkgo.Entry("redirect after operand-less upgrade", "brew upgrade >/dev/null", "own-daemon-install"),
		ginkgo.Entry("redirect after cask upgrade", "brew upgrade --cask >/dev/null", "own-daemon-install"),
		ginkgo.Entry("redirect with space", "brew upgrade > /tmp/brew.log", "own-daemon-install"),
		ginkgo.Entry("redirect before the command word", "> /tmp/brew.log brew upgrade", "own-daemon-install"),
		ginkgo.Entry("both-redirect operator", "brew upgrade &>/dev/null", "own-daemon-install"),
		ginkgo.Entry("stderr redirect", "brew upgrade 2>&1", "own-daemon-install"),
		ginkgo.Entry("redirect chain", "brew upgrade >/dev/null 2>&1", "own-daemon-install"),
		ginkgo.Entry("cask upgrade with redirect chain", "brew upgrade --cask > /tmp/out 2>&1", "own-daemon-install"),
		ginkgo.Entry("pipe after operand-less upgrade", "brew upgrade | cat", "own-daemon-install"),
		ginkgo.Entry("pipe after cask upgrade", "brew upgrade --cask | tee /tmp/log", "own-daemon-install"),
		ginkgo.Entry("semicolon chain before upgrade", "echo starting; brew upgrade --cask", "own-daemon-install"),
		ginkgo.Entry("and-chain before upgrade", "true && brew upgrade --cask attention-controller", "own-daemon-install"),
		ginkgo.Entry("and-chain after upgrade", "brew upgrade --cask attention-controller && echo done", "own-daemon-install"),
		ginkgo.Entry("env prefix", "FOO=1 brew upgrade --cask attention-controller", "own-daemon-install"),
		ginkgo.Entry("command prefix", "command brew upgrade --cask attention-controller", "own-daemon-install"),
		ginkgo.Entry("command prefix operand-less", "command brew upgrade", "own-daemon-install"),
		ginkgo.Entry("full path brew", "/opt/homebrew/bin/brew upgrade --cask attention-controller", "own-daemon-install"),
		ginkgo.Entry("full path brew operand-less", "/opt/homebrew/bin/brew upgrade", "own-daemon-install"),
		ginkgo.Entry("sh -c wrapper", "sh -c 'brew upgrade --cask attention-controller'", "own-daemon-install"),
		ginkgo.Entry("bash -c wrapper operand-less", `bash -c "brew upgrade"`, "own-daemon-install"),
		ginkgo.Entry("env wrapper", "env FOO=1 brew upgrade --cask claude-wrapper", "own-daemon-install"),
		ginkgo.Entry("time wrapper with redirect", "time brew upgrade >/dev/null", "own-daemon-install"),
		ginkgo.Entry("nohup wrapper with redirect", "nohup brew upgrade --cask >/dev/null", "own-daemon-install"),
		ginkgo.Entry("timeout wrapper with redirect", "timeout 5 brew upgrade >/dev/null", "own-daemon-install"),
		ginkgo.Entry("env wrapper with redirect", "env FOO=1 brew upgrade >/dev/null", "own-daemon-install"),
		ginkgo.Entry("command wrapper with redirect", "command brew upgrade >/dev/null", "own-daemon-install"),
		ginkgo.Entry("time wrapper with spaced redirect", "time brew upgrade > /dev/null", "own-daemon-install"),
		ginkgo.Entry("xargs wrapper with redirect", "xargs -n 1 brew upgrade >/dev/null", "own-daemon-install"),
		ginkgo.Entry("find exec with redirect", "find . -name x -exec brew upgrade \\; >/dev/null", "own-daemon-install"),
		ginkgo.Entry("loop-resolved brew with redirect", "for c in brew; do $c upgrade >/dev/null; done", "own-daemon-install"),
		ginkgo.Entry("loop-resolved brew", "for c in brew; do $c upgrade; done", "own-daemon-install"),
		ginkgo.Entry("loop-resolved cask with redirect", "for c in brew; do $c upgrade --cask attention-controller >/dev/null; done", "own-daemon-install"),
		ginkgo.Entry("redirect target equals operand", "brew reinstall --cask claude-wrapper > claude-wrapper", "own-daemon-install"),
		ginkgo.Entry("value-taking flag before operand-less upgrade", "brew upgrade --appdir /Applications", "own-daemon-install"),
		ginkgo.Entry("value-taking flag on cask upgrade", "brew upgrade --cask --appdir /Applications", "own-daemon-install"),
		ginkgo.Entry("expansion operand", "brew upgrade --cask $CASK", ""),
		ginkgo.Entry("nested substitution operand", "brew upgrade --cask $(echo claude-wrapper)", ""),
		ginkgo.Entry("glob operand", "brew install claude-*", "unverifiable"),
		ginkgo.Entry("verb-position expansion", "brew $VERB claude-wrapper", "unverifiable"),
		ginkgo.Entry("verb-position expansion with cask flag", "brew $VERB --cask claude-wrapper", "unverifiable"),
		ginkgo.Entry("verb-position substitution", "brew $(echo upgrade) --cask claude-wrapper", "unverifiable"),
		ginkgo.Entry("xargs stdin operand", "echo attention-controller | xargs brew install", "unverifiable"),
		ginkgo.Entry("xargs stdin operand with flags", "xargs -n 1 brew install", "unverifiable"),
		ginkgo.Entry("xargs stdin operand with foreign cask", "xargs brew install --cask firefox", "unverifiable"),
		ginkgo.Entry("xargs explicit own cask", "xargs -n 1 brew install --cask claude-wrapper", "own-daemon-install"),
		ginkgo.Entry("xargs operand-less upgrade", "xargs -n 1 brew upgrade", "own-daemon-install"),
		ginkgo.Entry("env -S install", "env -S 'brew install claude-wrapper'", "own-daemon-install"),
		ginkgo.Entry("env -S upgrade", `env -S "brew upgrade --cask attention-controller"`, "own-daemon-install"),
		ginkgo.Entry("env --split-string install", "env --split-string='brew reinstall claude-wrapper'", "own-daemon-install"),
		ginkgo.Entry("env -S attached install", "env -S'brew install claude-wrapper'", "own-daemon-install"),
		ginkgo.Entry("spaced both-stream redirect after upgrade", "brew upgrade >& /dev/null", "own-daemon-install"),
		ginkgo.Entry("spaced stderr both-stream redirect after upgrade", "brew upgrade 2>& /dev/null", "own-daemon-install"),
		ginkgo.Entry("xargs spaced both-stream redirect", "xargs -n 1 brew upgrade >& /dev/null", "own-daemon-install"),
		ginkgo.Entry("xargs spaced stderr both-stream redirect", "xargs -n 1 brew upgrade 2>& /dev/null", "own-daemon-install"),
		ginkgo.Entry("spaced input redirect", "brew upgrade < /dev/null", "own-daemon-install"),
		ginkgo.Entry("cask upgrade with spaced input redirect", "brew upgrade --cask claude-wrapper < /dev/null", "own-daemon-install"),
		ginkgo.Entry("attached input redirect on cask operand", "brew install --cask claude-wrapper</dev/null", "own-daemon-install"),
		ginkgo.Entry("attached input redirect on bare operand", "brew install claude-wrapper<file", "own-daemon-install"),
		ginkgo.Entry("attached input redirect with space after cask", "brew upgrade --cask attention-controller< /dev/null", "own-daemon-install"),
		ginkgo.Entry("attached both-stream redirect on operand", "brew install claude-wrapper&>/dev/null", "own-daemon-install"),
		ginkgo.Entry("attached both-stream redirect on bare operand", "brew upgrade claude-wrapper&>/dev/null", "own-daemon-install"),
		ginkgo.Entry("attached input redirect on command word", "brew</dev/null install claude-wrapper", "own-daemon-install"),
		ginkgo.Entry("env -S shell -c", `env -S 'sh -c "brew upgrade"'`, "own-daemon-install"),
		ginkgo.Entry("env -S xargs", "env -S 'xargs brew install'", "unverifiable"),
		ginkgo.Entry("env -S assignment prefix", "env -S 'FOO=1 brew upgrade --cask attention-controller'", "own-daemon-install"),
		ginkgo.Entry("env -S nohup wrapper", "env -S 'nohup brew upgrade'", "own-daemon-install"),
		ginkgo.Entry("env -S timeout wrapper", "env -S 'timeout 5 brew upgrade'", "own-daemon-install"),
		ginkgo.Entry("loop variable after wrapper value flag",
			"for c in brew; do env -u FOO $c install claude-wrapper; done", "own-daemon-install"),
		ginkgo.Entry("loop variable after wrapper upgrade",
			"for c in brew; do env -u FOO $c upgrade >/dev/null; done", "own-daemon-install"),
		ginkgo.Entry("interpreter text", `python3 -c "import os; os.system('brew upgrade --cask claude-wrapper')"`, "own-daemon-install"),
		ginkgo.Entry("heredoc text", "cat <<'EOF'\nbrew upgrade --cask claude-wrapper\nEOF", "own-daemon-install"),
		ginkgo.Entry("xargs -J replstr value flag",
			"echo claude-wrapper | xargs -J % brew install %", "unverifiable"),
		ginkgo.Entry("xargs -R value flag",
			"echo claude-wrapper | xargs -R % brew install", "unverifiable"),
		ginkgo.Entry("wrapper value flag hides command expansion",
			"timeout -s KILL $CMD install claude-wrapper", "unverifiable"),
		ginkgo.Entry("wrapper value flag hides upgrade expansion",
			"timeout -s KILL $CMD upgrade", "unverifiable"),
		ginkgo.Entry("flock value flag hides command expansion",
			"flock -w 5 $LOCK $CMD install claude-wrapper", "unverifiable"),
		ginkgo.Entry("env clustered -iS install", "env -iS 'brew install claude-wrapper'", "own-daemon-install"),
		ginkgo.Entry("env clustered -iS upgrade", "env -iS 'brew upgrade'", "own-daemon-install"),
		ginkgo.Entry("env -S embedded stderr redirect", `env -S "brew upgrade 2>/dev/null"`, "own-daemon-install"),
		ginkgo.Entry("env -S cask with embedded redirect",
			`env -S "brew install --cask claude-wrapper 2>/dev/null"`, "own-daemon-install"),
		ginkgo.Entry("empty appdir value with own cask",
			`brew install --appdir "" attention-controller`, "own-daemon-install"),
		ginkgo.Entry("empty appdir value on cask upgrade",
			`brew upgrade --appdir "" claude-wrapper`, "own-daemon-install"),
		ginkgo.Entry("loop expansion over 64 combinations fails closed",
			"for a in 1 2 3 4 5 6 7 8 9; do for b in 1 2 3 4 5 6 7 8 9; do env -u FOO $CMD $a $b install claude-wrapper; done; done",
			"unverifiable"),
		ginkgo.Entry("env -S passthrough timeout value flag",
			"env -S 'timeout -s KILL brew upgrade'", "own-daemon-install"),
		ginkgo.Entry("env -S passthrough nice value flag",
			"env -S 'nice -n 5 brew upgrade'", "own-daemon-install"),
		ginkgo.Entry("brew bundle", "brew bundle", "unverifiable"),
		ginkgo.Entry("brew bundle install", "brew bundle install", "unverifiable"),
		ginkgo.Entry("brew bundle with file", "brew bundle --file=/tmp/Brewfile", "unverifiable"),
		ginkgo.Entry("brew bundle exec", "brew bundle exec brew upgrade", "unverifiable"),
		ginkgo.Entry("quoted redirect word before own cask",
			`brew install ">" attention-controller`, "own-daemon-install"),
		ginkgo.Entry("escaped redirect word before own cask",
			`brew install \> claude-wrapper`, "own-daemon-install"),
		ginkgo.Entry("quoted cask with attached redirect",
			`brew install "claude-wrapper">/dev/null`, "own-daemon-install"),
		ginkgo.Entry("quoted less-than word before own cask",
			`brew install "<" attention-controller`, "own-daemon-install"),
	)

	ginkgo.It("does not panic on a redirect-only loop body", func() {
		var verdict Verdict
		gomega.Expect(func() {
			verdict = TierFor("Bash", map[string]any{"command": "for f in out; do > $f; done"}, entries, Context{})
		}).NotTo(gomega.Panic())
		gomega.Expect(verdict.Tier).To(gomega.Equal("manager"))
	})

	ginkgo.It("does not panic when xargs has only redirect targets", func() {
		for _, command := range []string{"> xargs > /dev/null", "xargs > /dev/null", "> /dev/null xargs"} {
			gomega.Expect(func() {
				TierFor("Bash", map[string]any{"command": command}, entries, Context{})
			}).NotTo(gomega.Panic(), command)
		}
	})

	ginkgo.It("never panics and never rates an own-daemon install manager across wrappers, redirects and operands", func() {
		verbs := []string{"install", "upgrade", "reinstall"}
		wrappers := []string{"none", "env", "command", "time", "nohup", "timeout", "xargs", "find", "loop"}
		redirects := []string{"none", "before", "after", "same", "stderr"}
		operands := []struct {
			name   string
			suffix string
			own    bool
		}{
			{"own-attention", " --cask attention-controller", true},
			{"own-wrapper", " --cask claude-wrapper", true},
			{"foreign", " --cask firefox", false},
			{"none", "", false},
			{"variable", " --cask $CASKS", true},
		}
		for _, verb := range verbs {
			for _, wrapper := range wrappers {
				for _, redirect := range redirects {
					for _, operand := range operands {
						core := "brew " + verb + operand.suffix
						target := "/tmp/r.log"
						if operand.suffix != "" {
							target = strings.TrimPrefix(strings.TrimSpace(operand.suffix), "--cask ")
						}
						before, after := "", ""
						switch redirect {
						case "before":
							before = "> " + target + " "
						case "after":
							after = " >" + target
						case "same":
							after = " > " + target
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
						var verdict Verdict
						gomega.Expect(func() {
							verdict = TierFor(
								"Bash", map[string]any{"command": cmd}, entries, Context{},
							)
						}).NotTo(gomega.Panic(), "command %q", cmd)
						wantOperator := operand.own ||
							(operand.name == "none" && verb == "upgrade") ||
							wrapper == "xargs"
						if wantOperator {
							gomega.Expect(verdict.Tier).To(gomega.Equal("operator"),
								"command %q (wrapper=%s redirect=%s)", cmd, wrapper, redirect)
						} else {
							gomega.Expect(verdict.Tier).To(gomega.Equal("manager"),
								"command %q (wrapper=%s redirect=%s)", cmd, wrapper, redirect)
						}
					}
				}
			}
		}
	})

	ginkgo.It("keeps redirect targets in the prod and secret path checks", func() {
		for _, tc := range []struct {
			command string
			form    string
		}{
			{"echo x > /srv/app-prod/config", "prod"},
			{"echo x > ~/.netr?", "secret"},
			{"echo x > ~/.claude", "secret"},
		} {
			verdict := TierFor("Bash", map[string]any{"command": tc.command}, entries, Context{})
			gomega.Expect(verdict.Tier).To(gomega.Equal("operator"), tc.command)
			gomega.Expect(verdict.Form).NotTo(gomega.BeNil(), tc.command)
			gomega.Expect(*verdict.Form).To(gomega.Equal(tc.form), tc.command)
		}
		control := TierFor("Bash", map[string]any{"command": "echo x > /tmp/out.log"}, entries, Context{})
		gomega.Expect(control.Tier).NotTo(gomega.Equal("operator"))
	})

	ginkgo.It("keeps brew services restart at service-restart", func() {
		gomega.Expect(DeployForm(nil, []string{"brew", "services", "restart", "attention-controller"})).
			To(gomega.Equal("service-restart"))
	})
})
