// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg_test

import (
	"context"
	"os"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
)

var _ = Describe("OtherTerminal", func() {
	const ghostty = "50 1 ?? /Applications/Ghostty.app/Contents/MacOS/ghostty\n"
	const iterm = "51 1 ?? /Applications/iTerm.app/Contents/MacOS/iTerm2\n"
	const server = "10 1 ?? dtach -A /tmp/a.sock -r winch cc\n" +
		"11 10 ttys020 claude --resume x\n"
	const client = "12 60 ttys007 dtach -A /tmp/a.sock -r winch cc\n"

	var ctx context.Context
	var asked []string
	var shown map[string]string
	var scriptErr error

	BeforeEach(func() {
		ctx = context.Background()
		asked = nil
		shown = map[string]string{}
		scriptErr = nil
	})

	focus := func(table string) (*pkg.OtherTerminalFocus, error) {
		return pkg.NewOtherTerminal(
			func(context.Context) (pkg.DtachSnapshot, error) {
				return pkg.ParseDtachProcs(table), nil
			},
			func(_ context.Context, script string, tty string) (string, error) {
				app := "ghostty"
				if strings.Contains(script, `"iTerm"`) {
					app = "iterm2"
				}
				asked = append(asked, app+" "+tty)
				if scriptErr != nil {
					return "", scriptErr
				}
				if shown[app] == tty {
					return "focused\n", nil
				}
				return "\n", nil
			},
		).Focus(ctx, 11)
	}

	It("focuses the Ghostty tab on the dtach client's tty, not claude's own", func() {
		shown["ghostty"] = "/dev/ttys007"
		result, err := focus(server + client + ghostty)
		Expect(err).NotTo(HaveOccurred())
		Expect(result).To(Equal(&pkg.OtherTerminalFocus{Terminal: "ghostty", TTY: "/dev/ttys007"}))
		Expect(asked).To(Equal([]string{"ghostty /dev/ttys007"}))
	})

	It("focuses the iTerm2 tab when Ghostty does not show the session", func() {
		shown["iterm2"] = "/dev/ttys007"
		result, err := focus(server + client + ghostty + iterm)
		Expect(err).NotTo(HaveOccurred())
		Expect(result).To(Equal(&pkg.OtherTerminalFocus{Terminal: "iterm2", TTY: "/dev/ttys007"}))
	})

	It("uses claude's own tty when dtach does not hold the session", func() {
		shown["ghostty"] = "/dev/ttys020"
		result, err := focus("11 60 ttys020 claude\n" + ghostty)
		Expect(err).NotTo(HaveOccurred())
		Expect(result).To(Equal(&pkg.OtherTerminalFocus{Terminal: "ghostty", TTY: "/dev/ttys020"}))
	})

	It("finds nothing when the session's pid belongs to another program by now", func() {
		shown["ghostty"] = "/dev/ttys020"
		result, err := focus("11 60 ttys020 vim notes.txt\n" + ghostty)
		Expect(err).NotTo(HaveOccurred())
		Expect(result).To(BeNil())
		Expect(asked).To(BeEmpty())
	})

	It("never asks an application that is not running", func() {
		result, err := focus(server + client)
		Expect(err).NotTo(HaveOccurred())
		Expect(result).To(BeNil())
		Expect(asked).To(BeEmpty())
	})

	It("finds nothing for a detached session", func() {
		result, err := focus(server + ghostty)
		Expect(err).NotTo(HaveOccurred())
		Expect(result).To(BeNil())
		Expect(asked).To(BeEmpty())
	})

	It("reports an application that could not be asked", func() {
		scriptErr = os.ErrPermission
		result, err := focus(server + client + ghostty)
		Expect(err).To(MatchError(ContainSubstring("ask ghostty for /dev/ttys007")))
		Expect(result).To(BeNil())
	})
})
