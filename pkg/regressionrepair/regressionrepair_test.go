// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package regressionrepair_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/regressionrepair"
)

func TestRegressionRepair(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "regressionrepair suite")
}

var _ = Describe("regressionrepair", func() {
	It("strips wikilinks to bare names", func() {
		Expect(regressionrepair.StripWikilinks("see [[Other Row]] now")).To(Equal("see Other Row now"))
	})

	It("recognises a repair stem", func() {
		Expect(regressionrepair.IsRepairStem("Repair the Missing Regression Metric on X")).To(BeTrue())
		Expect(regressionrepair.IsRepairStem("Some Task")).To(BeFalse())
	})

	It("emits the Go sweep command and the required sections", func() {
		body := regressionrepair.Build(
			"Row One", "The Goal", "The Topic", "2026-12-17", "", "", "/vault", "without",
			"11111111-2222-4333-8444-555555555555",
		)
		Expect(body).To(ContainSubstring("task_identifier: 11111111-2222-4333-8444-555555555555"))
		Expect(body).To(ContainSubstring("claude-wrapper regression-sweep --topic \"The Topic\""))
		Expect(body).NotTo(ContainSubstring("python3"))
		Expect(body).To(ContainSubstring("# Out of Scope"))
		Expect(body).To(ContainSubstring("# Definition of Done"))
		Expect(body).To(ContainSubstring("counted under `without`"))
	})

	It("derives the symptom from the subject row and truncates at 220 runes", func() {
		root := GinkgoT().TempDir()
		tasks := filepath.Join(root, "25 Tasks")
		Expect(os.MkdirAll(tasks, 0o755)).To(Succeed())
		long := "A" + string(bytes.Repeat([]byte("b"), 260)) + " sentence."
		Expect(os.WriteFile(filepath.Join(tasks, "Row Two.md"), []byte(
			"---\ncreated_date: \"2026-11-01\"\n---\n\n"+long+"\n",
		), 0o644)).To(Succeed())
		body := regressionrepair.Build(
			"Row Two", "Goal", "Topic", "2026-12-17", root, "", root, "without",
			"11111111-2222-4333-8444-555555555555",
		)
		Expect(body).To(ContainSubstring("this row names «A"))
		Expect(body).To(ContainSubstring("»…"))
	})

	It("fails open: a missing reading exits 0 with stderr and writes nothing", func() {
		var out, errOut bytes.Buffer
		root := GinkgoT().TempDir()
		code := regressionrepair.Main([]string{
			"--reading", filepath.Join(root, "missing.json"),
			"--vault", root, "--topic", "T", "--goal", "G",
		}, regressionrepair.Config{
			Env:     func(string) string { return "" },
			HomeDir: func() (string, error) { return root, nil },
			Now:     func() time.Time { return time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC) },
			Stdout:  &out,
			Stderr:  &errOut,
		})
		Expect(code).To(Equal(0))
		Expect(errOut.String()).To(ContainSubstring("regression-repair-file:"))
	})

	It("refuses missing required arguments with exit 2", func() {
		var out, errOut bytes.Buffer
		code := regressionrepair.Main([]string{"--reading", "x"}, regressionrepair.Config{
			Stdout: &out, Stderr: &errOut,
		})
		Expect(code).To(Equal(2))
	})
})
