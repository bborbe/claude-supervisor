// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// recordingRunner records the command it was given and returns a fixed result.
type recordingRunner struct {
	out []byte
	err error
	cmd Command
}

func (r *recordingRunner) Run(ctx context.Context, cmd Command) ([]byte, error) {
	r.cmd = cmd
	return r.out, r.err
}

// writeClassifier writes a script file whose body the parked guard accepts.
func writeClassifier(body string) string {
	path := filepath.Join(ginkgo.GinkgoT().TempDir(), "flagged-rows.py")
	gomega.Expect(os.WriteFile(path, []byte(body), 0o600)).To(gomega.Succeed())
	return path
}

// writeTranscript creates <projects>/proj/<id>.jsonl with the given mtime.
func writeTranscript(projects, id string, mtime time.Time) {
	dir := filepath.Join(projects, "proj")
	gomega.Expect(os.MkdirAll(dir, 0o750)).To(gomega.Succeed())
	path := filepath.Join(dir, id+".jsonl")
	gomega.Expect(os.WriteFile(path, []byte("{}\n"), 0o600)).To(gomega.Succeed())
	gomega.Expect(os.Chtimes(path, mtime, mtime)).To(gomega.Succeed())
}

// marshalRows encodes rows as the classifier's payload.
func marshalRows(rows []map[string]any) []byte {
	out, err := json.Marshal(map[string]any{"rows": rows})
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return out
}

