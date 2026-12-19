// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/subjectreap"
)

// Parity test for `subject-reap`, asserted against the fixture captured from the
// Python (`testdata/cmdhelpers/capture_batch38.py`) before deletion.

type subjectReapCase struct {
	Name    string            `json:"name"`
	HeldOut bool              `json:"held_out"`
	Index   int               `json:"index"`
	Files   map[string]string `json:"files"`
	Argv    []string          `json:"argv"`
	Config  *string           `json:"config"`
	Checks  map[string]any    `json:"checks"`
	Roster  []map[string]any  `json:"roster"`
	CardRC  int               `json:"card_rc"`
	CardOut string            `json:"card_out"`
	Exit    int               `json:"exit"`
	Stdout  string            `json:"stdout"`
	Stderr  string            `json:"stderr"`
}
type subjectReapRunner struct {
	root    string
	config  *string
	checks  map[string]any
	roster  []map[string]any
	cardRC  int
	cardOut string
}

func (r subjectReapRunner) Run(_ context.Context, argv []string) (int, string, string, error) {
	joined := strings.Join(argv, " ")
	switch {
	case strings.Contains(joined, "liveness-oracle"):
		if strings.Contains(joined, "--list") {
			raw, _ := json.Marshal(r.roster)
			return 0, string(raw), "", nil
		}
		sid := argv[len(argv)-1]
		rc, ok := r.checks[sid]
		if !ok {
			return 1, "", "", nil
		}
		if s, ok := rc.(string); ok && s == "raise" {
			return 0, "", "", errors.New("timeout")
		}
		f, _ := rc.(float64)
		return int(f), "", "", nil
	case strings.Contains(joined, "attention-ask"):
		return r.cardRC, r.cardOut, "", nil
	case len(argv) > 0 && strings.HasSuffix(argv[0], "vault-cli"):
		if r.config != nil && *r.config == "fail" {
			return 1, "", "boom\n", nil
		}
		if r.config != nil && *r.config == "config" {
			raw, _ := json.Marshal([]map[string]string{{
				"name": "testvault", "path": filepath.Join(r.root, "vault"),
				"tasks_dir": "25 Tasks", "goals_dir": "24 Goals",
			}})
			return 0, string(raw), "", nil
		}
		return 0, "[]", "", nil
	}
	return 0, "", "", nil
}
func scrubSubjectReap(text string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		text = strings.ReplaceAll(text, home, "<HOME>")
	}
	return strings.ReplaceAll(text, "subject-reap.py", "subject-reap")
}

var _ = ginkgo.Describe("subject-reap parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "subject_reap.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var cases []subjectReapCase
		gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
		heldOut := 0
		for _, test := range cases {
			if test.HeldOut {
				heldOut++
				continue
			}
			dir := ginkgo.GinkgoT().TempDir()
			for rel, content := range test.Files {
				path := filepath.Join(dir, rel)
				gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o700)).To(gomega.Succeed())
				gomega.Expect(os.WriteFile(path, []byte(content), 0o600)).To(gomega.Succeed())
			}
			argv := make([]string, 0, len(test.Argv))
			for _, a := range test.Argv {
				argv = append(argv, strings.ReplaceAll(a, "<ROOT>", dir))
			}
			vaultName := "vault"
			if test.Config != nil && *test.Config == "config" {
				vaultName = "testvault"
			}
			vaultRoot := filepath.Join(dir, "vault")
			deps := subjectreap.Deps{
				Runner: subjectReapRunner{
					root: dir, config: test.Config, checks: test.Checks,
					roster: test.Roster, cardRC: test.CardRC, cardOut: test.CardOut,
				},
				Now:          func() time.Time { return time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC) },
				VaultCLICmd:  []string{"vault-cli"},
				LivenessCmd:  []string{"liveness-oracle"},
				AttentionCmd: []string{"attention-ask"},
				VaultAPI:     newRegressionFixtureVaultAPI(map[string]string{vaultName: vaultRoot}),
				Vaults:       regressionFixtureVaultLister{vaults: []pkg.Vault{{Name: vaultName, Path: vaultRoot}}},
			}
			var stdout, stderr bytes.Buffer
			exit := subjectreap.RunWithDeps(context.Background(), argv, &stdout, &stderr, deps)
			gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")
			gotOut := scrubSubjectReap(strings.ReplaceAll(stdout.String(), dir, "<ROOT>"))
			gomega.Expect(gotOut).To(gomega.Equal(scrubSubjectReap(test.Stdout)), test.Name+": stdout")
			gotErr := scrubSubjectReap(strings.ReplaceAll(stderr.String(), dir, "<ROOT>"))
			gomega.Expect(gotErr).To(gomega.Equal(scrubSubjectReap(test.Stderr)), test.Name+": stderr")
		}
		gomega.Expect(heldOut).To(gomega.Equal(1), "exactly one held-out case")
	})
	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("subject-reap"))
	})
})
