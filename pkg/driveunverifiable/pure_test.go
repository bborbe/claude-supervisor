// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package driveunverifiable_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/driveunverifiable"
)

func TestDriveUnverifiable(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "drive-unverifiable helpers")
}

var _ = ginkgo.Describe("the closer reader", func() {
	ginkgo.It("matches the Python on the captured cases", func() {
		data, err := os.ReadFile(filepath.Join("testdata", "pure.json"))
		gomega.Expect(err).To(gomega.BeNil())
		type lineCase struct {
			In  string `json:"in"`
			Out bool   `json:"out"`
		}
		var fixture struct {
			IsCloserLine      []lineCase `json:"is_closer_line"`
			IsCondensedCloser []lineCase `json:"is_condensed_closer"`
			LastCloser        []struct {
				In  string `json:"in"`
				Out string `json:"out"`
			} `json:"last_closer"`
			StripMirror []struct {
				In  string `json:"in"`
				Out string `json:"out"`
			} `json:"strip_mirror"`
			NudgeText []struct {
				Closer string `json:"closer"`
				Streak int    `json:"streak"`
				Out    string `json:"out"`
			} `json:"nudge_text"`
		}
		gomega.Expect(json.Unmarshal(data, &fixture)).To(gomega.BeNil())
		gomega.Expect(fixture.IsCloserLine).NotTo(gomega.BeEmpty())

		for _, c := range fixture.IsCloserLine {
			gomega.Expect(driveunverifiable.IsCloserLine(c.In)).To(gomega.Equal(c.Out), "is_closer_line(%q)", c.In)
		}
		for _, c := range fixture.IsCondensedCloser {
			gomega.Expect(driveunverifiable.IsCondensedCloser(c.In)).To(gomega.Equal(c.Out), "condensed(%q)", c.In)
		}
		for _, c := range fixture.LastCloser {
			gomega.Expect(driveunverifiable.LastCloser(c.In)).To(gomega.Equal(c.Out), "last_closer(%q)", c.In)
		}
		for _, c := range fixture.StripMirror {
			gomega.Expect(driveunverifiable.StripMirror(c.In)).To(gomega.Equal(c.Out), "strip_mirror(%q)", c.In)
		}
		for _, c := range fixture.NudgeText {
			gomega.Expect(driveunverifiable.NudgeText(c.Closer, c.Streak)).To(gomega.Equal(c.Out), "nudge(%q)", c.Closer)
		}
	})

	ginkgo.It("never treats a bare anchor line as a closer", func() {
		gomega.Expect(driveunverifiable.IsCloserLine("📌 Task: [[Some Task]] — execution")).To(gomega.BeFalse())
		gomega.Expect(driveunverifiable.IsCloserLine("📌 Task: [[Some Task]] · 🟡 WAITING · ⏰ Ends: x")).To(gomega.BeTrue())
	})

	ginkgo.It("strips every mirror pair, not just the first", func() {
		begin, end := driveunverifiable.DigestBegin, driveunverifiable.DigestEnd
		body := "a\n" + begin + "\nstale1\n" + end + "\nb\n" + begin + "\nstale2\n" + end + "\nc\n"
		got := driveunverifiable.StripMirror(body)
		gomega.Expect(got).NotTo(gomega.ContainSubstring("stale1"))
		gomega.Expect(got).NotTo(gomega.ContainSubstring("stale2"))
		gomega.Expect(got).To(gomega.ContainSubstring("a"))
		gomega.Expect(got).To(gomega.ContainSubstring("c"))
	})
})

