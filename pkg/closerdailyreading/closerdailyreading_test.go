// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package closerdailyreading_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/closerdailyreading"
	"github.com/bborbe/claude-supervisor/pkg/closergatelint"
)

const day = "2026-11-24"

func TestCloserDailyReading(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Closer Daily Reading Suite")
}

// text returns a pointer to a string, for the optional record fields.
func text(value string) *string { return &value }

// run invokes the reading with a fixed, empty environment.
func run(argv ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := closerdailyreading.Run(argv, &out, &errOut, func(string) string { return "" })
	return code, out.String(), errOut.String()
}

// writeRoot writes one `<session>.jsonl` per entry of `records` and returns the dir.
func writeRoot(dir string, records map[string][]map[string]any) string {
	for name, rows := range records {
		var buffer strings.Builder
		for _, row := range rows {
			encoded, err := json.Marshal(row)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			buffer.Write(encoded)
			buffer.WriteString("\n")
		}
		path := filepath.Join(dir, name+".jsonl")
		gomega.Expect(os.WriteFile(path, []byte(buffer.String()), 0o600)).To(gomega.Succeed())
	}
	return dir
}

// row builds one closer-gate-lint record.
func row(sessionID any, closer any, ends any, class any) map[string]any {
	return map[string]any{
		"ts": "2026-11-24T12:00:00+00:00", "session_id": sessionID,
		"decision": "block", "reason": "session-bound-ends",
		"closer": closer, "ends": ends, "class": class, "phrase": nil,
	}
}

var _ = ginkgo.Describe("Read", func() {
	ginkgo.It("counts a not-a-gate line and drops a null closer", func() {
		// `not-a-gate` means "a closer line, but not an ask" — the session-bound check
		// already ran on it, so it belongs in the population. `no-closer` is the only
		// reason with a null `closer`, and it is the one that drops out.
		records := []closerdailyreading.Record{
			{SessionID: text("a"), Closer: text("👤 You: nothing")},
			{SessionID: text("b")},
			{SessionID: text("c"), Closer: text("👤 You: approve: x")},
		}
		closers, bound, sessions := closerdailyreading.Read(records, nil)
		gomega.Expect(closers).To(gomega.Equal(2))
		gomega.Expect(bound).To(gomega.Equal(0))
		gomega.Expect(sessions).To(gomega.Equal(2))
	})

	ginkgo.It("counts session-bound sessions, not records", func() {
		records := []closerdailyreading.Record{
			{SessionID: text("a"), Closer: text("x"), Class: text("monitor")},
			{SessionID: text("a"), Closer: text("x"), Class: text("monitor")},
			{SessionID: text("a"), Closer: text("x"), Class: text("monitor")},
			{SessionID: text("b"), Closer: text("x"), Class: text("cron-create")},
			{SessionID: text("c"), Closer: text("y")},
		}
		closers, bound, sessions := closerdailyreading.Read(records, nil)
		gomega.Expect(closers).To(gomega.Equal(5))
		gomega.Expect(bound).To(gomega.Equal(2))
		gomega.Expect(sessions).To(gomega.Equal(3))
	})

	ginkgo.It("counts an id-less class as one shared unknown session", func() {
		records := []closerdailyreading.Record{
			{Closer: text("x"), Class: text("monitor")},
			{Closer: text("y"), Class: text("cron-create")},
		}
		_, bound, sessions := closerdailyreading.Read(records, nil)
		gomega.Expect(bound).To(gomega.Equal(1))
		gomega.Expect(sessions).To(gomega.Equal(0))
	})

	ginkgo.It("re-derives the class from `ends` and ignores a stale stored class", func() {
		// The stored `class` says monitor; the awaited thing is an external git tag the
		// Monitor only watches, which SC4 permits.
		records := []closerdailyreading.Record{{
			SessionID: text("s"),
			Closer:    text("👤 You: nothing"),
			Class:     text("monitor"),
			Ends: text("⏰ Ends: tag on `bborbe/x` containing `d0849b7a`, " +
				"observed by Monitor `bkrc2l2og`"),
		}}
		_, bound, _ := closerdailyreading.Read(records, closergatelint.SessionBoundClass)
		gomega.Expect(bound).To(gomega.Equal(0))
	})

	ginkgo.It("keeps a stored class when the record has no `ends`", func() {
		records := []closerdailyreading.Record{{
			SessionID: text("s"), Closer: text("x"), Class: text("monitor"),
		}}
		_, bound, _ := closerdailyreading.Read(records, closergatelint.SessionBoundClass)
		gomega.Expect(bound).To(gomega.Equal(1))
	})
})

