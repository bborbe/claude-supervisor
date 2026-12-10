// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	// fixtureBytes is the size of the generated log. It is deliberately far
	// larger than the allocation bound the test asserts, so a whole-file read
	// cannot slip under it.
	fixtureBytes = 100 << 20
	// fixtureLineWidth is every line's exact length including its newline, so
	// the expected marker count is arithmetic rather than a re-scan.
	fixtureLineWidth = 64
	// fixtureMarkerEveryN makes one line in N a startup-kill marker.
	fixtureMarkerEveryN = 1000
	// allocationBound is the ceiling on TotalAlloc growth across one call. It is
	// 8 MB against a 100 MB fixture: the whole-file reader cannot pass it.
	allocationBound = 8 << 20
)

var _ = ginkgo.Describe("sessioncensus: StartupKills streams the log", func() {
	var now time.Time

	ginkgo.BeforeEach(func() {
		now = time.Date(2026, 12, 10, 10, 0, 0, 0, time.Local)
	})

	ginkgo.It("counts a 100 MB log identically to the read-all implementation", func() {
		path := filepath.Join(ginkgo.GinkgoT().TempDir(), "wrapper.log")
		expected := writeStartupKillFixture(path)

		count := StartupKills(path, now)

		gomega.Expect(count).NotTo(gomega.BeNil())
		gomega.Expect(*count).To(gomega.Equal(expected))
		gomega.Expect(*startupKillsOld(path, now)).To(gomega.Equal(expected))
	})

	ginkgo.It("allocates under the bound on the same fixture", func() {
		path := filepath.Join(ginkgo.GinkgoT().TempDir(), "wrapper.log")
		writeStartupKillFixture(path)

		streamed := totalAllocDuring(func() { StartupKills(path, now) })
		readAll := totalAllocDuring(func() { startupKillsOld(path, now) })

		gomega.Expect(streamed).To(
			gomega.BeNumerically("<", allocationBound),
			"streaming must not hold the file",
		)
		// The negative proof: the bound is not satisfiable by the old reader, so
		// a green first assertion is a real result rather than a loose ceiling.
		gomega.Expect(readAll).To(
			gomega.BeNumerically(">", allocationBound),
			"the old reader must exceed the bound, or the bound proves nothing",
		)
	})
})

var _ = ginkgo.Describe("sessioncensus: StartupKills edge cases", func() {
	var now time.Time

	ginkgo.BeforeEach(func() {
		now = time.Date(2026, 12, 10, 10, 0, 0, 0, time.Local)
	})

	writeLog := func(body string) string {
		path := filepath.Join(ginkgo.GinkgoT().TempDir(), "wrapper.log")
		gomega.Expect(os.WriteFile(path, []byte(body), 0o600)).To(gomega.Succeed())
		return path
	}

	ginkgo.It("returns nil for a missing file, never zero", func() {
		missing := filepath.Join(ginkgo.GinkgoT().TempDir(), "absent.log")
		gomega.Expect(StartupKills(missing, now)).To(gomega.BeNil())
	})

	ginkgo.It("returns nil when the path cannot be read", func() {
		// A directory opens but cannot be read, so this exercises a read error
		// after a successful open: nil, never a partial count.
		gomega.Expect(StartupKills(ginkgo.GinkgoT().TempDir(), now)).To(gomega.BeNil())
	})

	ginkgo.It("does not count a line without the marker", func() {
		path := writeLog("2026/12/10 09:00:00 ordinary wrapper line\n")
		gomega.Expect(*StartupKills(path, now)).To(gomega.Equal(0))
	})

	ginkgo.It("does not count a stamp before local midnight", func() {
		path := writeLog(`2026/12/09 23:59:59 spawn rested in "starting"` + "\n")
		gomega.Expect(*StartupKills(path, now)).To(gomega.Equal(0))
	})

	ginkgo.It("skips a marker line shorter than the stamp instead of panicking", func() {
		path := writeLog(`rested in "starting"` + "\n")
		gomega.Expect(*StartupKills(path, now)).To(gomega.Equal(0))
	})

	ginkgo.It("counts a final line with no trailing newline", func() {
		path := writeLog(`2026/12/10 09:00:00 spawn rested in "starting"`)
		gomega.Expect(*StartupKills(path, now)).To(gomega.Equal(1))
	})

	ginkgo.It("counts a marker line longer than the read buffer", func() {
		padding := strings.Repeat("x", 1<<20)
		body := `2026/12/10 09:00:00 spawn rested in "starting" ` + padding + "\n"
		path := writeLog(body)
		gomega.Expect(*StartupKills(path, now)).To(gomega.Equal(1))
	})
})

// writeStartupKillFixture writes a deterministic log of fixtureBytes and
// returns the number of marker lines it placed, all stamped after midnight.
func writeStartupKillFixture(path string) int {
	file, err := os.Create(path)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	defer file.Close()

	writer := bufio.NewWriterSize(file, 1<<20)
	markers := 0
	lines := fixtureBytes / fixtureLineWidth
	for i := 0; i < lines; i++ {
		body := fmt.Sprintf("2026/12/10 09:00:00 ordinary line %010d", i)
		if i%fixtureMarkerEveryN == 0 {
			body = `2026/12/10 09:00:00 spawn rested in "starting"`
			markers++
		}
		_, err := writer.WriteString(padToWidth(body, fixtureLineWidth-1) + "\n")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
	}
	gomega.Expect(writer.Flush()).To(gomega.Succeed())
	return markers
}

// padToWidth right-pads body with spaces to width, leaving it untouched when it
// is already at least that long.
func padToWidth(body string, width int) string {
	if len(body) >= width {
		return body
	}
	return body + strings.Repeat(" ", width-len(body))
}

// totalAllocDuring reports the bytes allocated while fn runs. TotalAlloc is
// monotonic, so the delta is unaffected by the collector freeing anything.
func totalAllocDuring(fn func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	fn()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// startupKillsOld is the read-all implementation this change replaces, kept so
// the allocation bound has a negative proof rather than only a passing test.
func startupKillsOld(path string, now time.Time) *int {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	count := 0
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.Contains(line, startupKillMarker) {
			continue
		}
		if len(line) < len(wrapperStampLayout) {
			continue
		}
		stamp, err := time.ParseInLocation(
			wrapperStampLayout,
			line[:len(wrapperStampLayout)],
			now.Location(),
		)
		if err != nil {
			continue
		}
		if !stamp.Before(midnight) {
			count++
		}
	}
	return &count
}