var _ = ginkgo.Describe("the decision", func() {
	ginkgo.It("advances the streak the way the Python did", func() {
		data, err := os.ReadFile(filepath.Join("testdata", "pure.json"))
		gomega.Expect(err).To(gomega.BeNil())
		var fixture struct {
			Advance []struct {
				Entry       map[string]any `json:"entry"`
				Prior       map[string]any `json:"prior"`
				LedgerRound string         `json:"ledger_round"`
				RoundTag    string         `json:"round_tag"`
				Out         []any          `json:"out"`
			} `json:"advance"`
			Decide []struct {
				SID   string         `json:"sid"`
				Entry map[string]any `json:"entry"`
				Pane  string         `json:"pane"`
				Text  *string        `json:"text"`
				Out   struct {
					Action   string `json:"action"`
					PaneLine string `json:"pane_line"`
					Closer   string `json:"closer"`
					Why      string `json:"why"`
				} `json:"out"`
			} `json:"decide"`
		}
		gomega.Expect(json.Unmarshal(data, &fixture)).To(gomega.BeNil())
		gomega.Expect(fixture.Advance).NotTo(gomega.BeEmpty())
		gomega.Expect(fixture.Decide).NotTo(gomega.BeEmpty())

		for _, c := range fixture.Advance {
			streak, round := driveunverifiable.Advance(c.Entry, c.Prior, c.LedgerRound, c.RoundTag)
			gomega.Expect(float64(streak)).To(gomega.Equal(c.Out[0]), "advance(%v)", c.Entry)
			gomega.Expect(round).To(gomega.Equal(c.Out[1]), "advance(%v)", c.Entry)
		}
		for _, c := range fixture.Decide {
			got := driveunverifiable.Decide(c.SID, c.Entry, c.Pane, c.Text, func(p string) string { return "L:" + p })
			gomega.Expect(string(got.Action)).To(gomega.Equal(c.Out.Action), "decide(%s)", c.SID)
			gomega.Expect(got.PaneLine).To(gomega.Equal(c.Out.PaneLine), "decide(%s)", c.SID)
			gomega.Expect(got.Closer).To(gomega.Equal(c.Out.Closer), "decide(%s)", c.SID)
			gomega.Expect(got.Why).To(gomega.Equal(c.Out.Why), "decide(%s)", c.SID)
		}
	})
})

var _ = ginkgo.Describe("the plan", func() {
	ginkgo.It("advances and caps the way the Python did", func() {
		data, err := os.ReadFile(filepath.Join("testdata", "pure.json"))
		gomega.Expect(err).To(gomega.BeNil())
		var fixture struct {
			Plan []struct {
				Name       string             `json:"name"`
				Entries    []map[string]any   `json:"entries"`
				Ledger     map[string]any     `json:"ledger"`
				RoundTag   string             `json:"round_tag"`
				Panes      map[string]string  `json:"panes"`
				Texts      map[string]*string `json:"texts"`
				MaxActions int                `json:"max_actions"`
				Acted      []any              `json:"acted"`
				Held       []any              `json:"held"`
			} `json:"plan"`
		}
		gomega.Expect(json.Unmarshal(data, &fixture)).To(gomega.BeNil())
		gomega.Expect(fixture.Plan).To(gomega.HaveLen(4))

		for _, c := range fixture.Plan {
			entries := make([]map[string]any, len(c.Entries))
			for i, e := range c.Entries {
				copied := map[string]any{}
				for k, v := range e {
					copied[k] = v
				}
				entries[i] = copied
			}
			acted, held, deduped := driveunverifiable.Plan(
				entries, c.Ledger, c.RoundTag,
				func(sid string) string { return c.Panes[sid] },
				func(pane string) *string { return c.Texts[pane] },
				func(pane string) string { return "L:" + pane },
				c.MaxActions,
			)
			gomega.Expect(acted).To(gomega.HaveLen(len(c.Acted)), "%s: acted count", c.Name)
			gomega.Expect(held).To(gomega.HaveLen(len(c.Held)), "%s: held count", c.Name)
			gomega.Expect(deduped).To(gomega.HaveLen(len(c.Entries)), "%s: dedupe", c.Name)

			// Every entry the round touched must carry a streak; a held-back row that skipped
			// it would reset and could never reach the threshold again.
			for _, e := range deduped {
				_, ok := e["unverifiable_streak"]
				gomega.Expect(ok).To(gomega.BeTrue(), "%s: entry %v has no streak", c.Name, e["session_id"])
			}
		}
	})

	ginkgo.It("never spends a cap slot on a row with no pane", func() {
		entries := []map[string]any{
			{"session_id": "s1", "verdict": "unverifiable"},
			{"session_id": "s2", "verdict": "unverifiable"},
			{"session_id": "s3", "verdict": "unverifiable"},
		}
		ledger := map[string]any{"round": "r1", "entries": []any{
			map[string]any{"session_id": "s1", "unverifiable_round": "r1", "unverifiable_streak": 1},
			map[string]any{"session_id": "s2", "unverifiable_round": "r1", "unverifiable_streak": 1},
			map[string]any{"session_id": "s3", "unverifiable_round": "r1", "unverifiable_streak": 1},
		}}
		text := "👤 You: nothing"
		acted, held, _ := driveunverifiable.Plan(
			entries, ledger, "r2",
			func(sid string) string {
				if sid == "s2" {
					return ""
				}
				return "p-" + sid
			},
			func(string) *string { return &text },
			func(p string) string { return p },
			1,
		)
		// One observation (s2, paneless) plus one capped action — never two actions.
		gomega.Expect(acted).To(gomega.HaveLen(2))
		gomega.Expect(held).To(gomega.HaveLen(1))
		gomega.Expect(string(acted[0].Decision.Action)).To(gomega.Equal("observation"))
	})
})

