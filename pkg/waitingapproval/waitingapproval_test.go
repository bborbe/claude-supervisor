// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package waitingapproval_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/waitingapproval"
)

func TestWaitingApproval(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "waiting-approval suite")
}

// The cases below were captured from `scripts/waiting-approval-state.py` before this
// port: every verb, every refusal and every exit code, with the damaged-record arms
// included because a raw `--json` dump is exactly where an unvalidated record escapes.
type parityCase struct {
	Name           string      `json:"name"`
	Args           []string    `json:"args"`
	WantStdout     string      `json:"want_stdout"`
	WantStdoutSuf  string      `json:"want_stdout_suffix"`
	WantStderr     string      `json:"want_stderr"`
	WantStderrPref string      `json:"want_stderr_prefix"`
	WantExit       int         `json:"want_exit"`
	SetupWrite     *setupWrite `json:"setup_write"`
	SetupRaw       string      `json:"setup_raw"`
	Then           *parityCase `json:"then"`
}

type setupWrite struct {
	Topic  string   `json:"topic"`
	ItemID string   `json:"item_id"`
	Rows   []string `json:"rows"`
	Now    string   `json:"now"`
}

func loadCases() []parityCase {
	data, err := os.ReadFile("testdata/parity.json")
	if err != nil {
		ginkgo.Fail("read fixture: " + err.Error())
	}
	var cases []parityCase
	if err := json.Unmarshal(data, &cases); err != nil {
		ginkgo.Fail("parse fixture: " + err.Error())
	}
	return cases
}

var _ = ginkgo.Describe("waiting-approval-state", func() {
	var (
		ctx    context.Context
		cfg    waitingapproval.Config
		dir    string
		stdout *bytes.Buffer
		stderr *bytes.Buffer
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		dir = ginkgo.GinkgoT().TempDir()
		cfg = waitingapproval.Config{StateDir: dir}
		stdout = &bytes.Buffer{}
		stderr = &bytes.Buffer{}
	})

	run := func(args []string) int {
		stdout.Reset()
		stderr.Reset()
		return waitingapproval.Run(ctx, cfg, args, stdout, stderr)
	}

	ginkgo.It("renders the Python's own output for every captured case", func() {
		cases := loadCases()
		gomega.Expect(cases).NotTo(gomega.BeEmpty())
		for _, tc := range cases {
			ginkgo.By(tc.Name)
			if tc.SetupRaw != "" {
				gomega.Expect(os.WriteFile(filepath.Join(dir, "manager-layer.json"),
					[]byte(tc.SetupRaw), 0o600)).To(gomega.Succeed())
			}
			if tc.SetupWrite != nil {
				_, err := waitingapproval.WriteState(ctx, cfg, tc.SetupWrite.Topic, tc.SetupWrite.ItemID,
					tc.SetupWrite.Rows, tc.SetupWrite.Now)
				gomega.Expect(err).To(gomega.BeNil())
			}
			gomega.Expect(run(tc.Args)).To(gomega.Equal(tc.WantExit), tc.Name)
			if tc.WantStdout != "" {
				gomega.Expect(stdout.String()).To(gomega.Equal(tc.WantStdout), tc.Name)
			}
			if tc.WantStdoutSuf != "" {
				gomega.Expect(stdout.String()).To(gomega.HaveSuffix(tc.WantStdoutSuf), tc.Name)
			}
			if tc.WantStderr != "" {
				gomega.Expect(stderr.String()).To(gomega.Equal(tc.WantStderr), tc.Name)
			}
			if tc.WantStderrPref != "" {
				gomega.Expect(stderr.String()).To(gomega.HavePrefix(tc.WantStderrPref), tc.Name)
			}
			if tc.Then != nil {
				gomega.Expect(run(tc.Then.Args)).To(gomega.Equal(tc.Then.WantExit), tc.Then.Name)
				gomega.Expect(stdout.String()).To(gomega.Equal(tc.Then.WantStdout), tc.Then.Name)
			}
		}
	})

	ginkgo.It("says so when a recorded key disagrees with the derived one", func() {
		// A hand-edited record, or a derivation that moved under it: the two are printed
		// and the disagreement named, never silently resolved in favour of one.
		gomega.Expect(os.WriteFile(filepath.Join(dir, "manager-layer.json"),
			[]byte(`{"card_item_id":"abc123","key":"deadbeefdeadbeef","row_set":["a","b"],"posted_at":"2026-12-11T19:00:00+01:00"}`),
			0o600)).To(gomega.Succeed())
		gomega.Expect(run([]string{"read", "--topic", "manager-layer"})).To(gomega.Equal(0))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring(
			"⚠️ recorded key deadbeefdeadbeef disagrees with the derived"))
	})

	ginkgo.It("stamps posted_at from the clock when the caller gives no --now", func() {
		stamp := time.Date(2026, 12, 11, 20, 0, 0, 0, time.UTC)
		cfg.Now = func() time.Time { return stamp }
		gomega.Expect(run([]string{"write", "--topic", "manager-layer", "--item-id", "abc123",
			"--row", "a"})).To(gomega.Equal(0))
		gomega.Expect(run([]string{"read", "--topic", "manager-layer"})).To(gomega.Equal(0))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("posted_at:    2026-12-11T20:00:00Z"))
	})
})
