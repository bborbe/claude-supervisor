// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetcolours_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetcolours"
)

var _ = Describe("fleet colours", func() {
	It("agrees with the Python on every project_label case", func() {
		raw, err := os.ReadFile("testdata/project_label.json")
		Expect(err).To(BeNil())
		var cases []struct {
			Cwd      string `json:"cwd"`
			Expected string `json:"expected"`
		}
		Expect(json.Unmarshal(raw, &cases)).To(BeNil())
		Expect(len(cases)).To(BeNumerically(">=", 6))
		distinct := map[string]bool{}
		for _, c := range cases {
			distinct[c.Expected] = true
		}
		Expect(len(distinct)).To(BeNumerically(">=", 5), "the fixture must discriminate")
		for _, c := range cases {
			Expect(fleetcolours.ProjectLabel(c.Cwd)).To(Equal(c.Expected), c.Cwd)
		}
	})

	It("agrees with the Python on every counts_of case", func() {
		raw, err := os.ReadFile("testdata/counts_of.json")
		Expect(err).To(BeNil())
		var cases []struct {
			Label    string           `json:"label"`
			Rows     []map[string]any `json:"rows"`
			Expected map[string]int   `json:"expected"`
		}
		Expect(json.Unmarshal(raw, &cases)).To(BeNil())
		for _, c := range cases {
			// The fixture is captured from the Python's `counts_of`, which took the row
			// dicts; `Counts` takes the Go rows, so the fixture's colour field is the
			// only part that carries over. Counting semantics are what it pins.
			rows := make([]fleetcolours.Row, 0, len(c.Rows))
			for _, r := range c.Rows {
				colour, _ := r["colour"].(string)
				rows = append(rows, fleetcolours.Row{Colour: colour})
			}
			Expect(fleetcolours.Counts(rows)).To(Equal(c.Expected), c.Label)
		}
	})

	It("emits the snake_case JSON row shape fleet-board.py indexes", func() {
		// ⚠️ `scripts/fleet-board.py` reads `r["session_id"]` and `r.get("colour")`, and a
		// `KeyError` there is NOT in its caught tuple — so a tagless `Row` crashes every
		// board render that has one live session. This pins the wire shape, not the struct.
		pane := 7
		census := fleetcolours.Census{
			Rows: []fleetcolours.Row{{
				SessionID: "abc", Colour: "cyan", Name: "n", Project: "p/x",
				Transcript: "/t", Pane: &pane,
			}},
			PanesRead: true,
		}
		encoded, err := json.Marshal(census.Rows)
		Expect(err).To(BeNil())
		var decoded []map[string]any
		Expect(json.Unmarshal(encoded, &decoded)).To(Succeed())
		Expect(decoded).To(HaveLen(1))
		for _, key := range []string{"session_id", "colour", "name", "project", "transcript", "pane"} {
			Expect(decoded[0]).To(HaveKey(key), "the JSON row must carry %q", key)
		}
		Expect(decoded[0]["session_id"]).To(Equal("abc"))
		Expect(decoded[0]["colour"]).To(Equal("cyan"))
	})

	It("reads the LAST agent-colour record, scanning backwards", func() {
		dir := GinkgoT().TempDir()
		path := filepath.Join(dir, "t.jsonl")
		body := `{"type":"agent-color","agentColor":"red"}` + "\n" +
			`{"type":"other"}` + "\n" +
			`{"type":"agent-color","agentColor":"blue"}` + "\n" +
			`{"type":"other","note":"trailing"}` + "\n"
		Expect(os.WriteFile(path, []byte(body), 0o644)).To(BeNil())
		colour, ok := fleetcolours.LastColour(path)
		Expect(ok).To(BeTrue())
		Expect(colour).To(Equal("blue"), "the LAST record wins, not the first")
	})

	It("returns nil when the transcript carries no colour", func() {
		dir := GinkgoT().TempDir()
		path := filepath.Join(dir, "t.jsonl")
		Expect(os.WriteFile(path, []byte(`{"type":"other"}`+"\n"), 0o644)).To(BeNil())
		_, ok := fleetcolours.LastColour(path)
		Expect(ok).To(BeFalse(), "no record is not the same as default")
	})

	It("finds a record that STRADDLES the 64 KB chunk boundary", func() {
		// ⚠️ The regression this pins: an earlier version carried only the fragment the
		// backwards scan asked for, and a record whose marker falls in the EARLIER chunk
		// carries no marker in the later one — so nothing asked for the carry, the record
		// was dropped, and the colour silently read `default`. The carry is now
		// unconditional.
		const chunk = 64 * 1024
		dir := GinkgoT().TempDir()
		path := filepath.Join(dir, "t.jsonl")
		record := `{"type":"agent-color","agentColor":"blue","pad":"` +
			strings.Repeat("x", 200) + `"}` + "\n"
		// The file is sized so the first window starts 100 bytes before the record's end —
		// INSIDE the JSON, not on its newline. The marker and most of the line are in the
		// earlier chunk, so that copy is truncated mid-object and does not parse; only a
		// carried tail completes it. A boundary that lands on the newline would pass even
		// with the bug, because  already tolerates a missing newline.
		prefix := strings.Repeat("a", 999) + "\n"
		suffix := strings.Repeat("b", chunk-100) + "\n"
		body := prefix + record + suffix
		Expect(len(prefix)+len(record)+len(suffix)).To(BeNumerically(">", chunk), "the file must span at least two chunks")
		Expect(os.WriteFile(path, []byte(body), 0o644)).To(BeNil())
		colour, ok := fleetcolours.LastColour(path)
		Expect(ok).To(BeTrue(), "a straddling record must still be found")
		Expect(colour).To(Equal("blue"))
	})

	It("finds a record whose single line spans three or more chunks (>128 KB)", func() {
		const chunk = 64 * 1024
		dir := GinkgoT().TempDir()
		path := filepath.Join(dir, "t.jsonl")
		record := `{"type":"agent-color","agentColor":"green","pad":"` +
			strings.Repeat("y", 2*chunk) + `"}` + "\n"
		prefix := strings.Repeat("a", 999) + "\n"
		suffix := strings.Repeat("b", chunk-100) + "\n"
		body := prefix + record + suffix
		Expect(len(record)).To(BeNumerically(">", 2*chunk))
		Expect(os.WriteFile(path, []byte(body), 0o644)).To(BeNil())
		colour, ok := fleetcolours.LastColour(path)
		Expect(ok).To(BeTrue(), "a >128 KB single line must still be found")
		Expect(colour).To(Equal("green"))
	})
})