var _ = ginkgo.Describe("the round render", func() {
	ginkgo.It("renders every branch the Python did", func() {
		data, err := os.ReadFile(filepath.Join("testdata", "pure.json"))
		gomega.Expect(err).To(gomega.BeNil())
		var fixture struct {
			Render []struct {
				Name       string   `json:"name"`
				Acted      [][2]any `json:"acted"`
				Held       [][2]any `json:"held"`
				MaxActions int      `json:"max_actions"`
				Out        string   `json:"out"`
			} `json:"render"`
			DigestRender []struct {
				In  string `json:"in"`
				Out string `json:"out"`
			} `json:"digest_render"`
		}
		gomega.Expect(json.Unmarshal(data, &fixture)).To(gomega.BeNil())
		gomega.Expect(fixture.Render).To(gomega.HaveLen(6))

		for _, c := range fixture.Render {
			acted := make([]driveunverifiable.PlanResult, 0, len(c.Acted))
			for _, pair := range c.Acted {
				acted = append(acted, driveunverifiable.PlanResult{
					Entry:    pair[0].(map[string]any),
					Decision: decisionOf(pair[1]),
				})
			}
			held := make([]driveunverifiable.PlanResult, 0, len(c.Held))
			for _, pair := range c.Held {
				held = append(held, driveunverifiable.PlanResult{Entry: pair[0].(map[string]any)})
			}
			gomega.Expect(driveunverifiable.Render(acted, held, c.MaxActions)).To(
				gomega.Equal(c.Out), "render(%s)", c.Name,
			)
		}
		for _, c := range fixture.DigestRender {
			gomega.Expect(driveunverifiable.DigestRender(c.In)).To(gomega.Equal(c.Out), "digest_render(%q)", c.In)
		}
	})
})

// decisionOf decodes one decision object from the fixture into the Go shape.
func decisionOf(raw any) driveunverifiable.Decision {
	m, _ := raw.(map[string]any)
	field := func(key string) string {
		value, _ := m[key].(string)
		return value
	}
	return driveunverifiable.Decision{
		Action:   driveunverifiable.Action(field("action")),
		Pane:     field("pane"),
		Link:     field("link"),
		Closer:   field("closer"),
		PaneLine: field("pane_line"),
		Why:      field("why"),
		Text:     field("text"),
	}
}

var _ = ginkgo.Describe("the digest mirror", func() {
	ginkgo.It("writes, replaces in place, and reports a no-op", func() {
		path := filepath.Join(ginkgo.GinkgoT().TempDir(), "round.digest")
		gomega.Expect(os.WriteFile(path, []byte("sweep body\n"), 0o644)).To(gomega.BeNil())

		changed, err := driveunverifiable.WriteDigest(path, "BLOCK ONE")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(changed).To(gomega.BeTrue())
		body, _ := os.ReadFile(path)
		gomega.Expect(string(body)).To(gomega.ContainSubstring("sweep body"))
		gomega.Expect(string(body)).To(gomega.ContainSubstring("BLOCK ONE"))

		// A second write of the same block is a no-op, not a second copy.
		changed, err = driveunverifiable.WriteDigest(path, "BLOCK ONE")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(changed).To(gomega.BeFalse())

		// A different block REPLACES the first, leaving exactly one mirror.
		changed, err = driveunverifiable.WriteDigest(path, "BLOCK TWO")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(changed).To(gomega.BeTrue())
		body, _ = os.ReadFile(path)
		gomega.Expect(string(body)).NotTo(gomega.ContainSubstring("BLOCK ONE"))
		gomega.Expect(string(body)).To(gomega.ContainSubstring("BLOCK TWO"))
		gomega.Expect(strings.Count(string(body), driveunverifiable.DigestBegin)).To(gomega.Equal(1))
	})

	ginkgo.It("returns an error for a missing digest rather than succeeding quietly", func() {
		_, err := driveunverifiable.WriteDigest(filepath.Join(ginkgo.GinkgoT().TempDir(), "absent"), "B")
		gomega.Expect(err).To(gomega.HaveOccurred())
	})
})

