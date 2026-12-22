// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// This file is the CI guard for the owner CLI port's SC2: no command, agent,
// hook or launchd job spawns a Python interpreter to run `owner.py`. It fails
// when a line matching the flags-tolerant pattern is added under `commands`,
// `agents`, `hooks` or `launchd`, so the zero cannot be reopened by a new doc
// calling `python3 … owner.py` (with or without interpreter flags).
const ownerPyPattern = `python3( -[^ ]+)* [^ ]*owner\.py`

var ownerPyPathspecs = []string{"commands", "agents", "hooks", "launchd"}

type ownerPyHit struct {
	path string
	line int
	text string
}

func ownerPyScanRepo(root string) ([]ownerPyHit, error) {
	args := []string{"-C", root, "grep", "-nE", ownerPyPattern, "--"}
	args = append(args, ownerPyPathspecs...)
	out, err := exec.Command("git", args...).Output()
	if err != nil {
		var exitError *exec.ExitError
		if errors.As(err, &exitError) && exitError.ExitCode() == 1 {
			return nil, nil
		}
		return nil, fmt.Errorf("git grep %q: %w", ownerPyPattern, err)
	}
	var hits []ownerPyHit
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, ":", 3)
		if len(parts) != 3 {
			continue
		}
		number, parseErr := strconv.Atoi(parts[1])
		if parseErr != nil {
			continue
		}
		hits = append(hits, ownerPyHit{path: parts[0], line: number, text: parts[2]})
	}
	return hits, nil
}

func ownerPyFormatHits(hits []ownerPyHit) string {
	lines := make([]string, 0, len(hits))
	for _, hit := range hits {
		lines = append(lines, fmt.Sprintf("owner.py caller %s:%d: %s",
			hit.path, hit.line, strings.TrimSpace(hit.text)))
	}
	return strings.Join(lines, "\n")
}

func ownerPyRepoRoot() string {
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return strings.TrimSpace(string(out))
}

func ownerPyNewGitFixture() string {
	root := ginkgo.GinkgoT().TempDir()
	out, err := exec.Command("git", "init", "-q", root).CombinedOutput()
	gomega.Expect(err).NotTo(gomega.HaveOccurred(), string(out))
	return root
}

func ownerPyWrite(root, rel, content string) {
	path := filepath.Join(root, rel)
	gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(path, []byte(content), 0o644)).To(gomega.Succeed())
}

func ownerPyTrackAll(root string) {
	out, err := exec.Command("git", "-C", root, "add", "-A").CombinedOutput()
	gomega.Expect(err).NotTo(gomega.HaveOccurred(), string(out))
}

var _ = ginkgo.Describe("owner python3 caller guard", func() {
	ginkgo.It("passes when no command spawns python3 owner.py", func() {
		hits, err := ownerPyScanRepo(ownerPyRepoRoot())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(hits).To(gomega.BeEmpty(), ownerPyFormatHits(hits))
	})

	ginkgo.It("fails on a planted python3 owner.py line", func() {
		root := ownerPyNewGitFixture()
		ownerPyWrite(root, "commands/planted.md",
			"   python3 ${CLAUDE_PLUGIN_ROOT}/scripts/owner.py --session x\n")
		ownerPyTrackAll(root)
		hits, err := ownerPyScanRepo(root)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(hits).To(gomega.HaveLen(1))
	})

	ginkgo.It("fails on a planted python3 with interpreter flags", func() {
		root := ownerPyNewGitFixture()
		ownerPyWrite(root, "hooks/planted.sh",
			"python3 -I scripts/owner.py --session x\n")
		ownerPyTrackAll(root)
		hits, err := ownerPyScanRepo(root)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(hits).To(gomega.HaveLen(1))
	})
})