var _ = ginkgo.Describe("Run", func() {
	ginkgo.It("prints one line and exits 0 on a clean day", func() {
		dir := writeRoot(ginkgo.GinkgoT().TempDir(), map[string][]map[string]any{
			"a": {row("a", "👤 You: approve: x", nil, nil)},
		})
		code, stdout, _ := run("--date", day, "--root", dir, "--census-sessions", "1")
		gomega.Expect(code).To(gomega.Equal(closerdailyreading.ExitClean))
		gomega.Expect(stdout).To(gomega.Equal(day + " closers=1 session-bound=0 sessions=1 coverage=1/1\n"))
	})

	ginkgo.It("exits 3 on an empty day", func() {
		code, stdout, stderr := run("--date", day, "--root", ginkgo.GinkgoT().TempDir(),
			"--census-sessions", "10")
		gomega.Expect(code).To(gomega.Equal(closerdailyreading.ExitEmpty))
		gomega.Expect(stdout).To(gomega.ContainSubstring("closers=0"))
		gomega.Expect(stderr).To(gomega.ContainSubstring("cannot certify a clean day"))
	})

	ginkgo.It("exits 4 with no denominator", func() {
		dir := writeRoot(ginkgo.GinkgoT().TempDir(), map[string][]map[string]any{
			"a": {row("a", "👤 You: approve: x", nil, nil)},
		})
		code, stdout, _ := run("--date", day, "--root", dir)
		gomega.Expect(code).To(gomega.Equal(closerdailyreading.ExitCoverage))
		gomega.Expect(stdout).To(gomega.ContainSubstring("coverage=1/unknown"))
	})

	ginkgo.DescribeTable("a zero or negative denominator cannot certify a day",
		func(census string) {
			dir := writeRoot(ginkgo.GinkgoT().TempDir(), map[string][]map[string]any{
				"a": {row("a", "👤 You: approve: x", nil, nil)},
			})
			code, _, stderr := run("--date", day, "--root", dir, "--census-sessions", census)
			gomega.Expect(code).To(gomega.Equal(closerdailyreading.ExitCoverage))
			gomega.Expect(stderr).To(gomega.ContainSubstring("not a population"))
		},
		ginkgo.Entry("zero", "0"),
		ginkgo.Entry("negative", "-5"),
	)

	ginkgo.It("passes coverage exactly at the floor", func() {
		records := make([]map[string]any, 0, 9)
		for index := 0; index < 9; index++ {
			records = append(records, row(fmt.Sprintf("s%d", index), "x", nil, nil))
		}
		dir := writeRoot(ginkgo.GinkgoT().TempDir(), map[string][]map[string]any{"a": records})
		code, _, _ := run("--date", day, "--root", dir, "--census-sessions", "10")
		gomega.Expect(code).To(gomega.Equal(closerdailyreading.ExitClean))
	})

	ginkgo.It("lets a session-bound observable outrank a thin population", func() {
		dir := writeRoot(ginkgo.GinkgoT().TempDir(), map[string][]map[string]any{
			"a": {row("a", "x", "⏰ Ends: Monitor bg reports it", nil)},
		})
		code, _, _ := run("--date", day, "--root", dir, "--census-sessions", "100")
		gomega.Expect(code).To(gomega.Equal(closerdailyreading.ExitSessionBound))
	})

	ginkgo.It("reports unreadable, unparsable and undated inputs rather than a clean day", func() {
		dir := ginkgo.GinkgoT().TempDir()
		content := "{not json\n" +
			`{"ts": "2026-11-24T12:00:00+00:00", "session_id": "a", "closer": "x"}` + "\n" +
			`{"ts": null, "session_id": "a", "closer": "x"}` + "\n"
		gomega.Expect(os.WriteFile(filepath.Join(dir, "a.jsonl"), []byte(content), 0o600)).
			To(gomega.Succeed())
		// A directory named like a record file: open() fails, and the read must say so.
		gomega.Expect(os.Mkdir(filepath.Join(dir, "b.jsonl"), 0o700)).To(gomega.Succeed())

		code, stdout, stderr := run("--date", day, "--root", dir, "--census-sessions", "1")
		gomega.Expect(code).To(gomega.Equal(closerdailyreading.ExitClean))
		gomega.Expect(stdout).To(gomega.ContainSubstring("closers=1"))
		gomega.Expect(stderr).To(gomega.ContainSubstring("1 unreadable"))
		gomega.Expect(stderr).To(gomega.ContainSubstring("1 unparsable"))
		gomega.Expect(stderr).To(gomega.ContainSubstring("1 undated"))
	})

	ginkgo.It("skips another day's records", func() {
		dir := writeRoot(ginkgo.GinkgoT().TempDir(), map[string][]map[string]any{
			"a": {row("a", "x", nil, nil)},
			"b": {{"ts": "2026-11-23T12:00:00+00:00", "session_id": "b", "closer": "x"}},
		})
		code, stdout, _ := run("--date", day, "--root", dir, "--census-sessions", "1")
		gomega.Expect(code).To(gomega.Equal(closerdailyreading.ExitClean))
		gomega.Expect(stdout).To(gomega.ContainSubstring("closers=1 "))
	})

	ginkgo.It("treats a usage error as 1, never as the session-bound code", func() {
		code, _, _ := run("--date", day, "--root", ginkgo.GinkgoT().TempDir(), "--no-such-flag")
		gomega.Expect(code).To(gomega.Equal(closerdailyreading.ExitUsage))
		gomega.Expect(code).NotTo(gomega.Equal(closerdailyreading.ExitSessionBound))
	})

	ginkgo.It("treats a missing root as a usage error", func() {
		code, _, stderr := run("--date", day, "--root", "/nonexistent/closer-state")
		gomega.Expect(code).To(gomega.Equal(closerdailyreading.ExitUsage))
		gomega.Expect(stderr).To(gomega.ContainSubstring("no such directory"))
	})

	ginkgo.It("treats a bad date as a usage error", func() {
		code, _, stderr := run("--date", "24.11.2026", "--root", ginkgo.GinkgoT().TempDir())
		gomega.Expect(code).To(gomega.Equal(closerdailyreading.ExitUsage))
		gomega.Expect(stderr).To(gomega.ContainSubstring("YYYY-MM-DD"))
	})

	ginkgo.It("honours the hook's own state-dir override", func() {
		dir := writeRoot(ginkgo.GinkgoT().TempDir(), map[string][]map[string]any{
			"a": {row("a", "x", nil, nil)},
		})
		var out, errOut bytes.Buffer
		code := closerdailyreading.Run(
			[]string{"--date", day, "--census-sessions", "1"}, &out, &errOut,
			func(name string) string {
				if name == closerdailyreading.DefaultRootEnv {
					return dir
				}
				return ""
			})
		gomega.Expect(code).To(gomega.Equal(closerdailyreading.ExitClean))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("closers=1"))
	})
})

