// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/driveshare"
)

// Parity test for `drive-share`, asserted against the fixture captured from the Python
// (`testdata/cmdhelpers/capture_batch24.py`) before it was deleted.
//
// ⚠️ The fixture is the oracle and is never regenerated from this code.

type driveShareCase struct {
	Name   string            `json:"name"`
	Argv   []string          `json:"argv"`
	Files  map[string]string `json:"files"`
	Mtimes map[string]int64  `json:"mtimes"`
	Stdout string            `json:"stdout"`
	Stderr string            `json:"stderr"`
	Exit   int               `json:"exit"`
}

var (
	driveShareJSON = regexp.MustCompile(`(?s)(entries unreadable: ).*`)
)

// scrubDriveShare removes the argparse usage block (and its help form when no
// subcommand is given): the program name, wrapping and option layout differ by
// interpreter version. The contract is the exit code plus any `error:` line.
func scrubDriveShare(text string) string {
	text = strings.ReplaceAll(text, "drive-share.py", "drive-share")
	if strings.HasPrefix(text, "usage:") {
		if idx := strings.Index(text, ": error:"); idx >= 0 {
			text = "<USAGE>drive-share" + text[idx:]
		} else {
			text = "<USAGE>"
		}
	}
	text = driveShareJSON.ReplaceAllString(text, "${1}<ERR>\n")
	return text
}

func loadDriveShareCases() []driveShareCase {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "drive_share.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []driveShareCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

var _ = ginkgo.Describe("drive-share parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		for _, test := range loadDriveShareCases() {
			dir := ginkgo.GinkgoT().TempDir()
			for rel, content := range test.Files {
				path := filepath.Join(dir, rel)
				gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o700)).To(gomega.Succeed())
				body := strings.ReplaceAll(content, "<ROOT>", dir)
				gomega.Expect(os.WriteFile(path, []byte(body), 0o600)).To(gomega.Succeed())
			}
			for rel, stamp := range test.Mtimes {
				path := filepath.Join(dir, rel)
				when := time.Unix(stamp, 0)
				gomega.Expect(os.Chtimes(path, when, when)).To(gomega.Succeed())
			}
			gomega.Expect(os.Setenv("SUPERVISOR_PROJECTS_DIR", filepath.Join(dir, "projects"))).To(gomega.Succeed())
			gomega.Expect(os.Setenv("HOME", dir)).To(gomega.Succeed())

			argv := make([]string, 0, len(test.Argv))
			for _, argument := range test.Argv {
				argv = append(argv, strings.ReplaceAll(argument, "<ROOT>", dir))
			}
			var stdout, stderr bytes.Buffer
			exit := driveshare.Run(argv, &stdout, &stderr)
			gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")
			gotOut := strings.ReplaceAll(stdout.String(), dir, "<ROOT>")
			gomega.Expect(gotOut).To(gomega.Equal(test.Stdout), test.Name+": stdout")
			gotErr := scrubDriveShare(strings.ReplaceAll(stderr.String(), dir, "<ROOT>"))
			wantErr := scrubDriveShare(test.Stderr)
			gomega.Expect(gotErr).To(gomega.Equal(wantErr), test.Name+": stderr")
		}
	})

	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("drive-share"))
	})
})
