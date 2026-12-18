// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/bborbe/errors"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// fakeWeztermScript answers the three subcommands the driver runs, so the driver
// is exercised against a real subprocess without a terminal.
const fakeWeztermScript = `#!/bin/sh
case "$*" in
  *get-text*) printf 'hello pane\n' ;;
  *list*) echo '[{"window_id":3,"tab_id":7,"is_active":true,"pane_id":11,"title":"t","tty_name":"/nonexistent/ttys008"}]' ;;
  *) exit 0 ;;
esac
`

// failingWeztermScript lists panes but fails send-text, get-text and kill-pane,
// so the driver's error paths are exercised against a real non-zero subprocess.
const failingWeztermScript = `#!/bin/sh
case "$*" in
  *list*) echo '[{"window_id":3,"tab_id":7,"is_active":true,"pane_id":11,"title":"t","tty_name":"/nonexistent/ttys008"}]' ;;
  *) exit 1 ;;
esac
`

// argsWeztermScript prints the arguments it received for get-text, so the
// scrollback flag can be asserted.
const argsWeztermScript = `#!/bin/sh
case "$*" in
  *get-text*) printf '%s\n' "$*" ;;
  *) exit 0 ;;
esac
`

// writeFakeBinary writes an executable fake wezterm and returns its path.
func writeFakeBinary(script string) string {
	dir, err := os.MkdirTemp("", "fake-wezterm")
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	ginkgo.DeferCleanup(func() { _ = os.RemoveAll(dir) })
	bin := filepath.Join(dir, "wezterm")
	gomega.Expect(os.WriteFile(bin, []byte(script), 0o755)).To(gomega.Succeed())
	return bin
}

var _ = ginkgo.Describe("WeztermPaneDriver", func() {
	var driver PaneDriver

	ginkgo.BeforeEach(func() {
		driver = NewWeztermPaneDriver(writeFakeBinary(fakeWeztermScript))
	})

	ginkgo.It("lists the panes the binary reports", func() {
		panes, err := driver.List(context.Background())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(panes).To(gomega.Equal([]PaneRecord{
			{WindowID: 3, TabID: 7, IsActive: true, PaneID: 11, Title: "t", TTYName: "/nonexistent/ttys008"},
		}))
	})

	ginkgo.It("reads the pane text", func() {
		text, err := driver.ReadText(context.Background(), 11, false, 0)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(text).To(gomega.Equal("hello pane\n"))
	})

	ginkgo.It("passes --start-line -N for a scrollback read", func() {
		argsDriver := NewWeztermPaneDriver(writeFakeBinary(argsWeztermScript))
		text, err := argsDriver.ReadText(context.Background(), 11, false, 200)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(text).To(gomega.ContainSubstring("--start-line -200"))
	})

	ginkgo.It("omits --start-line when scrollback is zero", func() {
		argsDriver := NewWeztermPaneDriver(writeFakeBinary(argsWeztermScript))
		text, err := argsDriver.ReadText(context.Background(), 11, false, 0)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(text).NotTo(gomega.ContainSubstring("--start-line"))
	})

	ginkgo.It("types text without error", func() {
		gomega.Expect(driver.TypeText(context.Background(), 11, "answer")).To(gomega.Succeed())
	})

	ginkgo.It("surfaces a send-text failure as an error", func() {
		failing := NewWeztermPaneDriver(writeFakeBinary(failingWeztermScript))
		gomega.Expect(failing.TypeText(context.Background(), 11, "x")).NotTo(gomega.Succeed())
	})

	ginkgo.It("surfaces a get-text failure as an error", func() {
		failing := NewWeztermPaneDriver(writeFakeBinary(failingWeztermScript))
		_, err := failing.ReadText(context.Background(), 11, false, 0)
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("refuses a pane id that is not in the live listing", func() {
		err := driver.Activate(context.Background(), 999)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(errors.Is(err, ErrPaneNotFound)).To(gomega.BeTrue())
	})

	ginkgo.It("activates a live tab", func() {
		gomega.Expect(driver.ActivateTab(context.Background(), 7)).To(gomega.Succeed())
	})

	ginkgo.It("raises the tab's active pane in a split-pane tab", func() {
		tty := filepath.Join(os.TempDir(), fmt.Sprintf("fake-tty-%d", os.Getpid()))
		gomega.Expect(os.WriteFile(tty, nil, 0o600)).To(gomega.Succeed())
		ginkgo.DeferCleanup(func() { _ = os.Remove(tty) })
		script := fmt.Sprintf(`#!/bin/sh
case "$*" in
  *list*) echo '[{"window_id":3,"tab_id":7,"is_active":false,"pane_id":11,"title":"t","tty_name":"/nonexistent/ttys008"},{"window_id":3,"tab_id":7,"is_active":true,"pane_id":12,"title":"t","tty_name":%q}]' ;;
  *) exit 0 ;;
esac
`, tty)
		split := NewWeztermPaneDriver(writeFakeBinary(script))
		gomega.Expect(split.ActivateTab(context.Background(), 7)).To(gomega.Succeed())
		raw, err := os.ReadFile(tty)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(string(raw)).To(gomega.ContainSubstring("SetUserVar=raise"))
	})

	ginkgo.It("refuses a tab id that is not in the live listing", func() {
		err := driver.ActivateTab(context.Background(), 999)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(errors.Is(err, ErrPaneNotFound)).To(gomega.BeTrue())
	})

	ginkgo.It("surfaces an activate-tab failure as an error", func() {
		failing := NewWeztermPaneDriver(writeFakeBinary(failingWeztermScript))
		gomega.Expect(failing.ActivateTab(context.Background(), 7)).NotTo(gomega.Succeed())
	})

	ginkgo.It("kills a live pane", func() {
		gomega.Expect(driver.Kill(context.Background(), 11)).To(gomega.Succeed())
	})

	ginkgo.It("refuses to kill a pane id that is not in the live listing", func() {
		err := driver.Kill(context.Background(), 999)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(errors.Is(err, ErrPaneNotFound)).To(gomega.BeTrue())
	})

	ginkgo.It("surfaces a kill-pane failure as an error", func() {
		failing := NewWeztermPaneDriver(writeFakeBinary(failingWeztermScript))
		gomega.Expect(failing.Kill(context.Background(), 11)).NotTo(gomega.Succeed())
	})
})
