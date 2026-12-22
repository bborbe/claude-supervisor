// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/managerpredispatch"
)

const contentKeyRow = `---
task_identifier: 11111111-2222-3333-4444-555555555555
status: in_progress
phase: planning
page_type: task
mode: interactive
last_auto_resume: null
claude_session_id: aaaa-bbbb-cccc-dddd
metrics_sessions:
    - session_id: 11111111-1111-1111-1111-111111111111
      started_at: 2026-10-01T00:00:00+02:00
priority: 2
---

Tags: [[Task]]

---

Body line one.
Body line two.
`

var _ = Describe("manager-predispatch --content-keys", func() {
	var vault string

	BeforeEach(func() {
		vault = GinkgoT().TempDir()
		// `--vault` is validated as a real vault root (it must hold `24 Goals` or
		// `23 Topics`), so an empty temp dir is refused with exit 2 before the mode runs.
		Expect(os.MkdirAll(filepath.Join(vault, "24 Goals"), 0o755)).To(Succeed())
	})

	write := func(text, name string) string {
		path := filepath.Join(vault, name)
		Expect(os.WriteFile(path, []byte(text), 0o644)).To(Succeed())
		return path
	}

	runContentKeys := func(stdin string) (string, string, int) {
		var stdout, stderr bytes.Buffer
		exit := managerpredispatch.Run(
			context.Background(),
			[]string{"--vault", vault, "--subject", "smoke", "--content-keys"},
			strings.NewReader(stdin),
			&stdout,
			&stderr,
		)
		return stdout.String(), stderr.String(), exit
	}

	keyOf := func(text string) string {
		path := write(text, "row.md")
		stdout, stderr, exit := runContentKeys(path + "\n")
		Expect(exit).To(Equal(0), stderr)
		Expect(stdout).NotTo(BeEmpty())
		return strings.SplitN(strings.TrimSpace(stdout), "\t", 2)[0]
	}

	It("keys the same bytes the same, twice", func() {
		Expect(keyOf(contentKeyRow)).To(Equal(keyOf(contentKeyRow)))
	})

	It("truncates the key to sixteen hex characters", func() {
		Expect(keyOf(contentKeyRow)).To(MatchRegexp(`^[0-9a-f]{16}$`))
	})

	It("does not move on mode", func() {
		Expect(keyOf(contentKeyRow)).To(Equal(
			keyOf(strings.Replace(contentKeyRow, "mode: interactive", "mode: headless", 1)),
		))
	})

	It("does not move on last_auto_resume", func() {
		Expect(keyOf(contentKeyRow)).To(Equal(
			keyOf(strings.Replace(contentKeyRow, "last_auto_resume: null", "last_auto_resume: 2026-10-13T00:00:00Z", 1)),
		))
	})

	It("does not move on claude_session_id", func() {
		Expect(keyOf(contentKeyRow)).To(Equal(
			keyOf(strings.Replace(contentKeyRow, "claude_session_id: aaaa-bbbb-cccc-dddd", "claude_session_id: eeee-ffff-0000-1111", 1)),
		))
	})

	It("does not move on the metrics_sessions continuation block", func() {
		// The block half is load-bearing: a deletion that drops only the
		// `metrics_sessions:` key line leaves the `- session_id:` entries in the key.
		mutated := strings.Replace(
			contentKeyRow,
			"    - session_id: 11111111-1111-1111-1111-111111111111",
			"    - session_id: 99999999-9999-9999-9999-999999999999",
			1,
		)
		Expect(mutated).NotTo(Equal(contentKeyRow), "fixture did not mutate — the case would pass vacuously")
		Expect(keyOf(contentKeyRow)).To(Equal(keyOf(mutated)))
	})

	It("moves on phase", func() {
		Expect(keyOf(contentKeyRow)).NotTo(Equal(
			keyOf(strings.Replace(contentKeyRow, "phase: planning", "phase: execution", 1)),
		))
	})

	It("moves on status", func() {
		Expect(keyOf(contentKeyRow)).NotTo(Equal(
			keyOf(strings.Replace(contentKeyRow, "status: in_progress", "status: completed", 1)),
		))
	})

	It("moves on a body whitespace change", func() {
		Expect(keyOf(contentKeyRow)).NotTo(Equal(
			keyOf(strings.Replace(contentKeyRow, "Body line one.", "Body line one. ", 1)),
		))
	})

	It("prints key and path in the order given", func() {
		a := write(contentKeyRow, "a.md")
		b := write(strings.Replace(contentKeyRow, "phase: planning", "phase: execution", 1), "b.md")
		stdout, stderr, exit := runContentKeys(b + "\n" + a + "\n")
		Expect(exit).To(Equal(0), stderr)
		lines := strings.Split(strings.TrimSpace(stdout), "\n")
		Expect(lines).To(HaveLen(2))
		paths := make([]string, 0, len(lines))
		for _, line := range lines {
			parts := strings.SplitN(line, "\t", 2)
			Expect(parts).To(HaveLen(2))
			paths = append(paths, parts[1])
		}
		Expect(paths).To(Equal([]string{b, a}))
		Expect(strings.SplitN(lines[0], "\t", 2)[0]).To(Equal(
			keyOf(strings.Replace(contentKeyRow, "phase: planning", "phase: execution", 1)),
		))
	})

	It("reports an unreadable path rather than skipping it", func() {
		missing := filepath.Join(vault, "nope.md")
		stdout, stderr, exit := runContentKeys(missing + "\n")
		Expect(exit).To(Equal(2))
		Expect(stderr).To(ContainSubstring("UNREADABLE:"))
		Expect(strings.TrimSpace(stdout)).To(BeEmpty())
	})
})
