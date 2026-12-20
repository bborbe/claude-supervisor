// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package collisioncandidates_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/collisioncandidates"
)

var _ = ginkgo.Describe("CLI", func() {
	var (
		dir    string
		alpha  string
		beta   string
		stdout bytes.Buffer
		stderr bytes.Buffer
	)

	ginkgo.BeforeEach(func() {
		var err error
		dir, err = os.MkdirTemp("", "collision-cli-*")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		ginkgo.DeferCleanup(func() { _ = os.RemoveAll(dir) })
		alpha = writeTask(dir, "Alpha Task", "",
			"`bborbe/attention-controller` PR #588 changes pkg/attention-item.go.")
		beta = writeTask(dir, "Beta Task", "",
			"Follow-up on `bborbe/attention-controller` PR #588 in the board view.")
		stdout.Reset()
		stderr.Reset()
	})

	ginkgo.It("prints a candidate row for stdin TSV input", func() {
		stdin := strings.NewReader("Alpha Task\t" + alpha + "\nBeta Task\t" + beta + "\n")
		exit := collisioncandidates.Run([]string{"--stdin"}, stdin, &stdout, &stderr)
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("Alpha Task ↔ Beta Task"))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("bborbe/attention-controller#588"))
		gomega.Expect(stderr.String()).To(gomega.BeEmpty())
	})

	ginkgo.It("prints a candidate row for --task flags", func() {
		exit := collisioncandidates.Run(
			[]string{"--task", "Alpha Task=" + alpha, "--task", "Beta Task=" + beta},
			strings.NewReader(""), &stdout, &stderr)
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("Alpha Task ↔ Beta Task"))
	})

	ginkgo.It("emits JSON with --json", func() {
		stdin := strings.NewReader("Alpha Task\t" + alpha + "\nBeta Task\t" + beta + "\n")
		exit := collisioncandidates.Run([]string{"--stdin", "--json"}, stdin, &stdout, &stderr)
		gomega.Expect(exit).To(gomega.Equal(0))
		var rows []collisioncandidates.Candidate
		gomega.Expect(json.Unmarshal(stdout.Bytes(), &rows)).To(gomega.Succeed())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].A).To(gomega.Equal("Alpha Task"))
		gomega.Expect(rows[0].B).To(gomega.Equal("Beta Task"))
		gomega.Expect(rows[0].Artifacts).To(gomega.Equal([]string{"bborbe/attention-controller#588"}))
	})

	ginkgo.It("fails loud on an unreadable task file", func() {
		stdin := strings.NewReader(
			"Alpha Task\t" + alpha + "\nMissing Task\t" + filepath.Join(dir, "nope.md") + "\n")
		exit := collisioncandidates.Run([]string{"--stdin"}, stdin, &stdout, &stderr)
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("UNKNOWN"))
	})

	ginkgo.It("fails loud on a malformed stdin line", func() {
		stdin := strings.NewReader("Alpha Task " + alpha + "\n")
		exit := collisioncandidates.Run([]string{"--stdin"}, stdin, &stdout, &stderr)
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("UNKNOWN"))
	})

	ginkgo.It("fails loud on a --task flag without =", func() {
		exit := collisioncandidates.Run([]string{"--task", "Alpha Task"},
			strings.NewReader(""), &stdout, &stderr)
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("UNKNOWN"))
	})

	ginkgo.It("fails loud on an unknown flag", func() {
		exit := collisioncandidates.Run([]string{"--no-such-flag"},
			strings.NewReader(""), &stdout, &stderr)
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("UNKNOWN"))
	})

	ginkgo.It("prints help on --help", func() {
		exit := collisioncandidates.Run([]string{"--help"},
			strings.NewReader(""), &stdout, &stderr)
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("usage: collision-candidates"))
	})
})
