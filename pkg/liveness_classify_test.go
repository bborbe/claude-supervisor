// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// classifyFixture is one state directory plus the clock the classifier reads.
type classifyFixture struct {
	stateDir    string
	gateDir     string
	projectsDir string
	now         time.Time
	cfg         ClassifyConfig
}

// newClassifyFixture builds the three directories and a fixed clock.
func newClassifyFixture() *classifyFixture {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	fixture := &classifyFixture{
		stateDir:    ginkgo.GinkgoT().TempDir(),
		gateDir:     ginkgo.GinkgoT().TempDir(),
		projectsDir: ginkgo.GinkgoT().TempDir(),
		now:         now,
	}
	fixture.cfg = ClassifyConfig{
		StateDir:         fixture.stateDir,
		GateLoopStateDir: fixture.gateDir,
		ProjectsDir:      fixture.projectsDir,
		Now:              now,
	}
	return fixture
}

// write places a file in the state directory, with its mtime set `age` before now.
func (f *classifyFixture) write(name, content string, age time.Duration) {
	path := filepath.Join(f.stateDir, name)
	gomega.Expect(os.WriteFile(path, []byte(content), 0o644)).To(gomega.Succeed())
	mtime := f.now.Add(-age)
	gomega.Expect(os.Chtimes(path, mtime, mtime)).To(gomega.Succeed())
}

// writeCadence places a `<slug>.cadence` with the given declared interval and age.
func (f *classifyFixture) writeCadence(slug string, interval int, age time.Duration) {
	f.write(slug+".cadence", fmt.Sprintf("%d\n", interval), age)
}

// writeTranscript places a transcript the work signal can find, `age` before now.
func (f *classifyFixture) writeTranscript(sessionID string, age time.Duration) {
	dir := filepath.Join(f.projectsDir, "escaped-cwd")
	gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
	path := filepath.Join(dir, sessionID+".jsonl")
	gomega.Expect(os.WriteFile(path, []byte("{}\n"), 0o644)).To(gomega.Succeed())
	mtime := f.now.Add(-age)
	gomega.Expect(os.Chtimes(path, mtime, mtime)).To(gomega.Succeed())
}

// writeGateHeartbeat places a gate heartbeat for a subject in one vault directory.
func (f *classifyFixture) writeGateHeartbeat(base string, age time.Duration) {
	dir := filepath.Join(f.gateDir, "private-personal")
	gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
	path := filepath.Join(dir, base+".heartbeat")
	gomega.Expect(os.WriteFile(path, []byte("tick\n"), 0o644)).To(gomega.Succeed())
	mtime := f.now.Add(-age)
	gomega.Expect(os.Chtimes(path, mtime, mtime)).To(gomega.Succeed())
}

