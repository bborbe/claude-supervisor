// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetcolours_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetcolours"
)

func TestFleetColours(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Fleet Colours Suite")
}

// writeTranscript writes one transcript file and returns its path.
func writeTranscript(projectsDir, sid string, lines ...string) string {
	dir := filepath.Join(projectsDir, "-Users-bborbe-Documents-Obsidian-private-personal")
	gomega.Expect(os.MkdirAll(dir, 0o750)).To(gomega.Succeed())
	path := filepath.Join(dir, sid+".jsonl")
	body := strings.Join(lines, "\n")
	if body != "" {
		body += "\n"
	}
	gomega.Expect(os.WriteFile(path, []byte(body), 0o600)).To(gomega.Succeed())
	return path
}

// writeRegistry writes one session registry record and returns its path.
func writeRegistry(dir, file string, rec map[string]any) {
	gomega.Expect(os.MkdirAll(dir, 0o750)).To(gomega.Succeed())
	encoded, err := json.Marshal(rec)
	gomega.Expect(err).To(gomega.BeNil())
	gomega.Expect(os.WriteFile(filepath.Join(dir, file), encoded, 0o600)).To(gomega.Succeed())
}

// colourLine is one agent-color record as the transcript carries it.
func colourLine(colour string) string {
	return `{"type":"agent-color","agentColor":"` + colour + `"}`
}

