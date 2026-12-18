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

var _ = ginkgo.Describe("sessioncensus: StartupKillReader reads only appended bytes", func() {
	var now time.Time

	ginkgo.BeforeEach(func() {
		now = time.Date(2026, 12, 10, 10, 0, 0, 0, time.Local)
	})

	ginkgo.It("counts the same as the full scan and reads only the appended bytes", func() {
		path := filepath.Join(ginkgo.GinkgoT().TempDir(), "wrapper.log")
		first := writeStartupKillLines(path, 200, 10)
		expectedFirst := first

		reader := &StartupKillReader{Path: path}
		count := reader.Count(now)
		gomega.Expect(count).NotTo(gomega.BeNil())
		gomega.Expect(*count).To(gomega.Equal(expectedFirst))
		gomega.Expect(*count).To(gomega.Equal(*StartupKills(path, now)))
		readFirst := reader.readBytes

		// Append 20 lines, two of them markers, and count again.
		appended := writeStartupKillAppend(path, 20, 10)
		count = reader.Count(now)
		gomega.Expect(count).NotTo(gomega.BeNil())
		gomega.Expect(*count).To(gomega.Equal(expectedFirst + 2))
		gomega.Expect(*count).To(gomega.Equal(*StartupKills(path, now)))
		gomega.Expect(reader.readBytes-readFirst).To(gomega.Equal(int64(appended)),
			"the second tick must read only the appended bytes, not the whole log")
	})

	ginkgo.It("restarts the count when the log is truncated or replaced", func() {
		path := filepath.Join(ginkgo.GinkgoT().TempDir(), "wrapper.log")
		writeStartupKillLines(path, 100, 20)

		reader := &StartupKillReader{Path: path}
		gomega.Expect(*reader.Count(now)).To(gomega.Equal(5))

		// Same path, smaller file: the size is below the offset, so the count
		// restarts from the beginning.
		gomega.Expect(os.WriteFile(path, []byte(
			`2026/12/10 09:00:00 spawn rested in "starting"`+"\n"), 0o600)).To(gomega.Succeed())
		gomega.Expect(*reader.Count(now)).To(gomega.Equal(1))

		// A replacement file (new inode) restarts the count even when it is larger.
		replacement := filepath.Join(ginkgo.GinkgoT().TempDir(), "replacement.log")
		writeStartupKillLines(replacement, 300, 50)
		gomega.Expect(os.Rename(replacement, path)).To(gomega.Succeed())
		gomega.Expect(*reader.Count(now)).To(gomega.Equal(6))
	})

	ginkgo.It("restarts the count at a new local day without re-reading the file", func() {
		path := filepath.Join(ginkgo.GinkgoT().TempDir(), "wrapper.log")
		writeStartupKillLines(path, 100, 20)

		reader := &StartupKillReader{Path: path}
		gomega.Expect(*reader.Count(now)).To(gomega.Equal(5))
		readBefore := reader.readBytes

		// A marker stamped after the next midnight arrives.
		nextDay := now.AddDate(0, 0, 1)
		appended := `2026/12/11 00:00:01 spawn rested in "starting"` + "\n"
		file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		_, err = file.WriteString(appended)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(file.Close()).To(gomega.Succeed())

		gomega.Expect(*reader.Count(nextDay)).To(gomega.Equal(1))
		gomega.Expect(reader.readBytes - readBefore).To(gomega.Equal(int64(len(appended))))
	})

	ginkgo.It("does not count a trailing partial line until it is complete", func() {
		path := filepath.Join(ginkgo.GinkgoT().TempDir(), "wrapper.log")
		line := `2026/12/10 09:00:00 spawn rested in "starting"`
		gomega.Expect(os.WriteFile(path, []byte(line), 0o600)).To(gomega.Succeed())

		reader := &StartupKillReader{Path: path}
		gomega.Expect(*reader.Count(now)).To(gomega.Equal(0))

		file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		_, err = file.WriteString("\n")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(file.Close()).To(gomega.Succeed())

		gomega.Expect(*reader.Count(now)).To(gomega.Equal(1))
	})

	ginkgo.It("returns nil when the log cannot be read, never zero", func() {
		missing := filepath.Join(ginkgo.GinkgoT().TempDir(), "absent.log")
		reader := &StartupKillReader{Path: missing}
		gomega.Expect(reader.Count(now)).To(gomega.BeNil())
	})
})

// writeStartupKillLines writes lines lines to path, one in markerEvery being a
// startup-kill marker, and returns the marker count.
func writeStartupKillLines(path string, lines, markerEvery int) int {
	body := make([]string, 0, lines)
	markers := 0
	for i := 0; i < lines; i++ {
		if markerEvery > 0 && i%markerEvery == 0 {
			body = append(body, `2026/12/10 09:00:00 spawn rested in "starting"`)
			markers++
			continue
		}
		body = append(body, fmt.Sprintf("2026/12/10 09:00:00 ordinary line %06d", i))
	}
	gomega.Expect(os.WriteFile(path, []byte(strings.Join(body, "\n")+"\n"), 0o600)).
		To(gomega.Succeed())
	return markers
}

// writeStartupKillAppend appends lines lines to path, one in markerEvery being
// a startup-kill marker, and returns the number of bytes appended.
func writeStartupKillAppend(path string, lines, markerEvery int) int {
	body := make([]string, 0, lines)
	for i := 0; i < lines; i++ {
		if markerEvery > 0 && i%markerEvery == 0 {
			body = append(body, `2026/12/10 09:30:00 spawn rested in "starting"`)
			continue
		}
		body = append(body, fmt.Sprintf("2026/12/10 09:30:00 ordinary appended line %06d", i))
	}
	appended := strings.Join(body, "\n") + "\n"
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	_, err = file.WriteString(appended)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(file.Close()).To(gomega.Succeed())
	return len(appended)
}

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
