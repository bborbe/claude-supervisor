// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/goalcondition"
)

// fixedGoalConditionNow is the clock the captured Python ran under.
var fixedGoalConditionNow = time.Date(2026, time.December, 19, 12, 0, 0, 0, time.UTC)

// goalConditionCase is one recorded invocation from goal_condition.json.
type goalConditionCase struct {
	Name   string   `json:"name"`
	Task   string   `json:"task"`
	Args   []string `json:"args"`
	Stdout string   `json:"stdout"`
	Stderr string   `json:"stderr"`
	Exit   int      `json:"exit"`
}

// loadGoalConditionCases decodes the fixture captured from the Python before it
// was deleted.
func loadGoalConditionCases() []goalConditionCase {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "goal_condition.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []goalConditionCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

// goalConditionRow derives the typed row the vault index would serve for a
// captured fixture task: the fixture stores only the page text, so its
// `mode:` / `target:` lines become the row's typed fields here — tests are the
// one place frontmatter may still be parsed.
func goalConditionRow(task string) pkg.VaultAPIRow {
	var row pkg.VaultAPIRow
	for _, line := range strings.Split(task, "\n") {
		name, value, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		value = strings.Trim(strings.TrimSpace(value), `'"`)
		switch strings.TrimSpace(name) {
		case "mode":
			row.Mode = value
		case "target":
			row.Target = value
		}
	}
	return row
}

// runGoalCondition writes the fixture task to a temp dir and runs the emitter
// against it with the pinned clock. The fixture invokes `--file Task.md`, so the
// emitter runs from inside that temp dir.
func runGoalCondition(task string, args []string) (string, string, int) {
	workdir := ginkgo.GinkgoT().TempDir()
	taskPath := filepath.Join(workdir, "Task.md")
	gomega.Expect(os.WriteFile(taskPath, []byte(task), 0o600)).To(gomega.Succeed())
	previous, err := os.Getwd()
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(os.Chdir(workdir)).To(gomega.Succeed())
	defer func() { gomega.Expect(os.Chdir(previous)).To(gomega.Succeed()) }()
	var out, errOut bytes.Buffer
	emitter := &goalcondition.Emitter{
		VaultCLI: func(string, string) ([]byte, error) { return []byte(`{}`), nil },
		Row: func(context.Context, string, string) (pkg.VaultAPIRow, error) {
			return goalConditionRow(task), nil
		},
		Now: func() time.Time { return fixedGoalConditionNow },
		Out: &out,
		Err: &errOut,
	}
	code := emitter.Run(args)
	return out.String(), errOut.String(), code
}

// goalLoopFixture returns the captured fixture task carrying `goal_loop: true`.
func goalLoopFixture() string {
	for _, captured := range loadGoalConditionCases() {
		if strings.Contains(captured.Task, "goal_loop: true") {
			return captured.Task
		}
	}
	ginkgo.Fail("goal_condition.json carries no goal_loop task")
	return ""
}

var _ = ginkgo.Describe("goal-condition", func() {
	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("goal-condition"))
	})

	ginkgo.It("matches the captured Python output byte for byte", func() {
		for _, want := range loadGoalConditionCases() {
			stdout, stderr, code := runGoalCondition(want.Task, want.Args)
			gomega.Expect(code).To(gomega.Equal(want.Exit), want.Name+": exit")
			gomega.Expect(stdout).To(gomega.Equal(want.Stdout), want.Name+": stdout")
			gomega.Expect(stderr).To(gomega.Equal(want.Stderr), want.Name+": stderr")
		}
	})

	ginkgo.It("emits all three forms with the /goal prefix for a goal_loop task", func() {
		cases := []struct {
			name string
			args []string
			form string
		}{
			{name: "full", args: []string{"--file", "Task.md", "--vault", "test-vault"}, form: "full"},
			{
				name: "compact",
				args: []string{
					"--file", "Task.md", "--vault", "test-vault",
					"--compact-at", "400", "--max-chars", "4000",
				},
				form: "compact",
			},
			{
				name: "probe",
				args: []string{
					"--file", "Task.md", "--vault", "test-vault",
					"--compact-at", "1", "--max-chars", "1300",
				},
				form: "probe",
			},
		}
		task := goalLoopFixture()
		gomega.Expect(task).To(gomega.ContainSubstring("goal_loop: true"))
		for _, want := range cases {
			stdout, stderr, code := runGoalCondition(task, want.args)
			gomega.Expect(code).To(gomega.Equal(0), want.name)
			gomega.Expect(stderr).To(gomega.ContainSubstring("form=" + want.form))
			gomega.Expect(stdout).To(gomega.HavePrefix("/goal "))
		}
	})
})
