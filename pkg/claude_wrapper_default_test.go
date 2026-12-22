// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// Ported from the former scripts/tests Python suite (this file pins the same contract).
//
// Every script that resolves the claude-wrapper binary must resolve the installed one.
// The stale dev build registered no `manager-liveness` subcommand, so
// `claude-wrapper manager-liveness …` fell through to daemon mode: the daemon booted,
// its liveness tick spawned a child, and the caller's `subprocess.run(timeout=…)`
// killed the daemon and orphaned the child to ppid 1 (2026-12-10). A caller that
// defaults back to a dev path reintroduces that.

const (
	installedClaudeWrapper = "/opt/homebrew/bin/claude-wrapper"
	wrapperAssignNeedle    = "CLAUDE_WRAPPER ="
)

// wrapperCallers returns every script under scripts/ that assigns CLAUDE_WRAPPER,
// keyed by filename, with the source text of its assignment.
func wrapperCallers() map[string]string {
	entries, err := os.ReadDir("../scripts")
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	found := map[string]string{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".py") {
			continue
		}
		body, err := os.ReadFile(filepath.Join("../scripts", entry.Name()))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		text := string(body)
		index := strings.Index(text, wrapperAssignNeedle)
		if index == -1 {
			continue
		}
		end := strings.Index(text[index:], "\n\n")
		if end == -1 {
			end = len(text) - index
		}
		found[entry.Name()] = text[index : index+end]
	}
	return found
}

var _ = ginkgo.Describe("every script that resolves claude-wrapper defaults to the installed binary", func() {
	ginkgo.It("defaults every CLAUDE_WRAPPER assignment to /opt/homebrew/bin/claude-wrapper", func() {
		callers := wrapperCallers()
		gomega.Expect(callers).NotTo(gomega.BeEmpty(), "no caller assigns CLAUDE_WRAPPER — the probe is blind")
		for name, assignment := range callers {
			normalized := strings.Join(strings.Fields(assignment), "")
			gomega.Expect(normalized).To(gomega.ContainSubstring(`os.environ.get("CLAUDE_WRAPPER_BIN")`),
				"%s does not honour CLAUDE_WRAPPER_BIN: %s", name, assignment)
			gomega.Expect(normalized).To(gomega.ContainSubstring(`os.path.expanduser("`+installedClaudeWrapper+`")`),
				"%s defaults to the wrong binary: %s", name, assignment)
		}
	})

	ginkgo.It("has an executable installed binary when the cask is present", func() {
		if _, err := os.Stat(installedClaudeWrapper); err != nil {
			ginkgo.Skip(installedClaudeWrapper + " is not installed on this host")
		}
		info, err := os.Stat(installedClaudeWrapper)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(info.Mode()&0o111).NotTo(gomega.BeZero(),
			"%s is not executable", installedClaudeWrapper)
	})
})
