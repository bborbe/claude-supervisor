// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package gateanswercheck_test

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/gateanswercheck"
	"github.com/bborbe/claude-supervisor/pkg/permissiontier"
)

var _ = ginkgo.Describe("RunsScriptFile", func() {
	lsOnly := []permissiontier.AllowlistEntry{{Tool: "Bash", Prefix: "ls"}}
	noEntries := []permissiontier.AllowlistEntry{}

	expectScript := func(entries []permissiontier.AllowlistEntry, cmds ...string) {
		for _, cmd := range cmds {
			gomega.Expect(gateanswercheck.RunsScriptFile(cmd, entries)).To(gomega.BeTrue(), cmd)
		}
	}
	expectPlain := func(entries []permissiontier.AllowlistEntry, cmds ...string) {
		for _, cmd := range cmds {
			gomega.Expect(gateanswercheck.RunsScriptFile(cmd, entries)).To(gomega.BeFalse(), cmd)
		}
	}

	ginkgo.Describe("fails closed", func() {
		ginkgo.It("on startup env vars, xargs wrappers and common launchers", func() {
			expectScript(nil,
				"ZDOTDIR=/tmp/evil zsh -c 'ls'",
				"XDG_CONFIG_HOME=/tmp/evil fish -c 'ls'",
				"SSH_ASKPASS=/tmp/evil ssh host",
				"HOME=/tmp/evil git status",
				"xargs env -S 'git -c alias.x=!sh x'",
				"xargs sudo evil",
				"xvfb-run -a bash /tmp/x.sh",
				"systemd-run --user bash /tmp/x.sh",
				"dbus-run-session bash x.sh",
				"pkexec bash x.sh", "xargs env", "xargs nohup", "xargs nice", "xargs timeout 1", "xargs env -u FOO", "xargs -I{} env {}", "echo $((1+$\\\n(bash /tmp/x.sh)))", "cat <<EO\\\nF\nbody\nEOF", "echo \"$(echo 'a\"b')\" \"$\\\n(bash x)\"", "xargs -e git -c core.pager='!sh' log", "xargs -E git -c core.pager='!sh' log", "xargs -E EOF -c core.pager='!sh' log",
			)
		})

		ginkgo.It("on ash and other POSIX shells", func() {
			expectScript(nil,
				"ash -c 'echo hi'",
				"ash /tmp/x.sh",
				"mksh -c 'echo hi'",
				"pdksh -c 'echo hi'",
				"yash /tmp/x.sh",
				"posh -c 'echo hi'",
				"oksh -c 'echo hi'",
				"busybox sh -c 'ls'",
			)
		})

		ginkgo.It("on interpreter invocations", func() {
			expectScript(nil,
				"python3 -c 'print(1)'",
				"python3 /tmp/x.py",
				"python3.11 -c 'x'",
				"python3.12 /tmp/x.py",
				"perl5.38 -e 1",
				"ruby3.2 -e 1",
				"php8.2 -r 1",
				"lua5.4 /tmp/x.lua",
				"bash5.2 -c 'sh x'",
				"bash-5.2 /tmp/x.sh",
				"zsh-5.9 -c 'x'",
				"tclsh8.6 /tmp/x.tcl",
				"node22 -e 1",
				"gawk-5.1 'BEGIN{system(\"x\")}'",
				"pypy3.10 -c 1",
				"ksh93 -c 'x'",
				"dash0.5 -c 'x'",
				"ash0.5 /tmp/x.sh",
				"node -e '1'",
				"deno eval 'x'",
				"bun -e 'x'",
				"perl -e '1'",
				"ruby -e '1'",
				"php -r '1'",
				"tsx /tmp/x.ts",
				"ts-node /tmp/x.ts",
				"osascript -e 'x'",
				"Rscript /tmp/x.R",
				"tclsh /tmp/x.tcl",
				"pwsh -c 'x'",
				"awk 'BEGIN{system(\"x\")}'",
				"lua /tmp/x.lua",
				"expect -c 'spawn sh'",
				"wish /tmp/x.tcl",
				"julia /tmp/x.jl",
				"java -jar /tmp/x.jar",
				"R -f /tmp/x.R",
				"swift /tmp/x.swift",
				"elixir /tmp/x.exs",
				"groovy /tmp/x.groovy",
				"bash /tmp/x.sh",
				"bash -s",
				"bash -i",
			)
		})

		ginkgo.It("on git config and subcommand execution", func() {
			expectScript(nil,
				"git -c core.pager='!sh' status",
				"git -c alias.x='!sh' x",
				"git -c filter.x.smudge='sh x' status",
				"git -c diff.x.textconv=x status",
				"git -c remote.origin.receivepack='sh x' push",
				"git -c remote.origin.uploadpack='sh x' fetch",
				"git config remote.origin.receivepack 'sh x'",
				"git rebase --exec 'sh x'",
				"git difftool --extcmd='sh x'",
				"git bisect run sh x",
				"git submodule foreach 'sh x'",
				"git submodule--helper foreach sh x",
				"git config alias.x '!sh'",
				"git --exec-path=/tmp/x status",
				"git --config-env=core.pager=FOO status",
				"git clone ext::sh x",
				"git ls-remote ext::sh",
				"git config remote.origin.url ext::sh",
				"git hook run pre-commit",
				"git merge -s evil",
				"git pull -s evil",
				"git cherry-pick -s evil",
				"git merge --strategy-option=ours",
				"git help status",
				"git p4 sync",
				"git svn clone x",
				"git log --grep='a::b'",
				"git grep --open-files-in-pager='sh x' pat",
				"git grep -O'bash x' pat",
				"git grep -O sh x pat",
				"git filter-branch --tree-filter 'sh x' HEAD",
				"git filter-branch HEAD",
				"git archive --exec='sh x' HEAD",
				"git fetch --upload-pack='sh x' origin",
				"git fetch --exec 'sh x'",
				"git push --receive-pack='sh x' origin",
				"git push --exec='sh x' origin",
				"git clone -u'sh x' repo",
				"git clone --upload-pack='sh x' repo",
				"git clone -c core.hooksPath=/tmp/x repo",
				"git clone --config core.hooksPath=/tmp/x repo",
				"git clone --template=/tmp/t repo",
				"git clone --template /tmp/t repo",
				"git clone -qu 'sh x' repo",
				"git clone -qu'sh x' repo",
				"git ls-remote --upload-pack='sh x' origin",
				"git pull --upload-pack='sh x' origin",
				"git mergetool",
				"git difftool",
				"git gui",
				"git instaweb",
				"git send-email",
				"git credential fill",
				"git rebase -i HEAD~2",
				"git rebase --interactive HEAD~2",
				"git config -e",
				"git config --edit",
				"git config --global --edit",
				"git commit -e",
				"git commit --edit",
				"git commit --edi",
				"git commit -ae",
				"git commit -ne",
				"git tag -e v1",
				"git tag -ae v1",
				"git merge --edi",
				"git branch --edit-description",
				"git branch --edit-desc",
				"git config --edi",
				"git notes edit",
				"git add -e file",
			)
		})

		ginkgo.It("on shell builtins that execute commands", func() {
			expectScript(nil,
				"eval 'sh x'",
				"eval sh x",
				"source /tmp/x.sh",
				". /tmp/x.sh",
				"command eval 'sh x'",
				"builtin source /tmp/x.sh",
				"fc",
				"fc -s",
				"fc -e sh",
				"hash -p /tmp/x sh",
				"enable -f /tmp/x.so x",
				"emulate sh -c 'sh x'",
				"autoload x",
				"vared x",
				"alias sh=/tmp/x",
				"=sh -c 'x'",
				"noglob sh x",
				"nocorrect sh x",
			)
		})

		ginkgo.It("on unquoted glob expansion", func() {
			expectScript(nil,
				"sh* -c 'x'",
				"?h -c 'x'",
				"s[h] -c 'x'",
				"ba?h x",
				"[s]h x",
				"/bin/s? -c 'x'",
				"find . -name '*.go'",
				"git log --grep='foo*'",
				"xargs sh*",
			)
		})

		ginkgo.It("on substitution tokens in find and git argument position", func() {
			expectScript(nil,
				"find . $(echo -exec) sh {} \\;",
				"find . \"$(echo -exec)\" sh {} \\;",
				"find . -name $(ls)",
				"git $(echo rebase) --exec sh",
				"git \"$(echo rebase)\" --exec sh",
				"git log $(ls)",
				"git log $__SUBST__",
				"find . -name $__SUBST__",
			)
		})

		ginkgo.It("on shell brace expansion in command and find/git positions", func() {
			expectScript(nil,
				"{sh,x}",
				"{sh,-c}",
				"{ba,}sh -c 'sh x'",
				"find . {sh,x}",
				"git log {--exec,}",
				"xargs {sh,x}",
			)
		})

		ginkgo.It("on dangerous env assignments and wrappers", func() {
			expectScript(nil,
				"LD_PRELOAD=/tmp/x.so ls",
				"PATH=/tmp ls",
				"GIT_SSH_COMMAND=/tmp/x git status",
				"BASH_ENV=/tmp/x ls",
				"NODE_OPTIONS=--require=/tmp/x.js ls",
				"sudo ls",
				"env -S 'sh x'",
				"env -a name sh -c 'sh x'",
				"env -a name sh x",
				"env -P rel sh x",
				"env -i -a name sh x",
				"env $X=/tmp/x.so ls",
				"env ${X}=/tmp/x.so ls",
				"env FOO$X=/tmp/x.so ls",
				"export $X=/tmp/x.so",
				"declare -x $X=/tmp/x.so",
				"export $(echo LD_PRELOAD=/tmp/x.so)",
				"declare -x $(echo LD_PRELOAD=/tmp/x.so)",
				"export LD_PRELOAD=$(ls)",
				"X=LD_PRELOAD env $X=/tmp/x.so ls",
				"PS1='$(sh x)' true",
				"PROMPT_COMMAND='sh x' true",
				"LUA_INIT='sh x' true",
				"R_PROFILE=/tmp/x.R true",
				"EXINIT=':!sh' vim",
				"TAR_OPTIONS='--checkpoint-action=exec=sh' tar x",
				"RSYNC_RSH=/tmp/x rsync a b",
				"LD_DEBUG=help ls",
				"DYLD_FALLBACK_LIBRARY_PATH=/tmp ls",
				"JAVA_TOOL_OPTIONS=-javaagent:/tmp/x.jar java -version",
				"KUBE_EDITOR=/tmp/x kubectl edit x",
				"MANPAGER=sh man ls",
				"PERL5LIB=/tmp true",
				"RUBYLIB=/tmp true",
				"NODE_PATH=/tmp true",
				"timeout 5 sh /tmp/x.sh",
				"nohup sh x.sh",
				"command sh x",
				"exec sh x",
				"setsid sh x",
				"stdbuf -oL sh x",
				"watch sh x",
				"parallel sh x",
				"chroot / sh x",
				"unshare sh x",
			)
		})

		ginkgo.It("on substitutions, traps, keywords and find exec", func() {
			expectScript(nil,
				"echo $(bash x)",
				"echo `bash x`",
				"trap 'sh x' EXIT",
				"find . -exec sh {} \\;",
				"find . -execdir sh {} +",
				"find . -ok sh {} \\;",
				"coproc sh",
				"function f { sh; }",
				"{ sh x; }",
				"if true; then sh x; fi",
				"cat <<EOF\n$(bash x)\nEOF",
				"echo hi; sh x",
			)
		})

		ginkgo.It("on path-qualified commands and script extensions", func() {
			expectScript(nil,
				"./script",
				"/tmp/x",
				"./x.sh",
				"~/bin/x",
				"/usr/local/bin/tool",
				"/usr/bin/definitely-missing-binary",
			)
		})

		ginkgo.It("on xargs command parsing", func() {
			expectScript(nil,
				"xargs -c core.pager='!sh' log",
				"xargs -eE git -c core.pager='!sh' log",
				"xargs -E EOF sh",
				"xargs --eof=EOF sh",
				"xargs --process-slot-var=foo sh",
				"xargs -- sh",
				"xargs -n1 sh",
				"xargs -I{} sh {}",
				"xargs -I{} {}",
				"xargs -I {} {}",
				"xargs -I@ @",
				"xargs -i {}",
				"xargs --replace={} {}",
				"xargs -I{} echo {}",
				"xargs -i sh",
				"xargs -0 sh",
				"xargs -p sh",
				"xargs -t sh",
			)
		})
	})

	ginkgo.Describe("allows", func() {
		ginkgo.It("plain commands", func() {
			expectPlain(nil, "ls -la /tmp", "cat file", "git status", "/usr/bin/true", "[ -f /tmp/x ]", "test -f /tmp/x")
		})

		ginkgo.It("plain git commands", func() {
			expectPlain(nil,
				"git status",
				"git log -1",
				"git -C /tmp status",
				"git -c core.autocrlf=true status",
				"git commit -m 'msg'",
				"git rebase master",
				"git archive HEAD",
				"git fetch origin",
				"git push origin main",
				"git clone repo",
				"git ls-remote origin",
				"git config --get core.autocrlf",
				"git grep -e foo",
				"git log --extended-regexp -e foo",
				"git --version",
				"git --help",
				"git",
				"git commit --amend",
				"git merge --no-edit",
			)
		})

		ginkgo.It("safe env and wrapper forms", func() {
			expectPlain(nil, "FOO=bar ls", "env FOO=bar ls", "env -i ls", "nice -n 5 ls", "timeout 5 ls", "command ls")
		})

		ginkgo.It("plain pipelines, redirects and quoted heredocs", func() {
			expectPlain(nil,
				"echo $(ls)",
				"echo `ls`",
				"echo hi > /tmp/f",
				"echo hi >\n/tmp/f",
				"cat < /tmp/f",
				"cat <\n/tmp/f",
				"echo hi >&2",
				"echo hi >\"/tmp/f\"",
				"ls 2>&1",
				"find . -name x",
				"ls | wc -l",
				"echo hi && ls",
				"echo {a,b}",
				"ls {a,b}",
				"cat <<'EOF'\n$(sh x)\nEOF",
			)
		})

		ginkgo.It("xargs commands with safe payloads", func() {
			expectPlain(nil,
				"xargs -0 ls",
				"xargs",
				"xargs -e ls",
				"xargs -E EOF cat",
				"xargs -n1 echo hi",
				"xargs -r ls",
				"xargs --eof=EOF ls",
				"xargs -- ls",
				"xargs -I{} ls",
				"xargs --replace ls",
			)
		})

		ginkgo.It("inline shell bodies only when allowlisted and safe", func() {
			expectPlain(lsOnly,
				"bash -c 'ls'",
				"bash -c 'ls -la'",
				"bash -lc 'ls'",
				"bash -o pipefail -c 'ls'",
				"sh -c 'ls'",
				"zsh -c 'ls'",
				"ash -c 'ls'",
			)
			expectScript(lsOnly,
				"bash -c 'rm -rf /'",
				"bash -c 'ls; sh x'",
				"bash -c 'echo hi'",
			)
			expectScript(noEntries,
				"bash -c 'ls'",
				"sh -c 'ls'",
				"ash -c 'ls'",
			)
		})
	})
})
