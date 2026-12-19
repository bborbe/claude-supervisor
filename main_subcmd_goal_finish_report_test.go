// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/goalfinishreport"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Parity test for `goal-finish-report`, asserted against the fixture captured
// from the Python (`testdata/cmdhelpers/capture_batch36.py`) before deletion.
//
// ⚠️ The fixture is the oracle and is never regenerated from this code.
type goalFinishOwn struct {
	Verdict   string `json:"verdict"`
	Reason    string `json:"reason"`
	Session   string `json:"session"`
	Loop      string `json:"loop"`
	SessionID string `json:"session_id"`
	Detail    string `json:"detail"`
}
type goalFinishKeeper struct {
	Tier string         `json:"tier"`
	Own  *goalFinishOwn `json:"own"`
}
type goalFinishSub struct {
	RC     int    `json:"rc"`
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
}
type goalFinishSubs struct {
	Stop   *goalFinishSub `json:"stop"`
	Config *goalFinishSub `json:"config"`
	Set    *goalFinishSub `json:"set"`
}
type goalFinishCase struct {
	Name      string            `json:"name"`
	HeldOut   bool              `json:"held_out"`
	Index     int               `json:"index"`
	Argv      []string          `json:"argv"`
	Files     map[string]string `json:"files"`
	Keeper    *goalFinishKeeper `json:"keeper"`
	Declaring string            `json:"declaring"`
	Subs      goalFinishSubs    `json:"subs"`
	Commands  [][]string        `json:"commands"`
	Exit      int               `json:"exit"`
	Stdout    string            `json:"stdout"`
	Stderr    string            `json:"stderr"`
}

var goalFinishUnreadable = regexp.MustCompile(`(?s)(is unreadable) \(.*\)\n`)

func scrubGoalFinish(text string) string {
	text = strings.ReplaceAll(text, "goal-finish-report.py", "goal-finish-report")
	return goalFinishUnreadable.ReplaceAllString(text, "$1 (<ERR>)\n")
}
func loadGoalFinishCases() []goalFinishCase {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "goal_finish_report.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []goalFinishCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

type goalFinishResolver struct {
	keeper    *goalFinishKeeper
	declaring string
}

func (r goalFinishResolver) PagePath(vault, goal, goalsDir string) string {
	path := filepath.Join(vault, goalsDir, goal+".md")
	if _, err := os.Stat(path); err != nil {
		return ""
	}
	return path
}
func (r goalFinishResolver) KeeperAbove(
	_ context.Context, _, _, _ string,
) (string, *pkg.Ownership) {
	if r.keeper == nil {
		return goalfinishreport.KeeperFleet, nil
	}
	if r.keeper.Own == nil {
		return r.keeper.Tier, nil
	}
	return r.keeper.Tier, &pkg.Ownership{
		Verdict:   r.keeper.Own.Verdict,
		Reason:    r.keeper.Own.Reason,
		Session:   r.keeper.Own.Session,
		Loop:      r.keeper.Own.Loop,
		SessionID: r.keeper.Own.SessionID,
		Detail:    r.keeper.Own.Detail,
	}
}
func (r goalFinishResolver) DeclaringTopic(_, _, _ string) (string, string) {
	if r.declaring == "UNREADABLE" {
		return "", "topics folder unreadable"
	}
	return r.declaring, ""
}

// GoalState serves the fixture page through the vault-api shape the production
// resolver reads: the status from the fixture's frontmatter and the body after
// the fence. It is test code.
func (r goalFinishResolver) GoalState(
	_ context.Context, vault, goal, goalsDir string,
) (string, string, error) {
	path := r.PagePath(vault, goal, goalsDir)
	if path == "" {
		return "", "", os.ErrNotExist
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	fm, body := regressionFixtureSplit(text)
	return regressionFixtureScalar(fm, "status"), body, nil
}

type goalFinishRunner struct {
	subs goalFinishSubs
	root string
	cmds [][]string
}

func (r *goalFinishRunner) pick(argv []string) *goalFinishSub {
	if len(argv) >= 2 && argv[1] == "manager-liveness" {
		if r.subs.Stop != nil {
			return r.subs.Stop
		}
		return &goalFinishSub{}
	}
	if len(argv) >= 2 && strings.HasSuffix(argv[0], "vault-cli") && argv[1] == "config" {
		if r.subs.Config != nil {
			return r.subs.Config
		}
		return &goalFinishSub{Stdout: "[]"}
	}
	if r.subs.Set != nil {
		return r.subs.Set
	}
	return &goalFinishSub{}
}
func (r *goalFinishRunner) Run(_ context.Context, argv []string) (int, string, string, error) {
	rendered := make([]string, len(argv))
	for i, a := range argv {
		rendered[i] = strings.ReplaceAll(a, r.root, "<ROOT>")
	}
	r.cmds = append(r.cmds, rendered)
	sub := r.pick(argv)
	return sub.RC,
		strings.ReplaceAll(sub.Stdout, "<ROOT>", r.root),
		strings.ReplaceAll(sub.Stderr, "<ROOT>", r.root),
		nil
}

var _ = ginkgo.Describe("goal-finish-report parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		gomega.Expect(os.Setenv("CLAUDE_WRAPPER_BIN", "claude-wrapper")).To(gomega.Succeed())
		cases := loadGoalFinishCases()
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
				body := strings.ReplaceAll(content, "<ROOT>", dir)
				gomega.Expect(os.WriteFile(path, []byte(body), 0o600)).To(gomega.Succeed())
			}
			argv := make([]string, 0, len(test.Argv))
			for _, argument := range test.Argv {
				argv = append(argv, strings.ReplaceAll(argument, "<ROOT>", dir))
			}
			resolver := goalFinishResolver{keeper: test.Keeper, declaring: test.Declaring}
			runner := &goalFinishRunner{subs: test.Subs, root: dir}
			var stdout, stderr bytes.Buffer
			exit := goalfinishreport.RunWithDeps(
				context.Background(), argv, &stdout, &stderr, resolver, runner,
			)
			gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")
			gotOut := scrubGoalFinish(strings.ReplaceAll(stdout.String(), dir, "<ROOT>"))
			gomega.Expect(gotOut).To(gomega.Equal(scrubGoalFinish(test.Stdout)), test.Name+": stdout")
			gotErr := scrubGoalFinish(strings.ReplaceAll(stderr.String(), dir, "<ROOT>"))
			gomega.Expect(gotErr).To(gomega.Equal(scrubGoalFinish(test.Stderr)), test.Name+": stderr")
			cmds := runner.cmds
			if cmds == nil {
				cmds = [][]string{}
			}
			gomega.Expect(cmds).To(gomega.Equal(test.Commands), test.Name+": commands")
		}
		gomega.Expect(heldOut).To(gomega.Equal(1), "exactly one held-out case")
	})
	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("goal-finish-report"))
	})
})
