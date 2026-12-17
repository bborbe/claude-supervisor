// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package regressionsweep_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/regressionsweep"
)

func TestRegressionSweep(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "regressionsweep suite")
}

func lines(s string) []string { return strings.Split(s, "\n") }

var _ = Describe("regressionsweep", func() {
	Describe("HasMetric", func() {
		It("accepts a section with a fenced command and a measured reading", func() {
			body := lines("Intro\n\n# Regression metric\n\n**Command:**\n\n```\nrun x\n```\n\n**Reading:** 12 rows")
			Expect(regressionsweep.HasMetric(body)).To(BeTrue())
		})
		It("accepts a fenced transcript whose output line carries a number", func() {
			body := lines("# Regression metric\n\n```\n$ run x\nrows=7\n```")
			Expect(regressionsweep.HasMetric(body)).To(BeTrue())
		})
		It("refuses a heading with an empty, prose-only or unmeasured section", func() {
			Expect(regressionsweep.HasMetric(lines("# Regression metric"))).To(BeFalse())
			Expect(regressionsweep.HasMetric(lines("# Regression metric\n\nprose only"))).To(BeFalse())
			Expect(regressionsweep.HasMetric(lines(
				"# Regression metric\n\n**Command:**\n\n```\necho ok\n```\n\n**Metric:** whether X reproduces",
			))).To(BeFalse())
		})
		It("refuses a threshold beside a stub command", func() {
			Expect(regressionsweep.HasMetric(lines(
				"# Regression metric\n\n**Command:**\n\n```\necho ok\n```\n\n**Threshold:** 0",
			))).To(BeFalse())
		})
		It("refuses a lone prompt line whose own digits are not a reading", func() {
			Expect(regressionsweep.HasMetric(lines(
				"# Regression metric\n\n```\n$ python3 foo.py\n```",
			))).To(BeFalse())
		})
		It("ignores headings inside fenced blocks", func() {
			body := lines("```\n# Regression metric\n```\n\n# Regression metric\n\n**Command:** x\n\n**Reading:** 1")
			Expect(regressionsweep.HasMetric(body)).To(BeTrue())
		})
	})

	Describe("helpers", func() {
		It("strips folders and .md from wikilink targets", func() {
			Expect(regressionsweep.LinkName("24 Goals/X.md")).To(Equal("X"))
			Expect(regressionsweep.LinkName("X")).To(Equal("X"))
		})
	})

	Describe("CLI refusals and round receipt", func() {
		var root, vault, topicDir, tasksDir string
		BeforeEach(func() {
			root = GinkgoT().TempDir()
			vault = filepath.Join(root, "vault")
			topicDir = filepath.Join(vault, "23 Topics")
			tasksDir = filepath.Join(vault, "25 Tasks")
			Expect(os.MkdirAll(topicDir, 0o755)).To(Succeed())
			Expect(os.MkdirAll(tasksDir, 0o755)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(topicDir, "T.md"), []byte("## Goals\n- [[G]]\n"), 0o644)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(tasksDir, "A.md"), []byte(
				"---\ncreated_date: \"2026-11-01\"\ngoals:\n    - '[[G]]'\n---\nNo metric.\n",
			), 0o644)).To(Succeed())
		})
		cfg := func(out, errOut *bytes.Buffer) regressionsweep.Config {
			return regressionsweep.Config{
				Env:     func(string) string { return "" },
				HomeDir: func() (string, error) { return root, nil },
				Now:     func() time.Time { return time.Date(2026, 12, 17, 17, 0, 0, 0, time.UTC) },
				Stdout:  out,
				Stderr:  errOut,
			}
		}

		It("refuses an unknown topic with exit 2 and writes the error JSON to --out", func() {
			var out, errOut bytes.Buffer
			outPath := filepath.Join(root, "out", "err.json")
			code := regressionsweep.Main([]string{"--topic", "Nope", "--vault", vault, "--out", outPath}, cfg(&out, &errOut))
			Expect(code).To(Equal(2))
			Expect(errOut.String()).To(ContainSubstring("topic page not found"))
			written, err := os.ReadFile(outPath)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(written)).To(ContainSubstring(`"exit": 2`))
		})

		It("refuses --round-receipt without --out with exit 2", func() {
			var out, errOut bytes.Buffer
			code := regressionsweep.Main([]string{
				"--topic", "T", "--vault", vault, "--round-receipt", filepath.Join(root, "r.json"),
			}, cfg(&out, &errOut))
			Expect(code).To(Equal(2))
			Expect(errOut.String()).To(ContainSubstring("--round-receipt needs --out"))
		})

		It("exits 4 when the receipt has no round_started_at", func() {
			var out, errOut bytes.Buffer
			receipt := filepath.Join(root, "r.json")
			Expect(os.WriteFile(receipt, []byte(`{"other":1}`), 0o644)).To(Succeed())
			code := regressionsweep.Main([]string{
				"--topic", "T", "--vault", vault,
				"--out", filepath.Join(root, "o.json"), "--round-receipt", receipt,
			}, cfg(&out, &errOut))
			Expect(code).To(Equal(4))
			Expect(errOut.String()).To(ContainSubstring("no round_started_at in receipt"))
		})

		It("writes once per round and skips the second call for the same round", func() {
			receipt := filepath.Join(root, "r.json")
			Expect(os.WriteFile(receipt, []byte(`{"round_started_at": 1765968000}`), 0o644)).To(Succeed())
			outPath := filepath.Join(root, "o.json")
			args := []string{
				"--topic", "T", "--vault", vault, "--out", outPath, "--round-receipt", receipt,
			}
			var out, errOut bytes.Buffer
			Expect(regressionsweep.Main(args, cfg(&out, &errOut))).To(Equal(0))
			Expect(out.String()).To(ContainSubstring("[NO HISTORY"))
			out.Reset()
			Expect(regressionsweep.Main(args, cfg(&out, &errOut))).To(Equal(0))
			Expect(out.String()).To(ContainSubstring("already recorded — skip"))
		})

		It("retries a failed round instead of treating the error document as a recorded reading", func() {
			receipt := filepath.Join(root, "r.json")
			Expect(os.WriteFile(receipt, []byte(`{"round_started_at": 1765968000}`), 0o644)).To(Succeed())
			outPath := filepath.Join(root, "o.json")
			args := []string{
				"--topic", "Nope", "--vault", vault, "--out", outPath, "--round-receipt", receipt,
			}
			var out, errOut bytes.Buffer
			Expect(regressionsweep.Main(args, cfg(&out, &errOut))).To(Equal(2))
			written, err := os.ReadFile(outPath)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(written)).To(ContainSubstring(`"error"`))
			Expect(string(written)).To(ContainSubstring(`"round_started_at": 1765968000`))
			Expect(os.WriteFile(filepath.Join(topicDir, "Nope.md"), []byte("## Goals\n- [[G]]\n"), 0o644)).To(Succeed())
			out.Reset()
			errOut.Reset()
			Expect(regressionsweep.Main(args, cfg(&out, &errOut))).To(Equal(0))
			Expect(out.String()).To(ContainSubstring("[NO HISTORY"))
			Expect(out.String()).NotTo(ContainSubstring("already recorded — skip"))
		})
	})
})