var _ = ginkgo.Describe("CensusFromGoalPage", func() {
	writePage := func(content string) string {
		path := filepath.Join(ginkgo.GinkgoT().TempDir(), "goal.md")
		gomega.Expect(os.WriteFile(path, []byte(content), 0o600)).To(gomega.Succeed())
		return path
	}

	ginkgo.It("reads the sessions cell for the day", func() {
		path := writePage("| Date | census unkept | census double-kept | sessions | closer-lint |\n" +
			"|---|---|---|---|---|\n" +
			"| 2026-11-23 | 1 | 0 | 23 | exit 0 |\n" +
			"| " + day + " | 9 | 0 | 30 | vacuous |\n")
		gomega.Expect(closerdailyreading.CensusFromGoalPage(path, day)).To(gomega.Equal(intPtr(30)))
	})

	ginkgo.It("finds the column by header, not by position", func() {
		path := writePage("| Date | census unkept | sessions | note |\n|---|---|---|---|\n" +
			"| " + day + " | 9 | 44 | extra |\n")
		gomega.Expect(closerdailyreading.CensusFromGoalPage(path, day)).To(gomega.Equal(intPtr(44)))
	})

	ginkgo.DescribeTable("an absent day or a non-numeric cell yields nil",
		func(content string) {
			path := writePage("| Date | sessions |\n|---|---|\n" + content)
			gomega.Expect(closerdailyreading.CensusFromGoalPage(path, day)).To(gomega.BeNil())
		},
		ginkgo.Entry("another day only", "| 2026-11-23 | 23 |\n"),
		ginkgo.Entry("a non-numeric cell", "| "+day+" | not run |\n"),
	)
})