var _ = Describe("Render", func() {
	row := func(colour, sid, project string, pane *int) fleetcolours.Row {
		return fleetcolours.Row{Colour: colour, SessionID: sid, Project: project, Pane: pane}
	}

	It("withholds the pane half when the pane query failed", func() {
		out := fleetcolours.Render([]fleetcolours.Row{row("green", "abcdef123456", "p/x", nil)}, false)
		Expect(out).To(ContainSubstring("pane membership withheld"))
		// ⚠️ The withheld message itself says "not headless either", so the absence test
		// is on the COUNT shape, not the word: a caveated count still reads as a
		// measurement, and that is the false claim the Python avoids.
		Expect(out).NotTo(ContainSubstring("headless\n"),
			"no headless COUNT is printed when the pane query failed")
	})

	It("prints the pane split when the query succeeded", func() {
		pane := 1
		out := fleetcolours.Render([]fleetcolours.Row{row("green", "abcdef123456", "p/x", &pane)}, true)
		Expect(out).To(ContainSubstring("1 in a wezterm pane"))
		Expect(out).To(ContainSubstring("0 headless"))
	})

	It("counts backlog colours and the unknown state separately", func() {
		out := fleetcolours.Render([]fleetcolours.Row{
			row("green", "a", "p", nil),
			row("blue", "b", "p", nil),
			row("default", "c", "p", nil),
			row("unknown", "d", "p", nil),
		}, true)
		Expect(out).To(ContainSubstring("backlog (green/blue/cyan):  2"))
		Expect(out).To(ContainSubstring("default (colour never set): 1"))
		Expect(out).To(ContainSubstring("unknown (no transcript):    1"))
	})
})

var _ = Describe("Main", func() {
	deps := func(out *bytes.Buffer, panesRead bool, rows []fleetcolours.Row) fleetcolours.MainDeps {
		return fleetcolours.MainDeps{
			Stdout: out, Stderr: &bytes.Buffer{},
			SessionsExist: func() bool { return true },
			Read: func(string) fleetcolours.Census {
				return fleetcolours.Census{Rows: rows, PanesRead: panesRead}
			},
		}
	}

	It("tolerates the retired --all and --vault flags", func() {
		var out bytes.Buffer
		code := fleetcolours.Main([]string{"--all", "--vault", "x", "--json"},
			deps(&out, true, nil))
		Expect(code).To(Equal(0), "retired flags are accepted, not rejected")
	})

	It("rejects an unknown argument with exit 2", func() {
		var out bytes.Buffer
		Expect(fleetcolours.Main([]string{"--nope"}, deps(&out, true, nil))).To(Equal(2))
	})

	It("emits paned as null, never 0, when the pane read failed", func() {
		var out bytes.Buffer
		fleetcolours.Main([]string{"--json"},
			deps(&out, false, []fleetcolours.Row{{Colour: "green", SessionID: "a"}}))
		Expect(out.String()).To(ContainSubstring(`"paned": null`),
			"a failed read cannot count panes, and 0 reads as a measured fact")
		Expect(out.String()).To(ContainSubstring(`"panes_read": false`))
	})

	It("emits sessions as an empty LIST, never null, when the census is empty", func() {
		// fleet-board.py iterates doc["sessions"] with no None guard, and a TypeError is
		// not in its except tuple — null there crashes every board render.
		var out bytes.Buffer
		Expect(fleetcolours.Main([]string{"--json"}, deps(&out, true, nil))).To(Equal(0))
		Expect(out.String()).To(ContainSubstring(`"sessions": []`))
		Expect(out.String()).NotTo(ContainSubstring(`"sessions": null`))
	})

	It("returns 1 when a session filter matches nothing", func() {
		var out bytes.Buffer
		Expect(fleetcolours.Main([]string{"--session", "zzz"}, deps(&out, true, nil))).To(Equal(1))
	})
})

var _ = Describe("--pid-ttys", func() {
	It("emits the pid→tty map, and exits 1 when the query failed", func() {
		var out bytes.Buffer
		d := fleetcolours.MainDeps{
			Stdout: &out, Stderr: &bytes.Buffer{},
			SessionsExist: func() bool { return true },
			Read:          func(string) fleetcolours.Census { return fleetcolours.Census{} },
			TTys:          func() (map[int]string, bool) { return map[int]string{42: "/dev/ttys001"}, true },
		}
		Expect(fleetcolours.Main([]string{"--pid-ttys"}, d)).To(Equal(0))
		Expect(out.String()).To(ContainSubstring(`"42": "/dev/ttys001"`))

		var out2 bytes.Buffer
		d.Stdout = &out2
		d.TTys = func() (map[int]string, bool) { return nil, false }
		Expect(fleetcolours.Main([]string{"--pid-ttys"}, d)).To(Equal(1),
			"a failed ps is not an empty machine")
	})
})