var _ = ginkgo.Describe("the pane resolver", func() {
	ginkgo.It("never guesses between two sessions sharing a prefix", func() {
		data, err := os.ReadFile(filepath.Join("testdata", "pure.json"))
		gomega.Expect(err).To(gomega.BeNil())
		var fixture struct {
			ResolvePane []struct {
				Name     string `json:"name"`
				Sessions []any  `json:"sessions"`
				SID      string `json:"sid"`
				Out      string `json:"out"`
			} `json:"resolve_pane"`
		}
		gomega.Expect(json.Unmarshal(data, &fixture)).To(gomega.BeNil())
		gomega.Expect(fixture.ResolvePane).To(gomega.HaveLen(7))

		for _, c := range fixture.ResolvePane {
			sessions := make([]driveunverifiable.SessionPane, 0, len(c.Sessions))
			for _, item := range c.Sessions {
				raw, ok := item.(map[string]any)
				if !ok {
					// A non-dict row is skipped, exactly as the Python's isinstance guard does.
					continue
				}
				sid, _ := raw["session_id"].(string)
				pane, _ := raw["pane"].(string)
				sessions = append(sessions, driveunverifiable.SessionPane{SessionID: sid, Pane: pane})
			}
			got := driveunverifiable.ResolvePane(func() ([]driveunverifiable.SessionPane, error) {
				if c.Name == "read fails" {
					return nil, os.ErrDeadlineExceeded
				}
				return sessions, nil
			}, c.SID)
			gomega.Expect(got).To(gomega.Equal(c.Out), "resolve_pane(%s)", c.Name)
		}
	})
})

var _ = ginkgo.Describe("the subprocess seams", func() {
	ginkgo.It("runs claude-wrapper drive-ledger read when no script is given", func() {
		var gotName string
		var gotArgs []string
		capture := func(name string, args []string) (string, string, int, error) {
			gotName, gotArgs = name, args
			return `{"round":"r1","entries":[]}`, "", 0, nil
		}
		ledger, reason := driveunverifiable.ReadLedger(capture, "")
		gomega.Expect(reason).To(gomega.BeEmpty())
		gomega.Expect(ledger["round"]).To(gomega.Equal("r1"))
		gomega.Expect(gotName).To(gomega.Equal("claude-wrapper"))
		gomega.Expect(gotArgs).To(gomega.Equal([]string{"drive-ledger", "read"}))
	})

	ginkgo.It("never reads a refusal as an empty ledger", func() {
		ok := func(string, []string) (string, string, int, error) {
			return `{"round":"r1","entries":[]}`, "", 0, nil
		}
		ledger, reason := driveunverifiable.ReadLedger(ok, "drive-ledger.py")
		gomega.Expect(reason).To(gomega.BeEmpty())
		gomega.Expect(ledger["round"]).To(gomega.Equal("r1"))

		refused := func(string, []string) (string, string, int, error) {
			return "", "boom", 1, nil
		}
		ledger, reason = driveunverifiable.ReadLedger(refused, "drive-ledger.py")
		gomega.Expect(ledger).To(gomega.BeNil())
		gomega.Expect(reason).To(gomega.Equal("boom"))

		silent := func(string, []string) (string, string, int, error) { return "", "", 2, nil }
		ledger, reason = driveunverifiable.ReadLedger(silent, "drive-ledger.py")
		gomega.Expect(ledger).To(gomega.BeNil())
		gomega.Expect(reason).To(gomega.Equal("drive-ledger read refused"))

		garbage := func(string, []string) (string, string, int, error) { return "not json", "", 0, nil }
		ledger, reason = driveunverifiable.ReadLedger(garbage, "drive-ledger.py")
		gomega.Expect(ledger).To(gomega.BeNil())
		gomega.Expect(reason).To(gomega.ContainSubstring("unparseable JSON"))
	})

	ginkgo.It("keeps an unreadable pane distinct from an empty one", func() {
		var screen atomic.Value
		screen.Store("screen")
		var status atomic.Int32
		status.Store(http.StatusOK)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if code := int(status.Load()); code != http.StatusOK {
				http.Error(w, "no such pane", code)
				return
			}
			w.Header().Set("content-type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"text": screen.Load().(string)})
		}))
		defer srv.Close()
		ginkgo.GinkgoT().Setenv("SUPERVISOR_WRAPPER_URL", srv.URL)

		text := driveunverifiable.PaneText(context.Background(), "1")
		gomega.Expect(text).NotTo(gomega.BeNil())
		gomega.Expect(*text).To(gomega.Equal("screen"))

		status.Store(http.StatusNotFound)
		gomega.Expect(driveunverifiable.PaneText(context.Background(), "1")).To(gomega.BeNil())

		status.Store(http.StatusOK)
		screen.Store("")
		text = driveunverifiable.PaneText(context.Background(), "1")
		gomega.Expect(text).NotTo(gomega.BeNil(), "an empty screen is readable, not nil")
		gomega.Expect(*text).To(gomega.BeEmpty())
	})

})

