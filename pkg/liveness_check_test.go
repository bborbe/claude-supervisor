// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// checkFixture is a state directory plus a fixed clock.
type checkFixture struct {
	stateDir string
	now      time.Time
	cfg      CheckConfig
}

func newCheckFixture() *checkFixture {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	f := &checkFixture{stateDir: ginkgo.GinkgoT().TempDir(), now: now}
	f.cfg = CheckConfig{
		StateDir:         f.stateDir,
		GateLoopStateDir: ginkgo.GinkgoT().TempDir(),
		ProjectsDir:      ginkgo.GinkgoT().TempDir(),
		Now:              now,
	}
	return f
}

// write places a file in the state directory with its mtime `age` before now.
func (f *checkFixture) write(name, content string, age time.Duration) {
	path := filepath.Join(f.stateDir, name)
	gomega.Expect(os.WriteFile(path, []byte(content), 0o644)).To(gomega.Succeed())
	mtime := f.now.Add(-age)
	gomega.Expect(os.Chtimes(path, mtime, mtime)).To(gomega.Succeed())
}

var _ = ginkgo.Describe("check", func() {
	ginkgo.Describe("a lapse", func() {
		ginkgo.It("emits once and exits 10", func() {
			f := newCheckFixture()
			f.write("goal--a.cadence", "900\n", 10*time.Hour)

			result, err := Check(f.cfg)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(result.ExitCode).To(gomega.Equal(CheckExitStale))
			gomega.Expect(result.Lines).To(gomega.HaveLen(1))
			gomega.Expect(result.Lines[0]).To(gomega.HavePrefix(
				"STALE goal--a age=36000s limit=1080s period=900s(reported) work=none crossing="))
			gomega.Expect(result.Lines[0]).NotTo(gomega.ContainSubstring("retry=1"),
				"the first emission of a crossing is the firing, not a retry")
		})

		ginkgo.It("re-emits with a TRAILING retry=1 on the next poll", func() {
			// ⚠️ The retry IS the delivery: a failed send is never consumed, so the lapse
			// is re-emitted every poll until `--delivered` acks it. Measured 2026-11-07,
			// 43 failed sends sat unretried because the old tick marked the lapse
			// reported at DETECTION time.
			f := newCheckFixture()
			f.write("goal--a.cadence", "900\n", 10*time.Hour)

			_, err := Check(f.cfg)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			second, err := Check(f.cfg)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(second.Lines).To(gomega.HaveLen(1))
			gomega.Expect(second.Lines[0]).To(gomega.HaveSuffix(" retry=1"))
			// ⚠️ Trailing, never a prefix: the consumer matches the kind in field 1.
			gomega.Expect(strings.Fields(second.Lines[0])[0]).To(gomega.Equal("STALE"))
		})

		ginkgo.It("keeps the CROSSING time across a retry, not the poll time", func() {
			// A poll timestamp would differ between the failed attempt and the retry, so
			// the same lapse would look like two.
			f := newCheckFixture()
			f.write("goal--a.cadence", "900\n", 10*time.Hour)

			first, err := Check(f.cfg)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			f.cfg.Now = f.now.Add(5 * time.Minute)
			second, err := Check(f.cfg)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			gomega.Expect(crossingOf2(second.Lines[0])).To(gomega.Equal(crossingOf2(first.Lines[0])))
		})

		ginkgo.It("supersedes a pending entry older than the subject's last re-arm", func() {
			// Without this, a subject that armed while its report was owed keeps
			// re-announcing the old crossing.
			f := newCheckFixture()
			f.write("goal--a.cadence", "900\n", 10*time.Hour)
			stale := f.now.Add(-30 * time.Hour)
			f.write("liveness-pending.json", fmt.Sprintf(
				`{"goal--a": {"detected_at": %d, "detail": "old", "attempts": 3, "last_error": null, "emits": 4}}`+"\n",
				stale.Unix()), 0)

			result, err := Check(f.cfg)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(result.Lines).To(gomega.HaveLen(1))
			gomega.Expect(result.Lines[0]).NotTo(gomega.ContainSubstring("retry=1"),
				"the superseded crossing is replaced by a fresh one, not retried")
			gomega.Expect(result.Lines[0]).NotTo(gomega.ContainSubstring("detail=old"))
		})
	})

	ginkgo.Describe("recovery", func() {
		ginkgo.It("prints RECOVERED and clears the reported set when the subject is healthy", func() {
			f := newCheckFixture()
			f.write("goal--a.cadence", "900\n", time.Minute)
			f.write("liveness-notified.json", fmt.Sprintf(`{"goal--a": %d}`+"\n",
				f.now.Add(-time.Hour).Unix()), 0)

			result, err := Check(f.cfg)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(result.ExitCode).To(gomega.Equal(0))
			gomega.Expect(result.Lines).To(gomega.HaveLen(1))
			gomega.Expect(result.Lines[0]).To(gomega.HavePrefix("RECOVERED goal--a OK age=60s"))

			notified, err := readNotifiedLedger(f.stateDir)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(notified).NotTo(gomega.HaveKey("goal--a"))
		})

		ginkgo.It("names an undelivered lapse RECOVERED-PENDING rather than STALE", func() {
			// The manager came back before anyone was told: the lapse still happened and
			// the operator is still owed the report, but saying STALE would be a lie.
			f := newCheckFixture()
			f.write("goal--a.cadence", "900\n", time.Minute)
			f.write("liveness-pending.json", fmt.Sprintf(
				`{"goal--a": {"detected_at": %d, "detail": "d", "attempts": 1, "last_error": null, "emits": 1}}`+"\n",
				f.now.Add(-time.Hour).Unix()), 0)

			result, err := Check(f.cfg)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(result.Lines).To(gomega.HaveLen(1))
			gomega.Expect(result.Lines[0]).To(gomega.HavePrefix("RECOVERED-PENDING goal--a "))
			gomega.Expect(result.ExitCode).To(gomega.Equal(CheckExitStale))
		})
	})

	ginkgo.Describe("a stand-down", func() {
		ginkgo.It("stays quiet inside its own two-period grace", func() {
			// Reporting at once would fire on every ordinary stand-down.
			f := newCheckFixture()
			f.write("goal--a.cadence", "900\n", time.Minute)
			f.write("goal--a.stopped", "2026-12-09T11:50:00Z\n", 10*time.Minute)

			result, err := Check(f.cfg)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(result.ExitCode).To(gomega.Equal(0))
			gomega.Expect(result.Lines).To(gomega.BeEmpty())
		})

		ginkgo.It("reports past two of its own periods, carrying age and threshold", func() {
			f := newCheckFixture()
			f.write("goal--a.cadence", "900\n", time.Hour)
			f.write("goal--a.stopped", "2026-12-09T10:00:00Z\n", 2*time.Hour)

			result, err := Check(f.cfg)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(result.Lines).To(gomega.HaveLen(1))
			gomega.Expect(result.Lines[0]).To(gomega.HavePrefix(
				"STOPPED goal--a marker present age=7200s threshold=1800s crossing="))
			gomega.Expect(result.ExitCode).To(gomega.Equal(CheckExitStale))
		})

		ginkgo.It("drops a withdrawn stand-down without calling it a recovered lapse", func() {
			f := newCheckFixture()
			f.write("goal--a.cadence", "900\n", time.Minute)
			f.write("liveness-pending.json", fmt.Sprintf(
				`{"goal--a": {"detected_at": %d, "detail": "d", "attempts": 0, "last_error": null, "emits": 0, "kind": "stopped"}}`+"\n",
				f.now.Add(-time.Hour).Unix()), 0)

			result, err := Check(f.cfg)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(result.Lines).To(gomega.BeEmpty(),
				"a deliberate stop that ends is not a lapse anyone recovered from")

			pending, err := readPendingLedger(f.stateDir)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(pending).NotTo(gomega.HaveKey("goal--a"))
		})
	})

	ginkgo.Describe("a legacy record", func() {
		ginkgo.It("is skipped once its prefixed twin exists", func() {
			// Without this, every manager that migrated leaves its old flat record behind
			// and --check reports it STALE forever while the manager is healthy.
			f := newCheckFixture()
			f.write("goal--a.cadence", "900\n", time.Minute)
			f.write("a.cadence", "900\n", 10*time.Hour)

			result, err := Check(f.cfg)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(result.Lines).To(gomega.BeEmpty())
			gomega.Expect(result.ExitCode).To(gomega.Equal(0))
		})
	})
})

// crossingOf2 extracts the `crossing=` token from an emitted line.
func crossingOf2(line string) string {
	for _, field := range strings.Fields(line) {
		if strings.HasPrefix(field, "crossing=") {
			return field
		}
	}
	return ""
}
