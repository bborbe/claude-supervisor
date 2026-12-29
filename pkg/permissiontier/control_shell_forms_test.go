// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// Shell control forms whose test command takes a variable operand (`if [ "$r"
// != "0" ]`, `while [ -n "$x" ]`, `! [ … ]`, `elif [ … ]`) are ordinary
// manager-tier commands. The `[` command name is literal, not a glob or an
// expansion. Own-daemon installs inside such blocks still go to the operator.
var _ = ginkgo.Describe("shell control forms with variable operands", func() {
	entries := loadAllowlist()

	ginkgo.DescribeTable("a control form with a variable operand keeps its manager tier",
		func(command string) {
			verdict := TierFor("Bash", map[string]any{"command": command}, entries, Context{})
			gomega.Expect(verdict.Tier).To(gomega.Equal("manager"), command)
			gomega.Expect(verdict.Form).To(gomega.BeNil(), command)
		},
		ginkgo.Entry("if [ ] variable test", `if [ "$r" != "0" ]; then echo x; fi`),
		ginkgo.Entry("if [ ] default expansion", `if [ "${r:-0}" != "0" ]; then echo x; exit 0; fi`),
		ginkgo.Entry("while [ ] variable test", `while [ "$r" != "0" ]; do echo x; done`),
		ginkgo.Entry("until [ ] variable test", `until [ "$r" = "0" ]; do echo x; done`),
		ginkgo.Entry("elif [ ] variable test", `if true; then echo x; elif [ "$r" != "0" ]; then echo y; fi`),
		ginkgo.Entry("negated [ ] test", `! [ "$r" = "0" ]`),
		ginkgo.Entry("[ ] file test chain", `[ -f "$f" ] && echo x`),
		ginkgo.Entry("while [ ] non-empty test", `while [ -n "$x" ]; do echo y; done`),
		ginkgo.Entry("if else variable test", `if [ "$r" != "0" ]; then echo x; else echo y; fi`),
		ginkgo.Entry("if [[ ]] variable test", `if [[ "$r" != "0" ]]; then echo x; fi`),
		ginkgo.Entry("if test variable test", `if test "$r" != "0"; then echo x; fi`),
		ginkgo.Entry("case variable match", `case "$r" in 0) echo zero;; *) echo other;; esac`),
		ginkgo.Entry("find with glob operands", `find . -name 'a*' -o -name 'b*'`),
		ginkgo.Entry("grep with glob pattern", `grep -o '\[\[[^]]*\]\]' file`),
		ginkgo.Entry("for loop with [ ] body", `for f in a b; do [ -e "$f" ] && echo x; done`),
		ginkgo.Entry("path-qualified [ test", `/bin/[ -f x ]`),
	)

	ginkgo.DescribeTable("own-daemon installs inside control forms stay operator",
		func(command, wantForm string) {
			verdict := TierFor("Bash", map[string]any{"command": command}, entries, Context{})
			gomega.Expect(verdict.Tier).To(gomega.Equal("operator"), command)
			gomega.Expect(verdict.Form).NotTo(gomega.BeNil(), command)
			gomega.Expect(*verdict.Form).To(gomega.Equal(wantForm), command)
		},
		ginkgo.Entry("if [ ] cask upgrade",
			`if [ "$r" != "0" ]; then brew upgrade --cask claude-wrapper; fi`,
			"own-daemon-install"),
		ginkgo.Entry("while [ ] cask install",
			`while [ -n "$x" ]; do brew install --cask attention-controller; done`,
			"own-daemon-install"),
		ginkgo.Entry("until [ ] cask install",
			`until [ "$r" = "0" ]; do brew install --cask claude-wrapper; done`,
			"own-daemon-install"),
		ginkgo.Entry("elif [ ] cask upgrade",
			`if true; then echo x; elif [ "$r" != "0" ]; then brew upgrade --cask attention-controller; fi`,
			"own-daemon-install"),
		ginkgo.Entry("[ ] && cask upgrade",
			`[ "$r" = "0" ] && brew upgrade --cask claude-wrapper`,
			"own-daemon-install"),
		ginkgo.Entry("if [ ] operand-less upgrade",
			`if [ "$r" != "0" ]; then brew upgrade; fi`,
			"own-daemon-install"),
		ginkgo.Entry("if [ ] $CMD install",
			`if [ "$r" != "0" ]; then $CMD install claude-wrapper; fi`,
			"unverifiable"),
		ginkgo.Entry("$CMD install as command word",
			`$CMD install claude-wrapper`,
			"unverifiable"),
		ginkgo.Entry("$CMD upgrade as command word",
			`$CMD upgrade`,
			"unverifiable"),
		ginkgo.Entry("[ ] chain $CMD install",
			`[ "$r" = "0" ] && $CMD install claude-wrapper`,
			"unverifiable"),
		ginkgo.Entry("glob command word with verb expansion",
			`br?w $VERB claude-wrapper`,
			"unverifiable"),
		ginkgo.Entry("glob path command word with verb expansion",
			`/opt/homebrew/bin/bre* "$V" claude-wrapper`,
			"unverifiable"),
		ginkgo.Entry("glob command word after [ ] chain",
			`[ -f x ] && br?w $V attention-controller`,
			"unverifiable"),
		ginkgo.Entry("glob command word with verb expansion only",
			`br?w $VERB`,
			"unverifiable"),
		ginkgo.Entry("glob command word with glob verb",
			`br?w inst* claude-wrapper`,
			"unverifiable"),
		ginkgo.Entry("glob command word with glob upgrade verb",
			`br?w upgrad? claude-wrapper`,
			"unverifiable"),
		ginkgo.Entry("negated bracket command word with install verb",
			`[!x]rew install claude-wrapper`,
			"unverifiable"),
		ginkgo.Entry("negated bracket command word with verb expansion",
			`[!x]rew $V claude-wrapper`,
			"unverifiable"),
		ginkgo.Entry("glob command word with bundle verb",
			`br?w bundle`,
			"unverifiable"),
		ginkgo.Entry("timeout value flag hides bundle verb expansion",
			`timeout 5 $CMD bundle`,
			"unverifiable"),
		ginkgo.Entry("POSIX class bracket command word",
			`[[:alpha:]]rew install claude-wrapper`,
			"unverifiable"),
		ginkgo.Entry("mixed glob and bracket command word with leading ?",
			`?r[e]w install claude-wrapper`,
			"unverifiable"),
		ginkgo.Entry("mixed glob and bracket command word with leading *",
			`*[e]w install claude-wrapper`,
			"unverifiable"),
		ginkgo.Entry("mixed glob and bracket command word with infix ?",
			`b?[e]w $V claude-wrapper`,
			"unverifiable"),
		ginkgo.Entry("path-qualified mixed glob and bracket command word",
			`/opt/homebrew/bin/?r[e]w bundle`,
			"unverifiable"),
		ginkgo.Entry("mixed glob and bracket command word with infix *",
			`br*[w] bundle`,
			"unverifiable"),
	)
})
