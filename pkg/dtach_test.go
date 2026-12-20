// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// dtachPSFixture is a `ps -axww -o pid=,ppid=,tty=,args=` capture of one
// dtach-wrapped session:
//
//	8889  zsh on the pane tty (ttys036)
//	10340 dtach attach client on the pane tty (ttys036) — argv carries the socket
//	10349 dtach server (no controlling tty) — same argv
//	10350 claude, child of the dtach server, on the dtach pty (ttys037)
const dtachPSFixture = ` 8889  2373 ttys036 -zsh
10340  8889 ttys036 dtach -A /tmp/cc-detach-501/cc-10340.sock -r winch -z env CC_DETACHED=1 /Users/bborbe/Documents/workspaces/scripts/cc-private-sa --resume b7ac26f3
10349 10340 ??      dtach -A /tmp/cc-detach-501/cc-10340.sock -r winch -z env CC_DETACHED=1 /Users/bborbe/Documents/workspaces/scripts/cc-private-sa --resume b7ac26f3
10350 10349 ttys037 claude --settings {"theme":"custom:private-blue"} --resume b7ac26f3
 4242     1 ttys008 claude --settings {"theme":"custom:private-blue"}
`

var _ = ginkgo.Describe("Dtach", func() {
	ginkgo.Describe("ParseDtachSocket", func() {
		ginkgo.It("reads the socket from a dtach -A argv", func() {
			gomega.Expect(ParseDtachSocket(
				"dtach -A /tmp/cc-detach-501/cc-10340.sock -r winch -z env CC_DETACHED=1 cc-private",
			)).To(gomega.Equal("/tmp/cc-detach-501/cc-10340.sock"))
		})

		ginkgo.It("reads the socket from an attach client argv", func() {
			gomega.Expect(ParseDtachSocket(
				"/opt/homebrew/bin/dtach -a /tmp/cc-detach-501/cc-7.sock -r ctrl_l",
			)).To(gomega.Equal("/tmp/cc-detach-501/cc-7.sock"))
		})

		ginkgo.It("returns empty for a non-dtach argv", func() {
			gomega.Expect(ParseDtachSocket("claude --resume abc")).To(gomega.BeEmpty())
			gomega.Expect(ParseDtachSocket("")).To(gomega.BeEmpty())
		})
	})

	ginkgo.Describe("DtachSnapshot", func() {
		var snap DtachSnapshot

		ginkgo.BeforeEach(func() {
			snap = ParseDtachProcs(dtachPSFixture)
		})

		ginkgo.It("resolves a claude pid to its socket through the dtach server parent", func() {
			gomega.Expect(snap.SocketForPID(10350)).To(gomega.Equal("/tmp/cc-detach-501/cc-10340.sock"))
		})

		ginkgo.It("resolves the pane tty to the socket through the attach client", func() {
			gomega.Expect(snap.SocketForTTY("/dev/ttys036")).To(gomega.Equal("/tmp/cc-detach-501/cc-10340.sock"))
			gomega.Expect(snap.SocketForTTY("ttys036")).To(gomega.Equal("/tmp/cc-detach-501/cc-10340.sock"))
		})

		ginkgo.It("returns the attach client's tty for the socket", func() {
			gomega.Expect(snap.ClientTTYForSocket("/tmp/cc-detach-501/cc-10340.sock")).
				To(gomega.Equal("/dev/ttys036"))
		})

		ginkgo.It("returns no client tty when the session is detached", func() {
			detached := ParseDtachProcs("10349 10340 ?? dtach -A /tmp/cc-detach-501/cc-10340.sock -r winch\n")
			gomega.Expect(detached.ClientTTYForSocket("/tmp/cc-detach-501/cc-10340.sock")).To(gomega.BeEmpty())
		})

		ginkgo.It("returns the claude pid under the dtach server", func() {
			gomega.Expect(snap.ChildPIDsForSocket("/tmp/cc-detach-501/cc-10340.sock")).
				To(gomega.Equal([]int{10350}))
		})

		ginkgo.It("returns no socket for a plain claude process", func() {
			gomega.Expect(snap.SocketForPID(4242)).To(gomega.BeEmpty())
		})
	})

	ginkgo.Describe("JoinDtachPanes", func() {
		ginkgo.It("joins a dtach-wrapped pid to the pane hosting its attach client", func() {
			panes := map[string]string{"9": "/dev/ttys036"}
			snap := ParseDtachProcs(dtachPSFixture)
			gomega.Expect(JoinDtachPanes(panes, snap, []int{10350})).
				To(gomega.Equal(map[int]string{10350: "9"}))
		})

		ginkgo.It("drops a detached dtach session — no attach client means no pane", func() {
			panes := map[string]string{"9": "/dev/ttys036"}
			detached := ParseDtachProcs("10349 10340 ?? dtach -A /tmp/cc-detach-501/cc-10340.sock -r winch\n10350 10349 ttys037 claude --resume x\n")
			gomega.Expect(JoinDtachPanes(panes, detached, []int{10350})).To(gomega.BeEmpty())
		})
	})

	ginkgo.Describe("dtachReadTranscriptText", func() {
		ginkgo.It("returns the text blocks of user and assistant records", func() {
			path := filepath.Join(ginkgo.GinkgoT().TempDir(), "t.jsonl")
			lines := []string{
				`{"type":"user","message":{"content":"MARKER-abc"}}`,
				`{"type":"assistant","message":{"content":[{"type":"text","text":"reply one"},{"type":"tool_use","name":"x"}]}}`,
				`{"type":"system","message":{"content":[{"type":"text","text":"ignored"}]}}`,
			}
			gomega.Expect(os.WriteFile(path, []byte(
				strings.Join(lines, "\n")+"\n",
			), 0o600)).To(gomega.Succeed())
			text, err := dtachReadTranscriptText(context.Background(), path)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(text).To(gomega.ContainSubstring("MARKER-abc"))
			gomega.Expect(text).To(gomega.ContainSubstring("reply one"))
			gomega.Expect(text).NotTo(gomega.ContainSubstring("ignored"))
		})
	})

	ginkgo.Describe("DtachSend and DtachKill", func() {
		var dir, socket string

		ginkgo.BeforeEach(func() {
			if _, err := exec.LookPath("dtach"); err != nil {
				ginkgo.Skip("dtach is not installed")
			}
			dir = ginkgo.GinkgoT().TempDir()
			socket = filepath.Join(dir, "cc-test.sock")
		})

		ginkgo.It("copies text into the session with dtach -p", func() {
			out := filepath.Join(dir, "out")
			// The session reads one line from its stdin and writes it to a file.
			gomega.Expect(exec.Command(
				"dtach", "-n", socket, "sh", "-c", fmt.Sprintf("read line; printf '%%s' \"$line\" > %s", out),
			).Run()).To(gomega.Succeed())
			ginkgo.DeferCleanup(func() { _ = DtachKill(context.Background(), socket) })

			gomega.Expect(DtachSend(context.Background(), socket, "MARKER\n")).To(gomega.Succeed())
			gomega.Eventually(func() string {
				data, _ := os.ReadFile(out)
				return string(data)
			}).Should(gomega.Equal("MARKER"))
		})

		ginkgo.It("kills the process under the dtach server and removes the socket", func() {
			gomega.Expect(exec.Command("dtach", "-n", socket, "sleep", "60").Run()).
				To(gomega.Succeed())
			snap, err := ReadDtachSnapshot(context.Background())
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			children := snap.ChildPIDsForSocket(socket)
			gomega.Expect(children).NotTo(gomega.BeEmpty())

			gomega.Expect(DtachKill(context.Background(), socket)).To(gomega.Succeed())
			_, statErr := os.Stat(socket)
			gomega.Expect(os.IsNotExist(statErr)).To(gomega.BeTrue())
			for _, pid := range children {
				gomega.Eventually(func() error { return syscall.Kill(pid, 0) }).
					Should(gomega.Equal(syscall.ESRCH))
			}
		})
	})
})
