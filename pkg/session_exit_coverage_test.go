// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("SessionExitCoverage", func() {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	ended := func(at time.Time) string { return at.UTC().Format(time.RFC3339) }
	headless := func(id string, at time.Time) SpawnLedgerRow {
		return SpawnLedgerRow{
			"session_id": id,
			"mode":       SpawnModeHeadless,
			"ended_at":   ended(at),
		}
	}
	interactive := func(id string, at time.Time) SpawnLedgerRow {
		return SpawnLedgerRow{
			"session_id": id,
			"mode":       SpawnModeInteractive,
			"ended_at":   ended(at),
		}
	}
	ledger := func(rows ...SpawnLedgerRow) SpawnLedger {
		out := SpawnLedger{}
		for _, row := range rows {
			sid, _ := row["session_id"].(string)
			out[sid] = row
		}
		return out
	}
	record := func(dir, sid string) {
		gomega.Expect(os.WriteFile(
			filepath.Join(dir, "session-"+sid+".log"),
			[]byte("2026-12-15T10:00:00Z\tkind=exited\tpane=-\tsession="+sid+
				"\tpid=1\trc=0\tsignal=none\tsender=none\twriter=wrapper\tturns=1\n"),
			0o600,
		)).To(gomega.Succeed())
	}
	// childRecord writes the wrapper's durable session record naming childPID.
	childRecord := func(root, sid string, childPID int) {
		gomega.Expect(os.MkdirAll(filepath.Join(root, sid), 0o700)).To(gomega.Succeed())
		body := `{"id":"` + sid + `","child_pid":` +
			strconv.Itoa(childPID) + `}`
		gomega.Expect(os.WriteFile(
			filepath.Join(root, sid, "record.json"), []byte(body), 0o600,
		)).To(gomega.Succeed())
	}

	ginkgo.It("counts an exited headless session with an exit record as covered", func() {
		dir := ginkgo.GinkgoT().TempDir()
		record(dir, "s1")
		coverage := ComputeSessionExitCoverage(
			ledger(headless("s1", now.Add(-time.Hour))), dir, "", now,
			SessionExitCoverageDefaultWindow,
		)
		gomega.Expect(coverage.Exited).To(gomega.Equal(1))
		gomega.Expect(coverage.Recorded).To(gomega.Equal(1))
		gomega.Expect(coverage.Missing).To(gomega.BeEmpty())
		gomega.Expect(coverage.Percent()).To(gomega.Equal("100.0"))
	})

	ginkgo.It("counts an exited headless session with no record as uncovered", func() {
		dir := ginkgo.GinkgoT().TempDir()
		record(dir, "covered")
		coverage := ComputeSessionExitCoverage(
			ledger(
				headless("covered", now.Add(-2*time.Hour)),
				headless("missing", now.Add(-time.Hour)),
			),
			dir, "", now, SessionExitCoverageDefaultWindow,
		)
		gomega.Expect(coverage.Exited).To(gomega.Equal(2))
		gomega.Expect(coverage.Recorded).To(gomega.Equal(1))
		gomega.Expect(coverage.Missing).To(gomega.Equal([]string{"missing"}))
		gomega.Expect(coverage.Percent()).To(gomega.Equal("50.0"))
	})

	ginkgo.It("ignores rows outside the window and non-headless rows", func() {
		dir := ginkgo.GinkgoT().TempDir()
		record(dir, "inside")
		record(dir, "interactive")
		record(dir, "old")
		coverage := ComputeSessionExitCoverage(
			ledger(
				headless("inside", now.Add(-time.Hour)),
				headless("old", now.Add(-25*time.Hour)),
				interactive("interactive", now.Add(-time.Hour)),
			),
			dir, "", now, SessionExitCoverageDefaultWindow,
		)
		gomega.Expect(coverage.Exited).To(gomega.Equal(1))
		gomega.Expect(coverage.Recorded).To(gomega.Equal(1))
	})

	ginkgo.It("does not count an empty or unparseable record file", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.WriteFile(
			filepath.Join(dir, "session-empty.log"), nil, 0o600,
		)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(
			filepath.Join(dir, "session-garbage.log"), []byte("not a record\n"), 0o600,
		)).To(gomega.Succeed())
		coverage := ComputeSessionExitCoverage(
			ledger(
				headless("empty", now.Add(-time.Hour)),
				headless("garbage", now.Add(-time.Hour)),
			),
			dir, "", now, SessionExitCoverageDefaultWindow,
		)
		gomega.Expect(coverage.Exited).To(gomega.Equal(2))
		gomega.Expect(coverage.Recorded).To(gomega.Equal(0))
		gomega.Expect(coverage.Percent()).To(gomega.Equal("0.0"))
	})

	ginkgo.It("excludes a live between-turn worker whose child is still alive", func() {
		dir := ginkgo.GinkgoT().TempDir()
		sessions := ginkgo.GinkgoT().TempDir()
		childRecord(sessions, "live", os.Getpid())
		coverage := ComputeSessionExitCoverage(
			ledger(headless("live", now.Add(-time.Hour))), dir, sessions, now,
			SessionExitCoverageDefaultWindow,
		)
		gomega.Expect(coverage.Exited).To(gomega.Equal(0))
		gomega.Expect(coverage.Recorded).To(gomega.Equal(0))
		gomega.Expect(coverage.Missing).To(gomega.BeEmpty())
	})

	ginkgo.It("counts a session whose child is no longer alive as exited", func() {
		dir := ginkgo.GinkgoT().TempDir()
		sessions := ginkgo.GinkgoT().TempDir()
		childRecord(sessions, "dead", 999999)
		coverage := ComputeSessionExitCoverage(
			ledger(headless("dead", now.Add(-time.Hour))), dir, sessions, now,
			SessionExitCoverageDefaultWindow,
		)
		gomega.Expect(coverage.Exited).To(gomega.Equal(1))
		gomega.Expect(coverage.Recorded).To(gomega.Equal(0))
		gomega.Expect(coverage.Missing).To(gomega.Equal([]string{"dead"}))
	})

	ginkgo.It("renders the job line with both numbers and the percentage", func() {
		coverage := SessionExitCoverage{
			Window:   24 * time.Hour,
			Exited:   4,
			Recorded: 3,
			Missing:  []string{"s4"},
		}
		gomega.Expect(coverage.Line()).To(gomega.Equal(
			"job=session-exit-coverage action=coverage window_hours=24" +
				" exited=4 recorded=3 missing=1 coverage_pct=75.0",
		))
	})

	ginkgo.It("prints a fractional window as given, not rounded", func() {
		coverage := SessionExitCoverage{Window: 90 * time.Minute, Exited: 1, Recorded: 1}
		gomega.Expect(coverage.Line()).To(gomega.Equal(
			"job=session-exit-coverage action=coverage window_hours=1.5" +
				" exited=1 recorded=1 missing=0 coverage_pct=100.0",
		))
	})

	ginkgo.It("does not count a spawn or heartbeat marker line as an end record", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.WriteFile(
			filepath.Join(dir, "session-markers.log"),
			[]byte("2026-12-15T10:00:00Z\tkind=spawn\tpane=-\tsession=markers\tpid=1\n"+
				"2026-12-15T10:00:30Z\tkind=heartbeat\tpane=-\tsession=markers\tpid=1\n"),
			0o600,
		)).To(gomega.Succeed())
		coverage := ComputeSessionExitCoverage(
			ledger(headless("markers", now.Add(-time.Hour))), dir, "", now,
			SessionExitCoverageDefaultWindow,
		)
		gomega.Expect(coverage.Exited).To(gomega.Equal(1))
		gomega.Expect(coverage.Recorded).To(gomega.Equal(0))
		gomega.Expect(coverage.Missing).To(gomega.Equal([]string{"markers"}))
	})

	ginkgo.It("keeps an invalid session id in the denominator as uncovered", func() {
		dir := ginkgo.GinkgoT().TempDir()
		coverage := ComputeSessionExitCoverage(
			ledger(headless("../escape", now.Add(-time.Hour))), dir, "", now,
			SessionExitCoverageDefaultWindow,
		)
		gomega.Expect(coverage.Exited).To(gomega.Equal(1))
		gomega.Expect(coverage.Recorded).To(gomega.Equal(0))
		gomega.Expect(coverage.Missing).To(gomega.Equal([]string{"../escape"}))
	})
})
