// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package declaredwait_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/declaredwait"
)

func TestDeclaredWait(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Declared Wait Suite")
}

// stopRecord is one `Stop` event line as the hook writes it.
func stopRecord(ts float64, detail string) string {
	encoded, err := json.Marshal(map[string]any{
		"event":  "Stop",
		"ts":     ts,
		"detail": detail,
	})
	gomega.Expect(err).To(gomega.BeNil())
	return string(encoded)
}

// writeLog writes one session's event log.
func writeLog(dir, sid string, lines ...string) {
	gomega.Expect(os.MkdirAll(dir, 0o750)).To(gomega.Succeed())
	body := ""
	for _, line := range lines {
		body += line + "\n"
	}
	gomega.Expect(os.WriteFile(filepath.Join(dir, sid+".events.jsonl"), []byte(body), 0o600)).To(gomega.Succeed())
}

var _ = ginkgo.Describe("WaitRecord", func() {
	var (
		dir string
		now time.Time
	)

	ginkgo.BeforeEach(func() {
		dir = ginkgo.GinkgoT().TempDir()
		now = time.Date(2026, time.December, 10, 19, 0, 0, 0, time.UTC)
	})

	config := func() declaredwait.Config {
		return declaredwait.Config{StateDir: dir, MaxAge: time.Hour, Now: now}
	}

	ginkgo.It("declares a wait from the newest Stop record", func() {
		writeLog(dir, "aaaa1111", stopRecord(float64(now.Unix())-60, "🟡 WAITING\n⏰ Ends: the pod exits"))

		record, ok := declaredwait.WaitRecord(config(), "aaaa1111")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(record.Verdict).To(gomega.Equal(declaredwait.VerdictDeclared))
		gomega.Expect(record.Ends).To(gomega.Equal("the pod exits"))
		gomega.Expect(record.Mechanism).To(gomega.Equal(declaredwait.MechanismExternal))
	})

	ginkgo.It("lets a newer Stop without the marker retire the wait", func() {
		writeLog(dir, "bbbb2222",
			stopRecord(float64(now.Unix())-600, "🟡 WAITING\n⏰ Ends: the pod exits"),
			stopRecord(float64(now.Unix())-60, "⚪ DONE"),
		)

		_, ok := declaredwait.WaitRecord(config(), "bbbb2222")
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("expires a stale declaration that names no future clock", func() {
		writeLog(dir, "cccc3333", stopRecord(float64(now.Unix())-7200, "⏰ Ends: the build finishes"))

		record, ok := declaredwait.WaitRecord(config(), "cccc3333")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(record.Verdict).To(gomega.Equal(declaredwait.VerdictExpired))
	})

	ginkgo.It("keeps a stale declaration alive while it names a future clock", func() {
		writeLog(dir, "dddd4444", stopRecord(float64(now.Unix())-7200, "⏰ Ends: 2027-01-01"))

		record, ok := declaredwait.WaitRecord(config(), "dddd4444")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(record.Verdict).To(gomega.Equal(declaredwait.VerdictDeclared))
	})

	ginkgo.It("keeps a stale declaration alive when its clock carries a numeric offset", func() {
		// The Python's own test pins this shape as `declared`: an offset datetime names a
		// real future clock, so it must not expire.
		writeLog(dir, "llll2222", stopRecord(float64(now.Unix())-7200, "⏰ Ends: 2027-01-01T10:00+02:00"))

		record, ok := declaredwait.WaitRecord(config(), "llll2222")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(record.Verdict).To(gomega.Equal(declaredwait.VerdictDeclared))
	})

	ginkgo.It("keeps a stale declaration alive when its clock is a UTC Z datetime", func() {
		writeLog(dir, "mmmm3333", stopRecord(float64(now.Unix())-7200, "⏰ Ends: 2027-01-01T10:00Z"))

		record, ok := declaredwait.WaitRecord(config(), "mmmm3333")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(record.Verdict).To(gomega.Equal(declaredwait.VerdictDeclared))
	})

	ginkgo.It("keeps a stale card wait alive because its clock is a re-check time", func() {
		writeLog(dir, "eeee5555", stopRecord(float64(now.Unix())-7200, "⏰ Ends: card 3f2a9c1d answered"))

		record, ok := declaredwait.WaitRecord(config(), "eeee5555")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(record.Verdict).To(gomega.Equal(declaredwait.VerdictDeclared))
	})

	ginkgo.It("does not exempt an all-digit handle, which is a count not a card id", func() {
		writeLog(dir, "ffff6666", stopRecord(float64(now.Unix())-7200, "⏰ Ends: card 12345678 answered"))

		record, ok := declaredwait.WaitRecord(config(), "ffff6666")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(record.Verdict).To(gomega.Equal(declaredwait.VerdictExpired))
	})

	ginkgo.It("names a session-bound mechanism for a background task", func() {
		writeLog(dir, "gggg7777", stopRecord(float64(now.Unix())-60, "⏰ Ends: Monitor on the build log"))

		record, ok := declaredwait.WaitRecord(config(), "gggg7777")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(record.Mechanism).To(gomega.Equal(declaredwait.MechanismSessionBound))
	})

	ginkgo.It("does not treat a short commit SHA as a background task id", func() {
		writeLog(dir, "hhhh8888", stopRecord(float64(now.Unix())-60, "⏰ Ends: merge b1a2c3d4 lands"))

		record, ok := declaredwait.WaitRecord(config(), "hhhh8888")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(record.Mechanism).To(gomega.Equal(declaredwait.MechanismExternal))
	})

	ginkgo.It("reports TS as the start of the trailing run naming one observable", func() {
		// Three renders of one wait: the clock token changes, the observable does not.
		writeLog(dir, "iiii9999",
			stopRecord(float64(now.Unix())-3600, "⏰ Ends: the pod exits by 19:05"),
			stopRecord(float64(now.Unix())-1800, "⏰ Ends: the pod exits by 19:10"),
			stopRecord(float64(now.Unix())-60, "⏰ Ends: the pod exits by 19:15"),
		)

		record, ok := declaredwait.WaitRecord(config(), "iiii9999")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(record.TS).NotTo(gomega.BeNil())
		gomega.Expect(*record.TS).To(gomega.Equal(float64(now.Unix() - 3600)))
		gomega.Expect(*record.LastTS).To(gomega.Equal(float64(now.Unix() - 60)))
	})

	ginkgo.It("distinguishes two waits that differ by a PR number", func() {
		writeLog(dir, "jjjj0000",
			stopRecord(float64(now.Unix())-3600, "⏰ Ends: PR #753 merges"),
			stopRecord(float64(now.Unix())-60, "⏰ Ends: PR #754 merges"),
		)

		record, ok := declaredwait.WaitRecord(config(), "jjjj0000")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(*record.TS).To(gomega.Equal(float64(now.Unix() - 60)))
	})

	ginkgo.It("answers false for a missing log", func() {
		_, ok := declaredwait.WaitRecord(config(), "absent")
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("answers false for a session id carrying a path separator", func() {
		_, ok := declaredwait.WaitRecord(config(), "../escape")
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("skips a torn line and keeps the valid Stop record", func() {
		writeLog(dir, "kkkk1111",
			stopRecord(float64(now.Unix())-60, "⏰ Ends: the pod exits"),
			`{"event":"Stop","ts":`,
		)

		record, ok := declaredwait.WaitRecord(config(), "kkkk1111")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(record.Ends).To(gomega.Equal("the pod exits"))
	})
})

var _ = ginkgo.Describe("DeclaredWaitIDs", func() {
	ginkgo.It("lists only the sessions whose newest Stop declares a live wait", func() {
		dir := ginkgo.GinkgoT().TempDir()
		now := time.Date(2026, time.December, 10, 19, 0, 0, 0, time.UTC)
		writeLog(dir, "aaaa1111", stopRecord(float64(now.Unix())-60, "⏰ Ends: the pod exits"))
		writeLog(dir, "bbbb2222", stopRecord(float64(now.Unix())-7200, "⏰ Ends: the build finishes"))
		writeLog(dir, "cccc3333", stopRecord(float64(now.Unix())-60, "⚪ DONE"))

		ids := declaredwait.DeclaredWaitIDs(declaredwait.Config{StateDir: dir, MaxAge: time.Hour, Now: now})
		gomega.Expect(ids).To(gomega.Equal([]string{"aaaa1111"}))
	})
})

var _ = ginkgo.Describe("EndsText", func() {
	ginkgo.It("returns the slot text and empty for a closer with no marker", func() {
		gomega.Expect(declaredwait.EndsText("⏰ Ends: the pod exits")).To(gomega.Equal("the pod exits"))
		gomega.Expect(declaredwait.EndsText("approve: start subtask 3")).To(gomega.BeEmpty())
	})

	ginkgo.It("treats a bare marker as no declaration", func() {
		gomega.Expect(declaredwait.HasEnds("⏰ Ends:   ")).To(gomega.BeFalse())
	})
})

// DeclarationVerdict pins the verdict/mechanism pair the two consumers branch on.
//
// It is named for the Python test class it replaces: `scripts/tests/test_declared_wait.py`
// `TestDeclarationVerdict`, which `scripts/tests/fleet-park-replay.py` cites as its
// coverage before that file is retired.
var _ = ginkgo.Describe("DeclarationVerdict", func() {
	now := time.Date(2026, time.December, 10, 19, 0, 0, 0, time.UTC)

	read := func(detail string, age time.Duration) declaredwait.Record {
		dir := ginkgo.GinkgoT().TempDir()
		writeLog(dir, "aaaa1111", stopRecord(float64(now.Unix()-int64(age.Seconds())), detail))
		record, ok := declaredwait.WaitRecord(declaredwait.Config{
			StateDir: dir, MaxAge: time.Hour, Now: now,
		}, "aaaa1111")
		gomega.Expect(ok).To(gomega.BeTrue())
		return record
	}

	ginkgo.It("declares a fresh wait and expires an old one with no future clock", func() {
		gomega.Expect(read("⏰ Ends: the pod exits", time.Minute).Verdict).
			To(gomega.Equal(declaredwait.VerdictDeclared))
		gomega.Expect(read("⏰ Ends: the vendor replies", 2*time.Hour).Verdict).
			To(gomega.Equal(declaredwait.VerdictExpired))
	})

	ginkgo.It("flags every session-bound mechanism and leaves an external one alone", func() {
		for _, detail := range []string{
			"⏰ Ends: (Monitor, id)",
			"⏰ Ends: (ScheduleWakeup, id)",
			"⏰ Ends: (CronCreate, id)",
			"⏰ Ends: (run_in_background shell)",
			"⏰ Ends: (harness task b1a2c3d4)",
		} {
			gomega.Expect(read(detail, time.Minute).Mechanism).
				To(gomega.Equal(declaredwait.MechanismSessionBound), detail)
		}
		gomega.Expect(read("⏰ Ends: the vendor replies", time.Minute).Mechanism).
			To(gomega.Equal(declaredwait.MechanismExternal))
	})

	ginkgo.It("lets a future clock hold an old declaration, a past one not", func() {
		gomega.Expect(read("⏰ Ends: the release on 2099-12-31", 2*time.Hour).Verdict).
			To(gomega.Equal(declaredwait.VerdictDeclared))
		gomega.Expect(read("⏰ Ends: the release on 2026-12-01", 2*time.Hour).Verdict).
			To(gomega.Equal(declaredwait.VerdictExpired))
	})

	ginkgo.It("holds a card wait whose clock is a re-check time, not a deadline", func() {
		gomega.Expect(read("⏰ Ends: card 3f2a1b9c answered 2026-12-01", 2*time.Hour).Verdict).
			To(gomega.Equal(declaredwait.VerdictDeclared))
	})

	ginkgo.It("suppresses only on a live declaration", func() {
		dir := ginkgo.GinkgoT().TempDir()
		writeLog(dir, "aaaa1111", stopRecord(float64(now.Unix())-7200, "⏰ Ends: the vendor replies"))
		cfg := declaredwait.Config{StateDir: dir, MaxAge: time.Hour, Now: now}
		gomega.Expect(declaredwait.DeclaredWait(cfg, "aaaa1111")).To(gomega.BeFalse())
		gomega.Expect(declaredwait.DeclaredWaitIDs(cfg)).To(gomega.BeEmpty())
	})
})

// TwoClocks pins `ts` (when the CURRENT wait began) against `last_ts` (the newest
// render), which the 24 h escalation and the 1 h re-check read respectively.
//
// It is named for the Python test class it replaces: `TestTwoClocks`.
var _ = ginkgo.Describe("TwoClocks", func() {
	now := time.Date(2026, time.December, 10, 19, 0, 0, 0, time.UTC)

	record := func(lines ...string) declaredwait.Record {
		dir := ginkgo.GinkgoT().TempDir()
		writeLog(dir, "aaaa1111", lines...)
		out, ok := declaredwait.WaitRecord(declaredwait.Config{
			StateDir: dir, MaxAge: time.Hour, Now: now,
		}, "aaaa1111")
		gomega.Expect(ok).To(gomega.BeTrue())
		return out
	}

	ginkgo.It("keeps the start clock across a re-render that only moves the ETA", func() {
		got := record(
			stopRecord(float64(now.Unix())-7200, "⏰ Ends: the build finishes by 20:00"),
			stopRecord(float64(now.Unix())-60, "⏰ Ends: the build finishes by 21:00"),
		)
		gomega.Expect(got.TS).ToNot(gomega.BeNil())
		gomega.Expect(*got.TS).To(gomega.Equal(float64(now.Unix() - 7200)))
		gomega.Expect(*got.LastTS).To(gomega.Equal(float64(now.Unix() - 60)))
	})

	ginkgo.It("starts a new wait when the observable changes", func() {
		got := record(
			stopRecord(float64(now.Unix())-7200, "⏰ Ends: the build finishes"),
			stopRecord(float64(now.Unix())-60, "⏰ Ends: the vendor replies"),
		)
		gomega.Expect(*got.TS).To(gomega.Equal(float64(now.Unix() - 60)))
	})

	ginkgo.It("falls back to the newest render when the start ts is unreadable", func() {
		got := record(
			`{"event":"Stop","ts":"not-a-number","detail":"⏰ Ends: the build finishes"}`,
			stopRecord(float64(now.Unix())-60, "⏰ Ends: the build finishes"),
		)
		gomega.Expect(*got.TS).To(gomega.Equal(float64(now.Unix() - 60)))
	})
})
