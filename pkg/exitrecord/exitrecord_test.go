// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package exitrecord_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/exitrecord"
)

func TestExitRecord(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Exit Record Suite")
}

// aliveAll reports every pid alive.
func aliveAll(int) bool { return true }

// aliveNone reports every pid dead.
func aliveNone(int) bool { return false }

// line builds one tab-separated record line.
func line(fields ...string) string {
	return strings.Join(fields, "\t")
}

var _ = ginkgo.Describe("Normalize and ResolvePane", func() {
	ginkgo.It("strips the leading status glyph and casefolds", func() {
		gomega.Expect(exitrecord.Normalize("⚙ Fleet Manager")).To(gomega.Equal("fleet manager"))
		gomega.Expect(exitrecord.Normalize("✳  spaced   name")).To(gomega.Equal("spaced name"))
	})

	ginkgo.It("resolves an exact normalized title", func() {
		pane, ok := exitrecord.ResolvePane("⚙ Fleet Manager", map[string]string{"3": "Fleet Manager"})
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(pane).To(gomega.Equal("3"))
	})

	ginkgo.It("resolves a unique prefix above the floor", func() {
		long := strings.Repeat("a", exitrecord.PrefixFloor) + " tail"
		pane, ok := exitrecord.ResolvePane(strings.Repeat("a", exitrecord.PrefixFloor), map[string]string{"5": long})
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(pane).To(gomega.Equal("5"))
	})

	ginkgo.It("refuses a shared prefix shorter than the floor", func() {
		_, ok := exitrecord.ResolvePane("short", map[string]string{"5": "short tail"})
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("refuses an ambiguous match", func() {
		long := strings.Repeat("a", exitrecord.PrefixFloor)
		_, ok := exitrecord.ResolvePane(long, map[string]string{
			"5": long + " one",
			"6": long + " two",
		})
		gomega.Expect(ok).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("LastSeen", func() {
	ginkgo.It("prefers the newest heartbeat over the spawn line", func() {
		lines := []string{
			line("2026-12-10T10:00:00Z", "kind=spawn", "writer=trap", "pid=100", "session=-"),
			line("2026-12-10T10:00:30Z", "kind=heartbeat", "pid=100"),
		}
		seen := exitrecord.LastSeen(lines, aliveAll)
		gomega.Expect(seen).NotTo(gomega.BeNil())
		gomega.Expect(seen.UTC()).To(gomega.Equal(time.Date(2026, 12, 10, 10, 0, 30, 0, time.UTC)))
	})

	ginkgo.It("falls back to the spawn line when no heartbeat exists", func() {
		lines := []string{
			line("2026-12-10T10:00:00Z", "kind=spawn", "writer=trap", "pid=100"),
		}
		seen := exitrecord.LastSeen(lines, aliveAll)
		gomega.Expect(seen).NotTo(gomega.BeNil())
		gomega.Expect(seen.UTC()).To(gomega.Equal(time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)))
	})

	ginkgo.It("ignores a heartbeat older than the newest live spawn", func() {
		lines := []string{
			line("2026-12-10T09:00:00Z", "kind=heartbeat", "pid=100"),
			line("2026-12-10T10:00:00Z", "kind=spawn", "writer=trap", "pid=100"),
		}
		seen := exitrecord.LastSeen(lines, aliveAll)
		gomega.Expect(seen).NotTo(gomega.BeNil())
		gomega.Expect(seen.UTC()).To(gomega.Equal(time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)))
	})

	ginkgo.It("reports nothing when the spawn pid is dead and no heartbeat exists", func() {
		lines := []string{
			line("2026-12-10T10:00:00Z", "kind=spawn", "writer=trap", "pid=100"),
		}
		gomega.Expect(exitrecord.LastSeen(lines, aliveNone)).To(gomega.BeNil())
	})
})

var _ = ginkgo.Describe("LiveCoverage", func() {
	var now time.Time

	ginkgo.BeforeEach(func() {
		now = time.Date(2026, 12, 10, 19, 0, 0, 0, time.UTC)
	})

	ginkgo.It("reports a manager with a live spawn and a fresh heartbeat as recorded", func() {
		cfg := exitrecord.Config{
			Alive: aliveAll,
			StoreDir: writeStore(map[string][]string{
				"3": {
					line("2026-12-10T18:59:50Z", "kind=spawn", "writer=trap", "pid=100", "session=-"),
					line("2026-12-10T18:59:55Z", "kind=heartbeat", "pid=100"),
				},
			}),
		}
		result := exitrecord.LiveCoverage(cfg, map[string]string{"sid1": "Fleet Manager"}, map[string]string{"3": "Fleet Manager"}, true, now)
		gomega.Expect(result.Recorded).To(gomega.HaveLen(1))
		gomega.Expect(result.Unrecorded).To(gomega.BeEmpty())
	})

	ginkgo.It("reports a pane whose writer went silent as unrecorded", func() {
		cfg := exitrecord.Config{
			Alive: aliveAll,
			StoreDir: writeStore(map[string][]string{
				"3": {
					line("2026-12-10T18:50:00Z", "kind=spawn", "writer=trap", "pid=100"),
					line("2026-12-10T18:50:05Z", "kind=heartbeat", "pid=100"),
				},
			}),
		}
		result := exitrecord.LiveCoverage(cfg, map[string]string{"sid1": "Fleet Manager"}, map[string]string{"3": "Fleet Manager"}, true, now)
		gomega.Expect(result.Unrecorded).To(gomega.HaveLen(1))
		gomega.Expect(result.Unrecorded[0].Line).To(gomega.ContainSubstring("silent exit recorder"))
	})

	ginkgo.It("reports a pane with no live spawn line as unrecorded", func() {
		cfg := exitrecord.Config{Alive: aliveNone, StoreDir: writeStore(map[string][]string{"3": {}})}
		result := exitrecord.LiveCoverage(cfg, map[string]string{"sid1": "Fleet Manager"}, map[string]string{"3": "Fleet Manager"}, true, now)
		gomega.Expect(result.Unrecorded).To(gomega.HaveLen(1))
		gomega.Expect(result.Unrecorded[0].Line).To(gomega.ContainSubstring("without the exit recorder"))
	})

	ginkgo.It("falls back to the session id when the title join fails", func() {
		cfg := exitrecord.Config{
			Alive: aliveAll,
			StoreDir: writeStore(map[string][]string{
				"7": {
					line("2026-12-10T18:59:50Z", "kind=spawn", "writer=trap", "pid=100", "session=sid1"),
					line("2026-12-10T18:59:55Z", "kind=heartbeat", "pid=100"),
				},
			}),
		}
		result := exitrecord.LiveCoverage(cfg, map[string]string{"sid1": "Retitled Name"}, map[string]string{"9": "Something Else"}, true, now)
		gomega.Expect(result.Recorded).To(gomega.HaveLen(1))
		gomega.Expect(result.Recorded[0].Pane).To(gomega.Equal("7"))
	})

	ginkgo.It("reports every manager unknown when the pane listing could not be read", func() {
		result := exitrecord.LiveCoverage(exitrecord.Config{Alive: aliveAll}, map[string]string{"sid1": "A", "sid2": "B"}, nil, false, now)
		gomega.Expect(result.Unknown).To(gomega.HaveLen(2))
		gomega.Expect(result.Unrecorded).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("UnknownLine", func() {
	ginkgo.It("renders the count and falls back to the session id for an empty name", func() {
		text, ok := exitrecord.UnknownLine(exitrecord.Coverage{Unknown: []exitrecord.Row{
			{SessionID: "589ae29d8ae3", Name: ""},
			{SessionID: "other", Name: "Named"},
		}})
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(text).To(gomega.ContainSubstring("2 manager pane(s) unresolvable"))
		gomega.Expect(text).To(gomega.ContainSubstring("589ae29d"))
		gomega.Expect(text).To(gomega.ContainSubstring("Named"))
	})

	ginkgo.It("returns nothing when every pane resolved", func() {
		_, ok := exitrecord.UnknownLine(exitrecord.Coverage{})
		gomega.Expect(ok).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("KeeperHealth", func() {
	var dir string
	var now time.Time

	ginkgo.BeforeEach(func() {
		dir = ginkgo.GinkgoT().TempDir()
		now = time.Date(2026, 12, 10, 19, 0, 0, 0, time.UTC)
	})

	ginkgo.It("reports absent when the heartbeat was never written", func() {
		state, age := exitrecord.KeeperHealth(exitrecord.Config{StoreDir: dir}, now, "")
		gomega.Expect(state).To(gomega.Equal("absent"))
		gomega.Expect(age).To(gomega.BeNil())
	})

	ginkgo.It("reports ok inside the stale bound", func() {
		writeFile(filepath.Join(dir, "keeper-heartbeat"), strconv.FormatFloat(float64(now.Unix())-60, 'f', 0, 64))
		state, age := exitrecord.KeeperHealth(exitrecord.Config{StoreDir: dir}, now, "")
		gomega.Expect(state).To(gomega.Equal("ok"))
		gomega.Expect(*age).To(gomega.Equal(60))
	})

	ginkgo.It("reports stale past the bound", func() {
		writeFile(filepath.Join(dir, "keeper-heartbeat"), strconv.FormatFloat(float64(now.Unix())-360, 'f', 0, 64))
		state, age := exitrecord.KeeperHealth(exitrecord.Config{StoreDir: dir}, now, "")
		gomega.Expect(state).To(gomega.Equal("stale"))
		gomega.Expect(*age).To(gomega.Equal(360))
	})
})

var _ = ginkgo.Describe("Printable", func() {
	ginkgo.It("strips ANSI escapes and control characters", func() {
		gomega.Expect(exitrecord.Printable("\x1b[31mred\x1b[0m\x07")).To(gomega.Equal("red"))
	})
})

// writeStore writes pane record logs and returns the directory.
func writeStore(records map[string][]string) string {
	dir, err := os.MkdirTemp("", "exitrecord-store-")
	gomega.Expect(err).To(gomega.BeNil())
	for pane, lines := range records {
		body := ""
		for _, one := range lines {
			body += one + "\n"
		}
		writeFile(filepath.Join(dir, "pane-"+pane+".log"), body)
	}
	return dir
}

// writeFile writes a file, failing the spec on error.
func writeFile(path, body string) {
	gomega.Expect(os.WriteFile(path, []byte(body), 0o600)).To(gomega.Succeed())
}
