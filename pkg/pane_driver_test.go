// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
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
  *list*) echo '[{"window_id":3,"pane_id":11,"title":"t","tty_name":"/dev/ttys008"}]' ;;
  *) exit 0 ;;
esac
`

// failingWeztermScript lists panes but fails send-text, get-text and kill-pane,
// so the driver's error paths are exercised against a real non-zero subprocess.
const failingWeztermScript = `#!/bin/sh
case "$*" in
  *list*) echo '[{"window_id":3,"pane_id":11,"title":"t","tty_name":"/dev/ttys008"}]' ;;
  *) exit 1 ;;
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
			{WindowID: 3, PaneID: 11, Title: "t", TTYName: "/dev/ttys008"},
		}))
	})

	ginkgo.It("reads the pane text", func() {
		text, err := driver.ReadText(context.Background(), 11, false)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(text).To(gomega.Equal("hello pane\n"))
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
		_, err := failing.ReadText(context.Background(), 11, false)
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("refuses a pane id that is not in the live listing", func() {
		err := driver.Activate(context.Background(), 999)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(errors.Is(err, ErrPaneNotFound)).To(gomega.BeTrue())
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
