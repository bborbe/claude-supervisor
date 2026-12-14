// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// Parity test for `fleet-register`, asserted against the fixture captured from the
// Python (`testdata/cmdhelpers/capture_batch11.py`) before it was deleted.
//
// ⚠️ The fixture is the oracle and is never regenerated from this code — that would make
// the comparison self-referential.

// fleetRegisterCase is one fixture case: the args, the expected run, and the
// registration files it left behind.
type fleetRegisterCase struct {
	Name   string                            `json:"name"`
	Args   []string                          `json:"args"`
	Stdout string                            `json:"stdout"`
	Stderr string                            `json:"stderr"`
	Exit   int                               `json:"exit"`
	Files  map[string]map[string]interface{} `json:"files"`
}

// loadFleetRegisterCases decodes the eleventh-batch fixture file.
func loadFleetRegisterCases() []fleetRegisterCase {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "fleet_register.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []fleetRegisterCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

// fleetRegisterEnv names the environment variable each case pointed the registration
// directory at. The fixture records the ARGS, not the environment, so the split lives
// here — one entry per case, and a case with no entry used the primary variable.
func fleetRegisterEnv() map[string]string {
	return map[string]string{
		"falls back to WORKER_MANAGER_STATE_DIR": "WORKER_MANAGER_STATE_DIR",
	}
}

// fleetRegisterCwd names the working directory each case ran in, when it was not the
// default one.
func fleetRegisterCwd() map[string]string {
	return map[string]string{
		"vault defaults to the cwd basename": "some-vault",
	}
}

var _ = ginkgo.Describe("fleet-register parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		envs := fleetRegisterEnv()
		cwds := fleetRegisterCwd()
		for _, test := range loadFleetRegisterCases() {
			root := ginkgo.GinkgoT().TempDir()
			work := filepath.Join(root, "cwd")
			if name, ok := cwds[test.Name]; ok {
				work = filepath.Join(root, name)
			}
			gomega.Expect(os.MkdirAll(work, 0o700)).To(gomega.Succeed())
			regDir := filepath.Join(root, "reg")
			gomega.Expect(os.MkdirAll(regDir, 0o700)).To(gomega.Succeed())

			gomega.Expect(os.Unsetenv("SUPERVISOR_WORKER_MANAGER_DIR")).To(gomega.Succeed())
			gomega.Expect(os.Unsetenv("WORKER_MANAGER_STATE_DIR")).To(gomega.Succeed())
			key := "SUPERVISOR_WORKER_MANAGER_DIR"
			if override, ok := envs[test.Name]; ok {
				key = override
			}
			ginkgo.GinkgoT().Setenv(key, regDir)

			// The Python resolves the cwd's basename for a defaulted --vault, so the
			// test has to stand where that case stood.
			previous, err := os.Getwd()
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(os.Chdir(work)).To(gomega.Succeed())
			var stdout, stderr bytes.Buffer
			exit := runFleetRegister(test.Args, &stdout, &stderr)
			gomega.Expect(os.Chdir(previous)).To(gomega.Succeed())

			scrub := func(text string) string {
				text = strings.ReplaceAll(text, regDir, "<DIR>")
				return strings.ReplaceAll(text, root, "<ROOT>")
			}
			gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")
			gomega.Expect(scrub(stdout.String())).To(gomega.Equal(test.Stdout), test.Name+": stdout")
			gomega.Expect(scrub(stderr.String())).To(gomega.Equal(test.Stderr), test.Name+": stderr")

			// The registration itself, with the one field no fixture can pin.
			written := map[string]map[string]interface{}{}
			entries, err := os.ReadDir(regDir)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			for _, entry := range entries {
				if entry.IsDir() || strings.Contains(entry.Name(), ".tmp.") {
					continue
				}
				body, err := os.ReadFile(filepath.Join(regDir, entry.Name()))
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				var payload map[string]interface{}
				gomega.Expect(json.Unmarshal(body, &payload)).To(gomega.Succeed())
				gomega.Expect(payload["resolved_at"]).To(gomega.MatchRegexp(
					`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{6}\+00:00$`),
					test.Name+": resolved_at shape")
				payload["resolved_at"] = "<TS>"
				written[entry.Name()] = payload
			}
			gomega.Expect(written).To(gomega.Equal(test.Files), test.Name+": files")
		}
	})

	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("fleet-register"))
	})
})