var _ = ginkgo.Describe("Read", func() {
	var (
		ctx         context.Context
		sessionsDir string
		projectsDir string
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		root := ginkgo.GinkgoT().TempDir()
		sessionsDir = filepath.Join(root, "sessions")
		projectsDir = filepath.Join(root, "projects")
	})

	ginkgo.It("reports the last colour record in a transcript", func() {
		writeRegistry(sessionsDir, "1.json", map[string]any{
			"sessionId": "aaaa1111", "name": "alpha", "cwd": "/Users/bborbe/Documents/Obsidian/private-personal", "pid": 11,
		})
		writeTranscript(projectsDir, "aaaa1111",
			colourLine("green"),
			`{"type":"assistant","message":"hello"}`,
			colourLine("cyan"),
		)

		census := fleetcolours.Read(ctx, fleetcolours.Config{
			SessionsDir: sessionsDir,
			ProjectsDir: projectsDir,
			PIDTTYs:     func(context.Context) (map[int]string, bool) { return map[int]string{11: "/dev/ttys001"}, true },
			PaneTitles:  func(context.Context) (map[string]int, bool) { return map[string]int{"/dev/ttys001": 7}, true },
		}, "")

		gomega.Expect(census.Rows).To(gomega.HaveLen(1))
		gomega.Expect(census.Rows[0].Colour).To(gomega.Equal("cyan"))
		gomega.Expect(census.Rows[0].Name).To(gomega.Equal("alpha"))
		gomega.Expect(census.Rows[0].Project).To(gomega.Equal("Obsidian/private-personal"))
		gomega.Expect(census.Rows[0].Pane).NotTo(gomega.BeNil())
		gomega.Expect(*census.Rows[0].Pane).To(gomega.Equal(7))
		gomega.Expect(census.PanesRead).To(gomega.BeTrue())
	})

	ginkgo.It("skips a trailing record with an empty colour", func() {
		writeRegistry(sessionsDir, "1.json", map[string]any{
			"sessionId": "bbbb2222", "name": "beta", "cwd": "/tmp/x", "pid": 12,
		})
		writeTranscript(projectsDir, "bbbb2222",
			colourLine("blue"),
			`{"type":"agent-color"}`,
		)

		census := fleetcolours.Read(ctx, fleetcolours.Config{
			SessionsDir: sessionsDir, ProjectsDir: projectsDir,
			PIDTTYs:    func(context.Context) (map[int]string, bool) { return nil, false },
			PaneTitles: func(context.Context) (map[string]int, bool) { return nil, false },
		}, "")

		gomega.Expect(census.Rows).To(gomega.HaveLen(1))
		gomega.Expect(census.Rows[0].Colour).To(gomega.Equal("blue"))
	})

	ginkgo.It("distinguishes a transcript with no colour record from no transcript", func() {
		writeRegistry(sessionsDir, "1.json", map[string]any{
			"sessionId": "cccc3333", "name": "gamma", "cwd": "/tmp/y", "pid": 13,
		})
		writeRegistry(sessionsDir, "2.json", map[string]any{
			"sessionId": "dddd4444", "name": "delta", "cwd": "/tmp/z", "pid": 14,
		})
		writeTranscript(projectsDir, "cccc3333", `{"type":"assistant"}`)

		census := fleetcolours.Read(ctx, fleetcolours.Config{
			SessionsDir: sessionsDir, ProjectsDir: projectsDir,
			PIDTTYs:    func(context.Context) (map[int]string, bool) { return map[int]string{}, true },
			PaneTitles: func(context.Context) (map[string]int, bool) { return map[string]int{}, true },
		}, "")

		gomega.Expect(census.Rows).To(gomega.HaveLen(2))
		gomega.Expect(census.Rows[0].Colour).To(gomega.Equal(fleetcolours.Default))
		gomega.Expect(census.Rows[0].Transcript).NotTo(gomega.BeEmpty())
		gomega.Expect(census.Rows[1].Colour).To(gomega.Equal(fleetcolours.Unknown))
		gomega.Expect(census.Rows[1].Transcript).To(gomega.BeEmpty())
	})

	ginkgo.It("filters by session id prefix", func() {
		writeRegistry(sessionsDir, "1.json", map[string]any{"sessionId": "aaaa1111", "pid": 1})
		writeRegistry(sessionsDir, "2.json", map[string]any{"sessionId": "bbbb2222", "pid": 2})

		census := fleetcolours.Read(ctx, fleetcolours.Config{
			SessionsDir: sessionsDir, ProjectsDir: projectsDir,
			PIDTTYs:    func(context.Context) (map[int]string, bool) { return map[int]string{}, true },
			PaneTitles: func(context.Context) (map[string]int, bool) { return map[string]int{}, true },
		}, "aaaa")

		gomega.Expect(census.Rows).To(gomega.HaveLen(1))
		gomega.Expect(census.Rows[0].SessionID).To(gomega.Equal("aaaa1111"))
	})

	ginkgo.It("withholds the pane reading when either probe failed", func() {
		writeRegistry(sessionsDir, "1.json", map[string]any{
			"sessionId": "aaaa1111", "cwd": "/tmp/x", "pid": 11,
		})

		census := fleetcolours.Read(ctx, fleetcolours.Config{
			SessionsDir: sessionsDir, ProjectsDir: projectsDir,
			PIDTTYs: func(context.Context) (map[int]string, bool) { return map[int]string{11: "/dev/ttys001"}, true },
			// A failed wezterm query: false, never an empty map.
			PaneTitles: func(context.Context) (map[string]int, bool) { return nil, false },
		}, "")

		gomega.Expect(census.PanesRead).To(gomega.BeFalse())
		gomega.Expect(census.Rows[0].Pane).To(gomega.BeNil())
	})

	ginkgo.It("withholds the pane reading when the ps probe failed", func() {
		writeRegistry(sessionsDir, "1.json", map[string]any{
			"sessionId": "aaaa1111", "cwd": "/tmp/x", "pid": 11,
		})

		census := fleetcolours.Read(ctx, fleetcolours.Config{
			SessionsDir: sessionsDir, ProjectsDir: projectsDir,
			PIDTTYs:    func(context.Context) (map[int]string, bool) { return nil, false },
			PaneTitles: func(context.Context) (map[string]int, bool) { return map[string]int{"/dev/ttys001": 7}, true },
		}, "")

		gomega.Expect(census.PanesRead).To(gomega.BeFalse())
		gomega.Expect(census.Rows[0].Pane).To(gomega.BeNil())
	})

	ginkgo.It("returns no rows when the registry directory is absent", func() {
		census := fleetcolours.Read(ctx, fleetcolours.Config{
			SessionsDir: filepath.Join(sessionsDir, "absent"),
			ProjectsDir: projectsDir,
			PIDTTYs:     func(context.Context) (map[int]string, bool) { return nil, false },
			PaneTitles:  func(context.Context) (map[string]int, bool) { return nil, false },
		}, "")
		gomega.Expect(census.Rows).To(gomega.BeEmpty())
	})

	ginkgo.It("finds a colour marker that straddles a read chunk boundary", func() {
		// A transcript larger than one chunk, with the only colour record at the very
		// start: the backwards scan must grow its window until the line's head is in it.
		padding := strings.Repeat(`{"type":"assistant","message":"`+strings.Repeat("x", 200)+`"}`, 500)
		writeRegistry(sessionsDir, "1.json", map[string]any{
			"sessionId": "eeee5555", "cwd": "/tmp/x", "pid": 15,
		})
		writeTranscript(projectsDir, "eeee5555", colourLine("green"), padding)

		census := fleetcolours.Read(ctx, fleetcolours.Config{
			SessionsDir: sessionsDir, ProjectsDir: projectsDir,
			PIDTTYs:    func(context.Context) (map[int]string, bool) { return map[int]string{}, true },
			PaneTitles: func(context.Context) (map[string]int, bool) { return map[string]int{}, true },
		}, "")

		gomega.Expect(census.Rows).To(gomega.HaveLen(1))
		gomega.Expect(census.Rows[0].Colour).To(gomega.Equal("green"))
	})

	ginkgo.It("maps a dtach-wrapped session to its pane through the dtach socket", func() {
		// claude's tty (the dtach server's pty, ttys037) is not the pane tty
		// (ttys036), so the tty join misses; the dtach socket is the join key.
		writeRegistry(sessionsDir, "1.json", map[string]any{
			"sessionId": "ffff6666", "name": "dtach-session", "cwd": "/tmp/x", "pid": 21,
		})
		writeTranscript(projectsDir, "ffff6666", colourLine("cyan"))

		census := fleetcolours.Read(ctx, fleetcolours.Config{
			SessionsDir: sessionsDir, ProjectsDir: projectsDir,
			PIDTTYs:    func(context.Context) (map[int]string, bool) { return map[int]string{21: "/dev/ttys037"}, true },
			PaneTitles: func(context.Context) (map[string]int, bool) { return map[string]int{"/dev/ttys036": 9}, true },
			Dtach: func(context.Context) (map[int]string, map[string]string, bool) {
				return map[int]string{21: "/tmp/cc-detach-501/cc-10340.sock"},
					map[string]string{"/tmp/cc-detach-501/cc-10340.sock": "/dev/ttys036"}, true
			},
		}, "")

		gomega.Expect(census.PanesRead).To(gomega.BeTrue())
		gomega.Expect(census.Rows).To(gomega.HaveLen(1))
		gomega.Expect(census.Rows[0].Colour).To(gomega.Equal("cyan"))
		gomega.Expect(census.Rows[0].Pane).NotTo(gomega.BeNil())
		gomega.Expect(*census.Rows[0].Pane).To(gomega.Equal(9))
	})

	ginkgo.It("withholds the pane reading when the dtach probe failed", func() {
		writeRegistry(sessionsDir, "1.json", map[string]any{
			"sessionId": "ffff6666", "cwd": "/tmp/x", "pid": 21,
		})

		census := fleetcolours.Read(ctx, fleetcolours.Config{
			SessionsDir: sessionsDir, ProjectsDir: projectsDir,
			PIDTTYs:    func(context.Context) (map[int]string, bool) { return map[int]string{21: "/dev/ttys037"}, true },
			PaneTitles: func(context.Context) (map[string]int, bool) { return map[string]int{"/dev/ttys036": 9}, true },
			Dtach: func(context.Context) (map[int]string, map[string]string, bool) {
				return nil, nil, false
			},
		}, "")

		gomega.Expect(census.PanesRead).To(gomega.BeFalse())
		gomega.Expect(census.Rows[0].Pane).To(gomega.BeNil())
	})
})

var _ = ginkgo.Describe("Counts", func() {
	ginkgo.It("histograms colours and sums the backlog", func() {
		rows := []fleetcolours.Row{
			{Colour: "green"}, {Colour: "blue"}, {Colour: "cyan"},
			{Colour: fleetcolours.Default}, {Colour: fleetcolours.Unknown}, {Colour: "purple"},
		}
		counts := fleetcolours.Counts(rows)
		gomega.Expect(counts["green"]).To(gomega.Equal(1))
		gomega.Expect(fleetcolours.BacklogCount(counts)).To(gomega.Equal(3))
	})

	ginkgo.It("counts only known panes", func() {
		pane := 7
		rows := []fleetcolours.Row{{Pane: &pane}, {}, {}}
		gomega.Expect(fleetcolours.PanedCount(rows)).To(gomega.Equal(1))
	})
})