var _ = ginkgo.Describe("classify", func() {
	ginkgo.Describe("date gates", func() {
		ginkgo.It("reads SLEEPING from a future .sleeping marker", func() {
			f := newClassifyFixture()
			f.writeCadence("goal--a", 900, 10*time.Hour)
			f.write("goal--a.sleeping", "2026-12-09T20:00:00Z\n", time.Hour)

			state, detail := Classify(f.cfg, "goal--a")
			gomega.Expect(state).To(gomega.Equal(ManagerLivenessSleeping))
			gomega.Expect(detail).To(gomega.HavePrefix("until 2026-12-09T20:00:00Z ("))
		})

		ginkgo.It("reads SLEEPING from a future defer_date", func() {
			f := newClassifyFixture()
			f.writeCadence("goal--a", 900, 10*time.Hour)
			deferDate := f.now.Add(2 * time.Hour)
			f.cfg.DeferDate = &deferDate

			state, detail := Classify(f.cfg, "goal--a")
			gomega.Expect(state).To(gomega.Equal(ManagerLivenessSleeping))
			gomega.Expect(detail).To(gomega.HavePrefix("defer_date until 2026-12-09T14:00:00Z"))
		})

		ginkgo.It("lets an EXPIRED .sleeping marker fall through to the age arithmetic", func() {
			// A `.sleeping` marker is only removed by `--arm`, so an expired one LINGERS.
			// It must stop suppressing the reading, or a manager that failed to wake
			// would never be reported.
			f := newClassifyFixture()
			f.writeCadence("goal--a", 900, 10*time.Hour)
			f.write("goal--a.sleeping", "2026-12-09T06:00:00Z\n", 6*time.Hour)

			state, _ := Classify(f.cfg, "goal--a")
			gomega.Expect(state).To(gomega.Equal(ManagerLivenessStale))
		})
	})

	ginkgo.Describe("stand-down", func() {
		ginkgo.It("reads STOPPED from a marker with no page gate", func() {
			f := newClassifyFixture()
			f.writeCadence("goal--a", 900, time.Minute)
			f.write("goal--a.stopped", "2026-12-09T11:00:00Z\n", time.Hour)

			state, detail := Classify(f.cfg, "goal--a")
			gomega.Expect(state).To(gomega.Equal(ManagerLivenessStopped))
			gomega.Expect(detail).To(gomega.Equal("marker present"))
		})

		ginkgo.It("marks a legacy stand-down as such", func() {
			f := newClassifyFixture()
			f.writeCadence("goal--a", 900, time.Minute)
			f.write("a.stopped", "2026-12-09T11:00:00Z\n", time.Hour)

			state, detail := Classify(f.cfg, "goal--a")
			gomega.Expect(state).To(gomega.Equal(ManagerLivenessStopped))
			gomega.Expect(detail).To(gomega.Equal("marker present (legacy record)"))
		})

		ginkgo.It("releases the stand-down only when the defer_date has passed", func() {
			// ⚠️ Only the `defer_date` releases a stand-down — never a `.sleeping` marker.
			// A lingering `.sleeping` would resurrect a session the operator stopped.
			f := newClassifyFixture()
			f.writeCadence("goal--a", 900, time.Minute)
			f.write("goal--a.stopped", "2026-12-09T09:00:00Z\n", 3*time.Hour)
			f.write("goal--a.sleeping", "2026-12-09T06:00:00Z\n", 6*time.Hour)
			deferDate := f.now.Add(-time.Hour)
			f.cfg.DeferDate = &deferDate

			state, _ := Classify(f.cfg, "goal--a")
			gomega.Expect(state).NotTo(gomega.Equal(ManagerLivenessStopped),
				"a passed defer_date releases the stand-down")

			// The same fixture WITHOUT the page gate stays STOPPED despite the expired
			// sleeping marker — the exclusion that keeps a deliberate stop in force.
			f.cfg.DeferDate = nil
			state, _ = Classify(f.cfg, "goal--a")
			gomega.Expect(state).To(gomega.Equal(ManagerLivenessStopped))
		})
	})

	ginkgo.Describe("record states", func() {
		ginkgo.It("reads UNARMED when no cadence record exists under either name", func() {
			f := newClassifyFixture()
			state, detail := Classify(f.cfg, "goal--a")
			gomega.Expect(state).To(gomega.Equal(ManagerLivenessUnarmed))
			gomega.Expect(detail).To(gomega.Equal("no cadence file under either name"))
		})

		ginkgo.It("reads INVALID when the cadence record cannot be parsed", func() {
			// ⚠️ UNARMED and INVALID must never be collapsed: INVALID is a probe
			// failure, UNARMED is a fact about the fleet.
			f := newClassifyFixture()
			f.write("goal--a.cadence", "not-a-number\n", time.Minute)
			state, detail := Classify(f.cfg, "goal--a")
			gomega.Expect(state).To(gomega.Equal(ManagerLivenessInvalid))
			gomega.Expect(detail).To(gomega.HavePrefix("unreadable cadence file ("))
		})

		ginkgo.It("reads OK for a fresh cadence", func() {
			f := newClassifyFixture()
			f.writeCadence("goal--a", 900, time.Minute)
			state, detail := Classify(f.cfg, "goal--a")
			gomega.Expect(state).To(gomega.Equal(ManagerLivenessOK))
			gomega.Expect(detail).To(gomega.HavePrefix("age=60s limit=1080s period=900s(reported) work=none"))
		})

		ginkgo.It("reads STALE when no round ran and there is no work signal", func() {
			f := newClassifyFixture()
			f.writeCadence("goal--a", 900, 10*time.Hour)
			state, detail := Classify(f.cfg, "goal--a")
			gomega.Expect(state).To(gomega.Equal(ManagerLivenessStale))
			gomega.Expect(detail).To(gomega.ContainSubstring("work=none"))
		})

		ginkgo.It("reads WORKING when the transcript moved inside the limit", func() {
			// ⚠️ WORKING, never OK: the work signal proves the session is alive and busy,
			// so nothing may restart it mid-turn — but it is not running its loop.
			//
			// The cadence is aged past the LIMIT (1080 s) but still inside the hard cap
			// (5 x 900 = 4500 s), which is the band WORKING covers. Past the cap the same
			// fixture reads LAPSED — see the next case.
			f := newClassifyFixture()
			f.writeCadence("goal--a", 900, 2000*time.Second)
			f.write("goal--a.session", "11111111-2222-4333-8444-555555555555\n", 2000*time.Second)
			f.writeTranscript("11111111-2222-4333-8444-555555555555", time.Minute)

			state, detail := Classify(f.cfg, "goal--a")
			gomega.Expect(state).To(gomega.Equal(ManagerLivenessWorking))
			gomega.Expect(detail).To(gomega.ContainSubstring("working (no round; work 60s ago)"))
		})

		ginkgo.It("reads LAPSED once the arm file is past the hard cap", func() {
			// ⚠️ LAPSED, never WORKING: the work signal proves the session is ALIVE, not
			// that it will ever round again. Seven goal loops sat dead for up to 15 h
			// while every keep-alive counted a fresh `work=` as healthy (2026-11-15).
			f := newClassifyFixture()
			f.writeCadence("goal--a", 900, 20*time.Hour)
			f.write("goal--a.session", "11111111-2222-4333-8444-555555555555\n", 20*time.Hour)
			f.writeTranscript("11111111-2222-4333-8444-555555555555", time.Minute)

			state, detail := Classify(f.cfg, "goal--a")
			gomega.Expect(state).To(gomega.Equal(ManagerLivenessLapsed))
			gomega.Expect(detail).To(gomega.ContainSubstring("lapsed (no round past the cap"))
		})
	})

	ginkgo.Describe("gate states", func() {
		ginkgo.It("reads IDLE when the gate ticked but no round and no work ran", func() {
			// ⚠️ IDLE, never OK: a gate tick proves the TIMER works, not that the manager
			// produced anything.
			f := newClassifyFixture()
			f.writeCadence("goal--a", 900, 10*time.Hour)
			f.writeGateHeartbeat("a", 5*time.Minute)

			state, detail := Classify(f.cfg, "goal--a")
			gomega.Expect(state).To(gomega.Equal(ManagerLivenessIdle))
			gomega.Expect(detail).To(gomega.ContainSubstring("gate-driven (gate tick 300s ago"))
		})

		ginkgo.It("reads IDLE gate-down when the whole loop is silent", func() {
			// Reporting STALE here would turn one dead gate into an uncapped restart
			// storm across the tier.
			f := newClassifyFixture()
			f.writeCadence("goal--a", 900, 10*time.Hour)
			f.writeGateHeartbeat("a", 3*time.Hour)

			state, detail := Classify(f.cfg, "goal--a")
			gomega.Expect(state).To(gomega.Equal(ManagerLivenessIdle))
			gomega.Expect(detail).To(gomega.ContainSubstring("gate-down"))
		})

		ginkgo.It("keeps a gate-watched goal out of EXITED", func() {
			// ⚠️ An unregistered `.session` id and a still transcript are the NORMAL state
			// for a gate-held subject, not death.
			f := newClassifyFixture()
			f.writeCadence("goal--a", 900, time.Minute)
			f.write("goal--a.session", "11111111-2222-4333-8444-555555555555\n", time.Minute)
			f.writeTranscript("11111111-2222-4333-8444-555555555555", 5*time.Hour)
			f.writeGateHeartbeat("a", 5*time.Minute)
			f.cfg.Registry = func(string) (bool, bool) { return false, true }

			state, _ := Classify(f.cfg, "goal--a")
			gomega.Expect(state).NotTo(gomega.Equal(ManagerLivenessExited))
		})
	})

	ginkgo.Describe("EXITED", func() {
		ginkgo.It("reads EXITED for a fresh cadence with a dead registry entry and an idle transcript", func() {
			// ⚠️ The `.cadence` file survives the session, so a manager that died minutes
			// ago keeps a FRESH record and read OK — five flagged managers were reported
			// OK while exited (2026-11-18).
			f := newClassifyFixture()
			f.writeCadence("topic--a", 900, time.Minute)
			f.write("topic--a.session", "11111111-2222-4333-8444-555555555555\n", time.Minute)
			f.writeTranscript("11111111-2222-4333-8444-555555555555", 5*time.Hour)
			f.cfg.Registry = func(string) (bool, bool) { return false, true }

			state, detail := Classify(f.cfg, "topic--a")
			gomega.Expect(state).To(gomega.Equal(ManagerLivenessExited))
			gomega.Expect(detail).To(gomega.ContainSubstring(
				"no NON-DEAD registry entry for 11111111"))
		})

		ginkgo.It("never reads EXITED when the registry cannot be read", func() {
			// `known=false` is "could not tell" and must never be read as death.
			f := newClassifyFixture()
			f.writeCadence("topic--a", 900, time.Minute)
			f.write("topic--a.session", "11111111-2222-4333-8444-555555555555\n", time.Minute)
			f.writeTranscript("11111111-2222-4333-8444-555555555555", 5*time.Hour)
			f.cfg.Registry = func(string) (bool, bool) { return false, false }

			state, _ := Classify(f.cfg, "topic--a")
			gomega.Expect(state).To(gomega.Equal(ManagerLivenessOK))
		})

		ginkgo.It("never reads EXITED for a STALE cadence", func() {
			// Every consumer acts on STALE/INVALID only, so claiming this population for
			// EXITED would drop the managers that need restarting out of both sets.
			f := newClassifyFixture()
			f.writeCadence("topic--a", 900, 10*time.Hour)
			f.write("topic--a.session", "11111111-2222-4333-8444-555555555555\n", 10*time.Hour)
			f.writeTranscript("11111111-2222-4333-8444-555555555555", 5*time.Hour)
			f.cfg.Registry = func(string) (bool, bool) { return false, true }

			state, _ := Classify(f.cfg, "topic--a")
			gomega.Expect(state).To(gomega.Equal(ManagerLivenessStale))
		})
	})
})