var _ = ginkgo.Describe("fleet: the fleet family comes from flagged-rows.py", func() {
	ctx := context.Background()
	const parkedBody = `BRANCHES = {"parked": True}`

	ginkgo.It("publishes every state including zero", func() {
		now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
		clock := libtime.NewCurrentDateTime()
		clock.SetNow(libtm(now))
		projects := ginkgo.GinkgoT().TempDir()
		writeTranscript(projects, "absent-a", now.Add(-100*time.Second))
		writeTranscript(projects, "absent-b", now.Add(-200*time.Second))
		writeTranscript(projects, "absent-c", now.Add(-50*time.Second))

		runner := &recordingRunner{out: marshalRows([]map[string]any{
			{"kind": "task", "role": "agent", "branch": "jump"},
			{"kind": "task", "role": "agent", "branch": "resume", "session_id": "absent-a"},
			{"kind": "task", "role": "agent", "branch": "create", "session_id": "absent-b"},
			{"kind": "task", "role": "agent", "branch": "degraded"},
			{"kind": "task", "role": "agent", "branch": "parked"},
			{"kind": "task", "role": "agent", "branch": "held-owner-live"},
			{"kind": "goal", "role": "manager", "branch": "jump"},
			{"kind": "goal", "role": "manager", "branch": "resume", "session_id": "absent-c"},
			{"kind": "topic", "role": "manager", "branch": "skip", "refused": []string{"manager-row"}},
			{"kind": "topic", "role": "manager", "branch": "skip"},
		})}
		reader := FleetReader{
			Script:      writeClassifier(parkedBody),
			Runner:      runner,
			ProjectsDir: projects,
			Now:         clock,
		}
		fleet, untimed, err := reader.Read(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(untimed).To(gomega.Equal(0))

		text, err := Render(ctx, Census{Fleet: fleet, Now: now})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(text).To(gomega.ContainSubstring("claude_fleet_rows_census_ok 1"))
		for state, count := range map[string]int{"live": 1, "absent": 2, "unknown": 1, "parked": 1, "held": 1} {
			gomega.Expect(text).To(gomega.ContainSubstring(
				`claude_fleet_rows{kind="task",role="worker",state="` + state + `"} ` + strconv.Itoa(count)))
		}
		for state, count := range map[string]int{"live": 1, "absent": 1, "unknown": 0, "parked": 0, "held": 0} {
			gomega.Expect(text).To(gomega.ContainSubstring(
				`claude_fleet_rows{kind="goal",role="manager",state="` + state + `"} ` + strconv.Itoa(count)))
		}
		for state, count := range map[string]int{"live": 1, "absent": 0, "unknown": 0, "parked": 0, "held": 1} {
			gomega.Expect(text).To(gomega.ContainSubstring(
				`claude_fleet_rows{kind="topic",role="manager",state="` + state + `"} ` + strconv.Itoa(count)))
		}
		gomega.Expect(text).To(gomega.ContainSubstring(
			`claude_fleet_absent_age_seconds{role="worker",quantile="0.5"} 100`))
		gomega.Expect(text).To(gomega.ContainSubstring(
			`claude_fleet_absent_age_seconds{role="worker",quantile="0.9"} 200`))
		gomega.Expect(text).To(gomega.ContainSubstring(
			`claude_fleet_absent_age_seconds{role="manager",quantile="0.5"} 50`))
	})

	ginkgo.It("degrades to census_ok 0 when the classifier fails", func() {
		stderr := "Traceback (most recent call last):\n  File \"x\", line 1\nFileNotFoundError: 'vault-cli'"
		runner := &recordingRunner{err: errors.Errorf(
			ctx, "run python3 failed: exit 1: %s", lastNonEmptyLine(stderr))}
		reader := FleetReader{Script: writeClassifier(parkedBody), Runner: runner}
		_, _, err := reader.Read(ctx)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("FileNotFoundError: 'vault-cli'"))
		gomega.Expect(err.Error()).NotTo(gomega.ContainSubstring("Traceback"))

		text, renderErr := Render(ctx, Census{FleetErr: err.Error()})
		gomega.Expect(renderErr).NotTo(gomega.HaveOccurred())
		gomega.Expect(text).To(gomega.ContainSubstring("claude_fleet_rows_census_ok 0"))
		gomega.Expect(text).NotTo(gomega.ContainSubstring("claude_fleet_rows{"))
	})

	ginkgo.It("refuses a classifier that does not declare parked", func() {
		path := writeClassifier("print('no branches here')")
		reader := FleetReader{Script: path, Runner: &recordingRunner{out: marshalRows(nil)}}
		_, _, err := reader.Read(ctx)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring(path))
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("claude-supervisor plugin must be updated"))
	})

	ginkgo.It("refuses a branch outside the state map", func() {
		runner := &recordingRunner{out: marshalRows([]map[string]any{
			{"kind": "task", "role": "agent", "branch": "frobnicate"},
		})}
		reader := FleetReader{Script: writeClassifier(parkedBody), Runner: runner}
		_, _, err := reader.Read(ctx)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("frobnicate"))
	})

	ginkgo.It("invokes the script with a fixed argv and a bound", func() {
		runner := &recordingRunner{out: marshalRows(nil)}
		reader := FleetReader{Script: writeClassifier(parkedBody), Runner: runner}
		_, _, err := reader.Read(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(runner.cmd.Name).To(gomega.Equal("python3"))
		gomega.Expect(runner.cmd.Args).To(gomega.HaveLen(3))
		gomega.Expect(runner.cmd.Args[1:]).To(gomega.Equal([]string{"--json", "--no-pane"}))
		gomega.Expect(runner.cmd.Timeout).To(gomega.Equal(DefaultFleetRowsTimeout))
		pathEntry, ok := envValue(runner.cmd.Env, "PATH")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(pathEntry).NotTo(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("fleet: startup kills since local midnight", func() {
	ginkgo.It("startup kills reset at local midnight", func() {
		now := time.Date(2026, 12, 10, 10, 0, 0, 0, time.Local)
		body := strings.Join([]string{
			`2026/12/09 23:59:59 spawn rested in "starting"`,
			`2026/12/10 00:00:01 spawn rested in "starting"`,
			`garbage rested in "starting"`,
		}, "\n")
		path := filepath.Join(ginkgo.GinkgoT().TempDir(), "wrapper.log")
		gomega.Expect(os.WriteFile(path, []byte(body), 0o600)).To(gomega.Succeed())

		count := StartupKills(path, now)
		gomega.Expect(count).NotTo(gomega.BeNil())
		gomega.Expect(*count).To(gomega.Equal(1))
		gomega.Expect(StartupKills(filepath.Join(filepath.Dir(path), "missing"), now)).
			To(gomega.BeNil())
	})
})

// libtm converts a std time into libtime's DateTime.
func libtm(value time.Time) libtime.DateTime {
	return libtime.DateTime(value)
}

// envValue returns the value of key in env.
func envValue(env []string, key string) (string, bool) {
	prefix := key + "="
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			return strings.TrimPrefix(entry, prefix), true
		}
	}
	return "", false
}
