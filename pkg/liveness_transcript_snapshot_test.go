// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// globIdle is the per-id lookup the snapshot replaced, kept verbatim as the
// reference the snapshot must agree with. It walks the whole tree on every call,
// which is why it was replaced — and why it is a sound oracle for WHAT the
// answer should be.
func globIdle(projectsDir string, now libtime.CurrentDateTimeGetter) func(string) *time.Duration {
	return func(sid string) *time.Duration {
		if sid == "" || strings.ContainsAny(sid, `*?[]/\`) {
			return nil
		}
		matches, err := filepath.Glob(filepath.Join(projectsDir, "*", sid+"*.jsonl"))
		if err != nil {
			return nil
		}
		var newest time.Time
		found := false
		for _, path := range matches {
			info, statErr := os.Stat(path)
			if statErr != nil {
				continue
			}
			if !found || info.ModTime().After(newest) {
				newest = info.ModTime()
				found = true
			}
		}
		if !found {
			return nil
		}
		idle := time.Time(now.Now()).Sub(newest)
		if idle < 0 {
			idle = 0
		}
		return &idle
	}
}

func writeAgedFile(dir, project, name string, age time.Duration, now time.Time) {
	sub := filepath.Join(dir, project)
	gomega.Expect(os.MkdirAll(sub, 0o700)).To(gomega.Succeed())
	path := filepath.Join(sub, name)
	gomega.Expect(os.WriteFile(path, []byte("{}\n"), 0o600)).To(gomega.Succeed())
	stamp := now.Add(-age)
	gomega.Expect(os.Chtimes(path, stamp, stamp)).To(gomega.Succeed())
}

// The five-state fixture. Ids are UUID-shaped so IsSessionID accepts them.
const (
	fixLive       = "aaaaaaaa-0000-4000-8000-000000000001"
	fixRecent     = "cccccccc-0000-4000-8000-000000000001" // dead record, fresh transcript
	fixStale      = "cccccccc-0000-4000-8000-000000000002" // dead record, old transcript
	fixAmbigOne   = "dddddddd-0000-4000-8000-000000000001"
	fixAmbigTwo   = "dddddddd-0000-4000-8000-000000000002"
	fixAmbigPref  = "dddddddd"
	fixMalformed  = "not a session id"
	fixNoiseInDir = "eeeeeeee-0000-4000-8000-000000000001"
)

// buildOracleFixture writes a transcript tree whose shapes the per-id glob and
// the snapshot could disagree on: one id in two project dirs, a hidden dir, a
// non-`.jsonl` file sharing an id's prefix, and a plain file at the top level.
func buildOracleFixture(dir string, now time.Time) {
	writeAgedFile(dir, "p1", fixLive+".jsonl", time.Minute, now)
	writeAgedFile(dir, "p1", fixRecent+".jsonl", time.Hour, now)
	writeAgedFile(dir, "p2", fixRecent+".jsonl", 30*time.Second, now) // newest wins
	writeAgedFile(dir, "p2", fixStale+".jsonl", time.Hour, now)
	writeAgedFile(dir, "p2", fixStale+".txt", time.Second, now) // not a transcript
	writeAgedFile(dir, ".hidden", fixNoiseInDir+".jsonl", time.Minute, now)
	gomega.Expect(os.WriteFile(filepath.Join(dir, "top-level.jsonl"), []byte("{}\n"), 0o600)).
		To(gomega.Succeed())
}

// oracleFixtureVerdicts runs the fixture's sessions through OracleVerdicts with
// the given transcript lookup.
func oracleFixtureVerdicts(idle func(string) *time.Duration) []OracleVerdictResult {
	alive, dead := true, false
	nonCluster := "mcp-timer"
	return OracleVerdicts(OracleRequest{
		SessionIDs: []string{
			fixLive, fixRecent, fixStale, fixAmbigPref, fixMalformed, fixNoiseInDir,
		},
		Rows: []OracleRow{
			{SessionID: fixLive, Live: &alive, Source: nonCluster},
			{SessionID: fixRecent, Live: &dead, Source: nonCluster},
			{SessionID: fixStale, Live: &dead, Source: nonCluster},
			{SessionID: fixAmbigOne, Live: &dead, Source: nonCluster},
			{SessionID: fixAmbigTwo, Live: &dead, Source: nonCluster},
		},
		RowsReadable: true,
		Registry: OracleRegistry{
			Readable: true,
			Entries: map[string]OracleEntry{
				fixLive:   {Alive: &alive},
				fixRecent: {Alive: &dead},
				fixStale:  {Alive: &dead},
			},
		},
		StoreReadable: true,
		Transcript:    idle,
	})
}

var _ = ginkgo.Describe("the transcript snapshot", func() {
	ctx := context.Background()

	ginkgo.It("serves the same verdict triples as the per-id glob it replaced, across all five states", func() {
		dir := ginkgo.GinkgoT().TempDir()
		now := time.Now()
		buildOracleFixture(dir, now)
		clock := fixedNow(now)

		before := oracleFixtureVerdicts(globIdle(dir, clock))
		after := oracleFixtureVerdicts(NewTranscriptSource(dir, clock).Snapshot(ctx).Idle)

		gomega.Expect(after).To(gomega.Equal(before))

		states := map[LivenessState]bool{}
		for _, verdict := range after {
			states[verdict.State] = true
		}
		gomega.Expect(states).To(gomega.HaveKey(LivenessLive))
		gomega.Expect(states).To(gomega.HaveKey(LivenessNotLive))
		gomega.Expect(states).To(gomega.HaveKey(LivenessUnknown))
		gomega.Expect(states).To(gomega.HaveKey(LivenessAmbiguous))
		gomega.Expect(states).To(gomega.HaveKey(LivenessMalformed))

		// The transcript was actually read: the fresh-transcript id turns on it,
		// and the stale one does not. Without this, a snapshot answering nil for
		// every id would pass the equality above only if the reference did too.
		byID := map[string]OracleVerdictResult{}
		for _, verdict := range after {
			byID[verdict.SessionID] = verdict
		}
		gomega.Expect(byID[fixRecent].State).To(gomega.Equal(LivenessUnknown))
		gomega.Expect(byID[fixRecent].Source).To(gomega.Equal(LivenessSourceTranscript))
		gomega.Expect(byID[fixStale].State).To(gomega.Equal(LivenessNotLive))
	})

	ginkgo.It("answers every id exactly as the per-id glob does", func() {
		dir := ginkgo.GinkgoT().TempDir()
		now := time.Now()
		buildOracleFixture(dir, now)
		clock := fixedNow(now)
		reference := globIdle(dir, clock)
		snapshot := NewTranscriptSource(dir, clock).Snapshot(ctx)

		for _, sid := range []string{
			fixLive, fixRecent, fixStale, fixNoiseInDir, "cccccccc", "dddddddd",
			"top-level", "", "*", "..", "p1/x", "zzzz",
		} {
			want, got := reference(sid), snapshot.Idle(sid)
			if want == nil {
				gomega.Expect(got).To(gomega.BeNil(), "sid %q", sid)
				continue
			}
			gomega.Expect(got).ToNot(gomega.BeNil(), "sid %q", sid)
			gomega.Expect(*got).To(gomega.Equal(*want), "sid %q", sid)
		}
	})

	ginkgo.It("answers nil for every id when the projects dir cannot be read", func() {
		missing := filepath.Join(ginkgo.GinkgoT().TempDir(), "absent")
		snapshot := NewTranscriptSource(missing, fixedNow(time.Now())).Snapshot(ctx)
		gomega.Expect(snapshot.Idle(fixLive)).To(gomega.BeNil())
	})

	ginkgo.It("stops listing once the context is cancelled", func() {
		dir := ginkgo.GinkgoT().TempDir()
		buildOracleFixture(dir, time.Now())
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		files, err := NewTranscriptLister().List(cancelled, dir)
		gomega.Expect(err).To(gomega.MatchError(gomega.ContainSubstring("context canceled")))
		gomega.Expect(files).To(gomega.BeNil())
	})
})
