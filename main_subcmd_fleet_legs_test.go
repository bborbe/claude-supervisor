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

	"github.com/bborbe/claude-supervisor/pkg/fleetlegs"
)

// Parity test for `fleet-legs`, asserted against the fixture captured from the Python
// (`testdata/cmdhelpers/capture_batch19.py`) before it was deleted.
//
// ⚠️ The fixture is the oracle and is never regenerated from this code.
//
// It records the digest AFTER the run and whether the mtime moved, because a write that
// silently did not land is the defect the script exists to prevent, and the
// attention-controller `fleet-digest-notify` tick ages a round by that mtime — a leg
// write must not be able to make a lapsed round read fresh.

// fleetLegsCase is one fixture case.
type fleetLegsCase struct {
	Name        string   `json:"name"`
	Digest      *string  `json:"digest"`
	Argv        []string `json:"argv"`
	Unreadable  bool     `json:"unreadable"`
	Stdout      string   `json:"stdout"`
	Stderr      string   `json:"stderr"`
	Exit        int      `json:"exit"`
	DigestAfter *string  `json:"digest_after"`
	MtimeMoved  *bool    `json:"mtime_moved"`
}

// argparseBlock matches Python's usage block, a runtime artifact rather than a contract:
// the program name and the wrapped option list differ by interpreter version, and the
// contract is the exit code plus the message.
var legsArgparseBlock = regexp.MustCompile(`(?s)^usage:.*?error:.*\n`)

// loadFleetLegsCases decodes the nineteenth-batch fixture file.
func loadFleetLegsCases() []fleetLegsCase {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "fleet_legs.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []fleetLegsCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

var _ = ginkgo.Describe("fleet-legs parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		for _, test := range loadFleetLegsCases() {
			dir := ginkgo.GinkgoT().TempDir()
			digest := filepath.Join(dir, "round.digest")
			if test.Unreadable {
				// A directory where a file is expected: every read fails with EISDIR.
				gomega.Expect(os.Mkdir(digest, 0o700)).To(gomega.Succeed())
			} else if test.Digest != nil {
				gomega.Expect(os.WriteFile(digest, []byte(*test.Digest), 0o600)).To(gomega.Succeed())
				// Pin the mtime so "did it move" is a real comparison rather than a
				// same-second coincidence.
				stamp := time.Unix(1_700_000_000, 0)
				gomega.Expect(os.Chtimes(digest, stamp, stamp)).To(gomega.Succeed())
			}
			before, statErr := os.Stat(digest)
			gomega.Expect(statErr).NotTo(gomega.HaveOccurred())

			argv := append([]string{"--digest", digest}, test.Argv...)
			var stdout, stderr bytes.Buffer
			exit := fleetlegs.Run(argv, &stdout, &stderr)

			// Order matters: the digest lives under the root, so the root is
			// replaced first (as the capture script does) or the digest token
			// swallows the prefix and the expected "<ROOT>/round.digest" can
			// never match.
			scrub := func(text string) string {
				text = strings.ReplaceAll(text, dir, "<ROOT>")
				return strings.ReplaceAll(text, digest, "<DIGEST>")
			}
			gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")
			gomega.Expect(scrub(stdout.String())).To(gomega.Equal(test.Stdout), test.Name+": stdout")
			scrubArgparse := func(text string) string {
				text = scrub(text)
				return legsArgparseBlock.ReplaceAllString(text, "<ARGPARSE>")
			}
			gomega.Expect(scrubArgparse(stderr.String())).To(gomega.Equal(scrubArgparse(test.Stderr)),
				test.Name+": stderr")

			if test.DigestAfter == nil {
				continue
			}
			body, readErr := os.ReadFile(digest)
			gomega.Expect(readErr).NotTo(gomega.HaveOccurred(), test.Name+": digest readable")
			gomega.Expect(scrub(string(body))).To(gomega.Equal(*test.DigestAfter), test.Name+": digest")
			if test.MtimeMoved != nil {
				after, _ := os.Stat(digest)
				gomega.Expect(after.ModTime().Equal(before.ModTime())).To(
					gomega.Equal(!*test.MtimeMoved), test.Name+": mtime preserved")
			}
		}
	})

	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("fleet-legs"))
	})
})
