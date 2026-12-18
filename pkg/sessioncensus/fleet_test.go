// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// fakeFleetRows answers fixed rows or an error and records whether the read
// carried a deadline.
type fakeFleetRows struct {
	rows        []pkg.FlaggedRow
	err         error
	sawDeadline bool
}

func (f *fakeFleetRows) Rows(ctx context.Context) ([]pkg.FlaggedRow, error) {
	_, f.sawDeadline = ctx.Deadline()
	return f.rows, f.err
}

// writeTranscript creates <projects>/proj/<id>.jsonl with the given mtime.
func writeTranscript(projects, id string, mtime time.Time) {
	dir := filepath.Join(projects, "proj")
	gomega.Expect(os.MkdirAll(dir, 0o750)).To(gomega.Succeed())
	path := filepath.Join(dir, id+".jsonl")
	gomega.Expect(os.WriteFile(path, []byte("{}\n"), 0o600)).To(gomega.Succeed())
	gomega.Expect(os.Chtimes(path, mtime, mtime)).To(gomega.Succeed())
}

var _ = ginkgo.Describe("fleet: the fleet family comes from the Go flagged-rows source", func() {
	ctx := context.Background()

	ginkgo.It("publishes every state including zero", func() {
		now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
		clock := libtime.NewCurrentDateTime()
		clock.SetNow(libtm(now))
		projects := ginkgo.GinkgoT().TempDir()
		writeTranscript(projects, "absent-a", now.Add(-100*time.Second))
		writeTranscript(projects, "absent-b", now.Add(-200*time.Second))
		writeTranscript(projects, "absent-c", now.Add(-50*time.Second))

		source := &fakeFleetRows{rows: []pkg.FlaggedRow{
			{Kind: "task", Role: "agent", Branch: "jump"},
			{Kind: "task", Role: "agent", Branch: "resume", SessionID: "absent-a"},
			{Kind: "task", Role: "agent", Branch: "create", SessionID: "absent-b"},
			{Kind: "task", Role: "agent", Branch: "degraded"},
			{Kind: "task", Role: "agent", Branch: "parked"},
			{Kind: "task", Role: "agent", Branch: "held-owner-live"},
			{Kind: "goal", Role: "manager", Branch: "jump"},
			{Kind: "goal", Role: "manager", Branch: "resume", SessionID: "absent-c"},
			{Kind: "topic", Role: "manager", Branch: "skip", Refused: []string{"manager-row"}},
			{Kind: "topic", Role: "manager", Branch: "skip"},
		}}
		reader := FleetReader{
			Rows:        source,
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

	ginkgo.It("degrades to census_ok 0 when the rows source fails", func() {
		source := &fakeFleetRows{err: errors.Errorf(ctx, "vault-api unavailable")}
		reader := FleetReader{Rows: source}
		_, _, err := reader.Read(ctx)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("vault-api unavailable"))

		text, renderErr := Render(ctx, Census{FleetErr: err.Error()})
		gomega.Expect(renderErr).NotTo(gomega.HaveOccurred())
		gomega.Expect(text).To(gomega.ContainSubstring("claude_fleet_rows_census_ok 0"))
		gomega.Expect(text).NotTo(gomega.ContainSubstring("claude_fleet_rows{"))
	})

	ginkgo.It("refuses a branch outside the state map", func() {
		source := &fakeFleetRows{rows: []pkg.FlaggedRow{
			{Kind: "task", Role: "agent", Branch: "frobnicate"},
		}}
		reader := FleetReader{Rows: source}
		_, _, err := reader.Read(ctx)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("frobnicate"))
	})

	ginkgo.It("bounds the rows read and refuses a missing source", func() {
		source := &fakeFleetRows{}
		reader := FleetReader{Rows: source, Timeout: 3 * time.Second}
		_, _, err := reader.Read(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(source.sawDeadline).To(gomega.BeTrue())

		_, _, err = (&FleetReader{}).Read(ctx)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("no fleet rows source wired"))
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