var _ = ginkgo.Describe("the round command", func() {
	ginkgo.It("refuses a payload with no entries list", func() {
		var out, errOut bytes.Buffer
		code := driveunverifiable.Main([]string{"--entries", "x.json"}, driveunverifiable.Deps{
			Stdout: &out, Stderr: &errOut,
			Runner:    func(string, []string) (string, string, int, error) { return `{"round":"r1"}`, "", 0, nil },
			ReadFile:  func(string) ([]byte, error) { return []byte(`{"round":"r1"}`), nil },
			WriteFile: func(string, []byte) error { return nil },
		})
		gomega.Expect(code).To(gomega.Equal(driveunverifiable.ExitRefused))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("no `entries` list"))
	})

	ginkgo.It("prints the block before mirroring, and reports a mirror failure separately", func() {
		var out, errOut bytes.Buffer
		text := "👤 You: nothing"
		deps := driveunverifiable.Deps{
			Stdout: &out, Stderr: &errOut,
			Runner: func(string, []string) (string, string, int, error) {
				return `{"round":"r1","entries":[]}`, "", 0, nil
			},
			ReadFile: func(string) ([]byte, error) {
				return []byte(`{"round":"r1","entries":[{"session_id":"s1","name":"A","verdict":"unverifiable"}]}`), nil
			},
			WriteFile:   func(string, []byte) error { return nil },
			ResolvePane: func(string) string { return "p1" },
			PaneText:    func(string) *string { return &text },
			RenderLink:  func(p string) string { return "L:" + p },
		}
		// A digest path that does not exist makes the mirror fail.
		code := driveunverifiable.Main(
			[]string{"--entries", "x.json", "--digest", filepath.Join(ginkgo.GinkgoT().TempDir(), "absent.digest")},
			deps,
		)
		gomega.Expect(code).To(gomega.Equal(driveunverifiable.ExitMirrorFailed))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("UNVERIFIABLE"),
			"the block must reach stdout even when the mirror fails")
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("digest not mirrored"))
	})
})

var _ = ginkgo.Describe("the closer-dialect pin", func() {
	// ⚠️ These three samples are the SAME constants `scripts/tests/test_closer_dialects.py`
	// asserts against the transcript reader. The pin used to live wholly in Python, driving
	// `pkg/driveunverifiable`; the pane half moved here with the port, and the shared samples
	// are what keep a dialect added to one reader and not the other from passing.
	condensed := "🎯 Goal: X — 8/8 SC · 4/4 DoD\n" +
		"📌 No task anchor — goal manager · 🟡 WAITING on 3 workers · ⏰ Ends: either PR's reviewDecision turning APPROVED\n" +
		"✻ Brewed for 7s · done 8:55 PM\n❯\n"
	resume := "Next action: Drive the topic's 5 open boxes\n" +
		"Live background: nothing running\n" +
		"Un-pushed / uncommitted: none\n" +
		"Open decision: approve the topic-spawn\n" +
		"✻ Worked for 49s · done 9:42 AM\n❯\n"
	endsOnly := "some prose\n⏰ Ends: a task file's Status: leaving in_progress\n❯\n"
	absent := "just a transcript\n❯\n"

	ginkgo.It("finds a closer in every shape the transcript reader classes", func() {
		gomega.Expect(driveunverifiable.LastCloser(condensed)).NotTo(gomega.BeEmpty(), "condensed")
		gomega.Expect(driveunverifiable.LastCloser(resume)).NotTo(gomega.BeEmpty(), "resume")
		gomega.Expect(driveunverifiable.LastCloser(endsOnly)).NotTo(gomega.BeEmpty(), "ends-only")
		gomega.Expect(driveunverifiable.LastCloser(absent)).To(gomega.BeEmpty(), "absent")
	})
})
