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

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// Parity test for `fleet-snapshot`, asserted against the fixture captured from the
// Python (`testdata/cmdhelpers/capture_batch12.py`) before it was deleted.
//
// ⚠️ The fixture is the oracle and is never regenerated from this code — that would make
// the comparison self-referential.

// fleetSnapshotCase is one fixture case: the payload, the expected run and the digest
// marker it left behind.
type fleetSnapshotCase struct {
	Name   string  `json:"name"`
	Stdout string  `json:"stdout"`
	Stderr string  `json:"stderr"`
	Exit   int     `json:"exit"`
	Marker *string `json:"marker"`
}

// loadFleetSnapshotCases decodes the twelfth-batch fixture file.
func loadFleetSnapshotCases() []fleetSnapshotCase {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "fleet_snapshot.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []fleetSnapshotCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

// fleetSnapshotPayload returns each case's stdin payload, keyed by case name. The fixture
// records the run, not the input, so the payloads live here — one entry per case.
func fleetSnapshotPayload() map[string]string {
	sid1 := "11111111-1111-4111-8111-111111111111"
	sid2 := "22222222-2222-4222-8222-222222222222"
	return map[string]string{
		"writes the digest marker":           `{"` + sid1 + `":{"status":"running"},"` + sid2 + `":{"status":"idle"}}`,
		"accepts the sessions wrapper":       `{"sessions":{"` + sid1 + `":{"status":"running"}}}`,
		"accepts a list of objects":          `[{"status":"running"},{"status":"idle"}]`,
		"refuses an empty payload":           `{}`,
		"refuses an empty sessions wrapper":  `{"sessions":{}}`,
		"refuses an error envelope":          `{"error":"roster read failed"}`,
		"refuses a scalar entry":             `{"` + sid1 + `":"running"}`,
		"refuses a list of scalars":          `["running","idle"]`,
		"refuses without a digest path":      `{"` + sid1 + `":{"status":"running"}}`,
		"honours FLEET_SNAPSHOT_DIGEST_PATH": `{"` + sid1 + `":{"status":"running"}}`,
	}
}

// fleetSnapshotEnv marks the one case that supplies the digest path by environment.
func fleetSnapshotEnv() map[string]bool {
	return map[string]bool{"honours FLEET_SNAPSHOT_DIGEST_PATH": true}
}

var _ = ginkgo.Describe("fleet-snapshot parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		payloads := fleetSnapshotPayload()
		envCases := fleetSnapshotEnv()
		stamp := regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z`)
		for _, test := range loadFleetSnapshotCases() {
			dir := ginkgo.GinkgoT().TempDir()
			digest := filepath.Join(dir, "round.digest")

			args := []string{}
			if envCases[test.Name] {
				ginkgo.GinkgoT().Setenv("FLEET_SNAPSHOT_DIGEST_PATH", digest)
			} else {
				gomega.Expect(os.Unsetenv("FLEET_SNAPSHOT_DIGEST_PATH")).To(gomega.Succeed())
				// The one refusal case passes no --digest-path at all.
				if test.Name != "refuses without a digest path" {
					args = []string{"--digest-path", digest}
				}
			}

			var stdout, stderr bytes.Buffer
			exit := runFleetSnapshot(args, strings.NewReader(payloads[test.Name]), &stdout, &stderr)

			gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")
			gomega.Expect(stamp.ReplaceAllString(stdout.String(), "<TS>")).To(
				gomega.Equal(test.Stdout), test.Name+": stdout")
			gomega.Expect(stderr.String()).To(gomega.Equal(test.Stderr), test.Name+": stderr")

			if test.Marker == nil {
				_, statErr := os.Stat(digest)
				gomega.Expect(os.IsNotExist(statErr)).To(gomega.BeTrue(), test.Name+": no marker")
				continue
			}
			body, err := os.ReadFile(digest)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(stamp.ReplaceAllString(string(body), "<TS>")).To(
				gomega.Equal(*test.Marker), test.Name+": marker")
		}
	})

	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("fleet-snapshot"))
	})
})
