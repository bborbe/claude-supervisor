// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ownership_test

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/ownership"
)

// topicCase is one row of testdata/declaring_topic_golden.jsonl, captured from
// scripts/owner.py's declaring_topic before the script is deleted.
//
// The row carries the vault LAYOUT, not a pre-built path, because the function's answer depends
// on the files on disk: files hold the page text with "{{GOAL}}" standing in for the goal name,
// and topics_dir's "$VAULT" is replaced with the temp vault at assert time.
type topicCase struct {
	Name  string   `json:"name"`
	Dirs  []string `json:"dirs"`
	Files []struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	} `json:"files"`
	RawFiles []struct {
		Path   string `json:"path"`
		Base64 string `json:"base64"`
	} `json:"raw_files"`
	// FileAt lists paths that must exist as a FILE where a directory would otherwise be — the
	// shape where os.listdir raises NotADirectoryError and the Python treats it as no answer.
	FileAt         []string `json:"file_at"`
	ChmodZero      string   `json:"chmod_zero"`
	TopicsDir      string   `json:"topics_dir"`
	Want           string   `json:"want"`
	WantUnreadable bool     `json:"want_unreadable"`
	SkipIfRoot     bool     `json:"skip_if_root"`
}

const topicGoal = "My Goal"

func readTopicGolden() []topicCase {
	f, err := os.Open("testdata/declaring_topic_golden.jsonl")
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	defer f.Close()

	var cases []topicCase
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		var c topicCase
		gomega.Expect(json.Unmarshal(scanner.Bytes(), &c)).To(gomega.Succeed())
		cases = append(cases, c)
	}
	gomega.Expect(scanner.Err()).NotTo(gomega.HaveOccurred())
	gomega.Expect(cases).NotTo(gomega.BeEmpty(), "the golden file must not be empty")
	return cases
}

var _ = ginkgo.Describe("declaring_topic parity with scripts/owner.py", func() {
	for _, c := range readTopicGolden() {
		c := c
		ginkgo.It(c.Name, func() {
			if c.SkipIfRoot && os.Geteuid() == 0 {
				ginkgo.Skip("the unreadable-folder row cannot fail as root")
			}
			vault := ginkgo.GinkgoT().TempDir()
			for _, d := range c.Dirs {
				gomega.Expect(os.MkdirAll(filepath.Join(vault, d), 0o755)).To(gomega.Succeed())
			}
			for _, f := range c.Files {
				path := filepath.Join(vault, f.Path)
				gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(gomega.Succeed())
				content := strings.ReplaceAll(f.Content, "{{GOAL}}", topicGoal)
				gomega.Expect(os.WriteFile(path, []byte(content), 0o644)).To(gomega.Succeed())
			}
			for _, f := range c.RawFiles {
				path := filepath.Join(vault, f.Path)
				gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(gomega.Succeed())
				data, decodeErr := base64.StdEncoding.DecodeString(f.Base64)
				gomega.Expect(decodeErr).NotTo(gomega.HaveOccurred())
				gomega.Expect(os.WriteFile(path, data, 0o644)).To(gomega.Succeed())
			}
			for _, p := range c.FileAt {
				path := filepath.Join(vault, p)
				gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(gomega.Succeed())
				gomega.Expect(os.WriteFile(path, []byte("a file where a folder would be"), 0o644)).
					To(gomega.Succeed())
			}
			if c.ChmodZero != "" {
				gomega.Expect(os.Chmod(filepath.Join(vault, c.ChmodZero), 0)).To(gomega.Succeed())
				// Restore before the temp dir is removed, or its cleanup fails on the folder
				// the row made unreadable — a test failure in the fixture, not in the code.
				ginkgo.DeferCleanup(func() {
					_ = os.Chmod(filepath.Join(vault, c.ChmodZero), 0o755)
				})
			}
			topicsDir := strings.ReplaceAll(c.TopicsDir, "$VAULT", vault)

			got, reason := ownership.DeclaringTopic(vault, topicGoal, topicsDir)

			if c.WantUnreadable {
				gomega.Expect(reason).NotTo(gomega.BeEmpty(),
					"the Python raises Unreadable here, so the Go must answer cannot-tell")
				return
			}
			gomega.Expect(reason).To(gomega.BeEmpty())
			gomega.Expect(got).To(gomega.Equal(c.Want))
		})
	}
})