// TestSessionBoundCountIsDerivedFromTheConstructedRecords is SC1's held-out case:
// the expected count and exit code are computed from the record set this test builds
// at run time, so a fixture lookup table cannot satisfy it.
func TestSessionBoundCountIsDerivedFromTheConstructedRecords(t *testing.T) {
	for _, bound := range []int{0, 1, 2, 5} {
		bound := bound
		t.Run(fmt.Sprintf("bound=%d", bound), func(t *testing.T) {
			gomega.RegisterTestingT(t)
			total := bound + 3
			dir := t.TempDir()
			var buffer strings.Builder
			for index := 0; index < total; index++ {
				ends := fmt.Sprintf("⏰ Ends: tag v1.%d.0 on `bborbe/x`", index)
				if index < bound {
					ends = fmt.Sprintf("⏰ Ends: Monitor bg%05d reports the generator exited", index)
				}
				encoded, err := json.Marshal(row(fmt.Sprintf("s%d", index), "👤 You: nothing", ends, nil))
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				buffer.Write(encoded)
				buffer.WriteString("\n")
			}
			gomega.Expect(os.WriteFile(filepath.Join(dir, "a.jsonl"), []byte(buffer.String()), 0o600)).
				To(gomega.Succeed())

			var out, errOut bytes.Buffer
			code := closerdailyreading.Run(
				[]string{"--date", day, "--root", dir, "--census-sessions", fmt.Sprint(total)},
				&out, &errOut, func(string) string { return "" })

			want := fmt.Sprintf("%s closers=%d session-bound=%d sessions=%d coverage=%d/%d\n",
				day, total, bound, total, total, total)
			gomega.Expect(out.String()).To(gomega.Equal(want))
			if bound > 0 {
				gomega.Expect(code).To(gomega.Equal(closerdailyreading.ExitSessionBound))
				gomega.Expect(errOut.String()).To(gomega.ContainSubstring(
					fmt.Sprintf("%d session(s) ended on a session-bound observable", bound)))
			} else {
				gomega.Expect(code).To(gomega.Equal(closerdailyreading.ExitClean))
			}
		})
	}
}

// intPtr is the expected-value helper for the census pointer.
func intPtr(value int) *int { return &value }

// TestOversizedLineIsNotDropped pins the reader against a line larger than a
// `bufio.Scanner`'s cap: the scanner stops silently there and reports it only through
// `Err()`, so the records after it would vanish and the day would read thinner.
func TestOversizedLineIsNotDropped(t *testing.T) {
	gomega.RegisterTestingT(t)
	dir := t.TempDir()
	big := strings.Repeat("x", 17*1024*1024)
	content := `{"ts": "2026-11-24T12:00:00+00:00", "session_id": "a", "closer": "` + big + `"}` + "\n" +
		`{"ts": "2026-11-24T12:00:00+00:00", "session_id": "b", "closer": "x"}` + "\n"
	gomega.Expect(os.WriteFile(filepath.Join(dir, "a.jsonl"), []byte(content), 0o600)).To(gomega.Succeed())

	var out, errOut bytes.Buffer
	code := closerdailyreading.Run(
		[]string{"--date", day, "--root", dir, "--census-sessions", "2"},
		&out, &errOut, func(string) string { return "" })
	gomega.Expect(code).To(gomega.Equal(closerdailyreading.ExitClean))
	gomega.Expect(out.String()).To(gomega.Equal(day + " closers=2 session-bound=0 sessions=2 coverage=2/2\n"))
}
