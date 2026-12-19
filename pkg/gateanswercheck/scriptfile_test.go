// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package gateanswercheck_test

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/gateanswercheck"
)

var _ = ginkgo.Describe("RunsScriptFile", func() {
	ginkgo.It("fails closed on startup env vars, xargs wrappers and common launchers", func() {
		for _, cmd := range []string{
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
		} {
			gomega.Expect(gateanswercheck.RunsScriptFile(cmd, nil)).To(gomega.BeTrue(), cmd)
		}
	})
	ginkgo.It("allows plain commands", func() {
		for _, cmd := range []string{"ls -la /tmp", "cat file", "git status", "/usr/bin/true", "xargs -e ls", "xargs -E EOF cat", "xargs -n1 echo hi"} {
			gomega.Expect(gateanswercheck.RunsScriptFile(cmd, nil)).To(gomega.BeFalse(), cmd)
		}
	})
})
