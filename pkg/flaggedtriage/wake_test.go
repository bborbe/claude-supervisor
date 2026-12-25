// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style license that can be found in the LICENSE file.

package flaggedtriage_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/flaggedtriage"
	"github.com/bborbe/claude-supervisor/pkg/parkevent"
)

const (
	wakeBody  = "# Success Criteria\n\n- [ ] SC1\n\n# Progress\n\n- 2026-12-21 — a\n- 2026-12-22 — b\n  more\n\n# Related\n\n- [[X]]\n"
	jana      = "Jana hands it over"
	entryHead = "- 2026-12-23 12:00 — fleet-triage: restarting, the wait is over. "
)

// wakeWorld is a world whose task T is a real file behind a fake vault-cli.
type wakeWorld struct {
	*world
	dir   string
	path  string
	clock time.Time
	// calls are the vault-cli verbs that write.
	calls []string
	// failClear makes every clear exit 1.
	failClear bool
	// onSleep runs at each poll wait; onHold when the hold store is read, which is the last step of the evaluation.
	onSleep func()
	onHold  func()
	// released records the sessions whose closer park was released, with the vault-cli writes made before.
	released   []string
	releaseErr error
	// checked says the check file exists; readings is the readers' answer.
	checked  bool
	readings string
}

// newWake parks T with the given wait fields on the given body.
func newWake(deferDate, parkEvent, body string) *wakeWorld {
	w := &wakeWorld{
		world: one(pkg.VaultWaitPage{DeferDate: deferDate, ParkEvent: parkEvent, Body: body, Flag: "true"}),
		dir:   ginkgo.GinkgoT().TempDir(), clock: now,
	}
	w.path = filepath.Join(w.dir, "T.md")
	text := "---\nassignee: x\nclaude_session_id: " + sid + "\n"
	if deferDate != "" {
		text += "defer_date: " + deferDate + "\n"
	}
	text += "flag: true\nflag_set_by: operator\n"
	if parkEvent != "" {
		text += "park_event: " + parkEvent + "\n"
	}
	w.write(text + "status: in_progress\n---\n" + body)
	return w
}

func (w *wakeWorld) write(text string) {
	gomega.Expect(os.WriteFile(w.path, []byte(text), 0o640)).To(gomega.Succeed())
}

func (w *wakeWorld) text() string {
	raw, err := os.ReadFile(w.path)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return string(raw)
}

// cli answers show, get and clear from the file's own lines.
func (w *wakeWorld) cli(_ context.Context, args ...string) (string, string, int, error) {
	verb, name := args[1], args[2]
	gomega.Expect(args[len(args)-2:]).To(gomega.Equal([]string{"--vault", "v"}))
	gomega.Expect(name).To(gomega.Equal("T"))
	switch verb {
	case "show":
		raw, _ := json.Marshal(map[string]string{"file_path": w.path})
		return string(raw), "", 0, nil
	case "get":
		for _, line := range strings.Split(strings.ReplaceAll(w.text(), "\r", ""), "\n") {
			if value, ok := strings.CutPrefix(line, args[3]+": "); ok {
				return value + "\n", "", 0, nil
			}
		}
		return "\n", "", 0, nil
	}
	w.calls = append(w.calls, verb+" "+args[3])
	if w.failClear {
		return "", "disk full", 1, nil
	}
	kept := []string{}
	for _, line := range strings.Split(w.text(), "\n") {
		if !strings.HasPrefix(line, args[3]+": ") {
			kept = append(kept, line)
		}
	}
	w.write(strings.Join(kept, "\n"))
	return "", "", 0, nil
}

func (w *wakeWorld) store() *parkevent.Store {
	return &parkevent.Store{Dir: filepath.Join(w.dir, "watches")}
}

func (w *wakeWorld) wakeDeps() flaggedtriage.Deps {
	deps := w.deps()
	deps.Now = libtime.CurrentDateTimeGetterFunc(func() libtime.DateTime { return libtime.DateTime(w.clock) })
	held := deps.Held
	deps.Held = func(ctx context.Context, id string) (string, bool, error) {
		if w.onHold != nil {
			w.onHold()
		}
		return held(ctx, id)
	}
	deps.Park = func(context.Context) (*parkevent.Deps, error) {
		return &parkevent.Deps{
			Now: func() time.Time { return w.clock }, Store: w.store(), VaultCLI: w.cli,
			Liveness: func(context.Context, string) string { return "no" },
		}, nil
	}
	deps.ReleasePark = func(_ context.Context, id string, _ time.Time) error {
		gomega.Expect(w.text()).To(gomega.ContainSubstring(entryHead), "the entry comes first")
		gomega.Expect(w.calls).To(gomega.BeEmpty(), "the keys go last")
		w.released = append(w.released, id)
		return w.releaseErr
	}
	deps.Sleep = func(_ context.Context, d time.Duration) error {
		w.clock = w.clock.Add(d)
		if w.onSleep != nil {
			w.onSleep()
		}
		return nil
	}
	return deps
}

func (w *wakeWorld) file(name string) string { return filepath.Join(w.dir, name) }

// check writes the check's report on the world as it is now.
func (w *wakeWorld) check() {
	var out, errOut bytes.Buffer
	gomega.Expect(flaggedtriage.Run(context.Background(), []string{"--json"}, &out, &errOut, w.wakeDeps())).To(gomega.Equal(0))
	gomega.Expect(os.WriteFile(w.file("check"), out.Bytes(), 0o600)).To(gomega.Succeed())
	w.checked = true
}

func (w *wakeWorld) argv(args ...string) []string {
	if !w.checked {
		w.check()
	}
	argv := []string{"wake", "--check", w.file("check"), "--row", "1", "--outcomes", w.file("outcomes")}
	if w.readings != "" {
		gomega.Expect(os.WriteFile(w.file("readings"), []byte(w.readings), 0o600)).To(gomega.Succeed())
		argv = append(argv, "--readings", w.file("readings"))
	}
	return append(argv, args...)
}

func (w *wakeWorld) wake(args ...string) (int, string, string) {
	argv := w.argv(args...)
	var out, errOut bytes.Buffer
	code := flaggedtriage.Run(context.Background(), argv, &out, &errOut, w.wakeDeps())
	return code, strings.TrimSpace(out.String()), errOut.String()
}

func (w *wakeWorld) outcome() map[string]any {
	raw, err := os.ReadFile(w.file("outcomes"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	var last map[string]any
	gomega.Expect(json.Unmarshal([]byte(lines[len(lines)-1]), &last)).To(gomega.Succeed())
	return last
}

func (w *wakeWorld) startSession(at time.Time) {
	w.sessions = live("busy", time.Second)
	state := w.sessions[sid]
	state.StartedAt = at
	w.sessions[sid] = state
}

var _ = ginkgo.Describe("wake refusals", func() {
	ginkgo.DescribeTable("write nothing and exit 3",
		func(setup func(w *wakeWorld), want string, args ...string) {
			w := newWake(past, "o/r#2", wakeBody)
			w.prs = map[string]map[string]any{"o/r#2": {"state": "MERGED"}}
			if len(args) == 0 {
				w.check()
			} else {
				w.readings = "1 | should-run | the file is here |"
				w.write(strings.NewReplacer(past, future, "o/r#2", args[0]).Replace(w.text()))
				w.setPage(func(p *pkg.VaultWaitPage) { p.DeferDate, p.ParkEvent = future, args[0] })
				w.check()
			}
			setup(w)
			before := w.text()
			code, out, _ := w.wake()
			gomega.Expect(out).To(gomega.HavePrefix("refused: "))
			gomega.Expect(out).To(gomega.ContainSubstring(want))
			gomega.Expect(code).To(gomega.Equal(3))
			gomega.Expect(w.text()).To(gomega.Equal(before))
			gomega.Expect(w.calls).To(gomega.BeEmpty())
			gomega.Expect(w.released).To(gomega.BeEmpty())
			gomega.Expect(w.outcome()["result"]).To(gomega.Equal("refused"))
		},
		ginkgo.Entry("verified wait", func(w *wakeWorld) {
			w.pages["task:T"] = parked("24 h window closes 2026-12-28T08:00:00Z").pages["task:T"]
		}, "reason-verified"),
		ginkgo.Entry("needs reading by now, decided by the check", func(w *wakeWorld) {
			w.pages["task:T"] = parked("Jana hands it over").pages["task:T"]
		}, "could-not-verify: needs reading"),
		ginkgo.Entry("needs reading and nobody read it", func(w *wakeWorld) { w.readings = "" },
			"did not say should-run", jana),
		ginkgo.Entry("the reader found it still waiting", func(w *wakeWorld) {
			w.readings = "1 | reason-verified | Jana has not answered |"
		}, "did not say should-run", jana),
		ginkgo.Entry("the page changed after it was read", func(w *wakeWorld) {
			w.setPage(func(p *pkg.VaultWaitPage) { p.Body += "- [ ] new\n" })
			w.write(w.text() + "- [ ] new\n")
		}, "page changed", jana),
		ginkgo.Entry("failed probe despite a reader", func(w *wakeWorld) { w.pageErr = errDown },
			"page could not be read", jana),
		ginkgo.Entry("live session", func(w *wakeWorld) { w.sessions = live("idle", time.Hour) }, "session is live (idle)"),
		ginkgo.Entry("session hold", func(w *wakeWorld) { w.holds = map[string]string{sid: "mine"} }, "held by the operator"),
		ginkgo.Entry("session hold on a read row", func(w *wakeWorld) {
			w.holds = map[string]string{sid: "mine"}
		}, "held by the operator", jana),
		ginkgo.Entry("status hold", func(w *wakeWorld) { w.setPage(func(p *pkg.VaultWaitPage) { p.Status = "hold" }) }, "operator hold"),
		ginkgo.Entry("completed", func(w *wakeWorld) { w.setPage(func(p *pkg.VaultWaitPage) { p.Status = "completed" }) }, "already completed"),
		ginkgo.Entry("aborted", func(w *wakeWorld) { w.setPage(func(p *pkg.VaultWaitPage) { p.Status = "aborted" }) }, "already aborted"),
		ginkgo.Entry("flag off", func(w *wakeWorld) { w.setPage(func(p *pkg.VaultWaitPage) { p.Flagged = false }) }, "flag is not on"),
		ginkgo.Entry("agent flag", func(w *wakeWorld) { w.rows[0]["flag_set_by"] = "agent" }, "not by the operator"),
		ginkgo.Entry("not in the census", func(w *wakeWorld) { w.rows[0]["flag_set_by"] = "" }, "not flagged in the census"),
		ginkgo.Entry("recently spawned", func(w *wakeWorld) { w.rows[0]["reason"] = "recently-spawned" }, "holds it as"),
		ginkgo.Entry("recently spawned on a read row", func(w *wakeWorld) {
			w.rows[0]["reason"] = "recently-spawned"
		}, "holds it as", jana),
		ginkgo.Entry("session not proven absent", func(w *wakeWorld) { w.rows[0]["reason"] = "not-absent" }, "holds it as"),
		ginkgo.Entry("census and page name different sessions", func(w *wakeWorld) { w.rows[0]["session_id"] = "other" }, "session changed"),
		ginkgo.Entry("census and page name different sessions, read row", func(w *wakeWorld) {
			w.rows[0]["session_id"] = ""
		}, "session changed", jana),
		ginkgo.Entry("open row without a session", func(w *wakeWorld) {
			w.rows[0]["session_id"], w.rows[0]["reason"] = "", ""
			w.setPage(func(p *pkg.VaultWaitPage) { p.SessionID = "" })
			w.write(strings.Replace(w.text(), "claude_session_id: "+sid+"\n", "", 1))
		}, "the daemon may have just opened it"),
		ginkgo.Entry("index behind the page's session", func(w *wakeWorld) {
			w.write(strings.Replace(w.text(), sid, "other", 1))
		}, "page changed"),
		ginkgo.Entry("open card", func(w *wakeWorld) { w.openCards = []map[string]any{openCard()} }, "open question"),
		ginkgo.Entry("recurring, its date still ahead", func(w *wakeWorld) {
			w.setPage(func(p *pkg.VaultWaitPage) { p.DeferDate, p.Recurring = future, "weekly" })
			w.check()
		}, "schedule date"),
		ginkgo.Entry("index behind the page's blocker", func(w *wakeWorld) {
			w.write(strings.Replace(w.text(), "claude_session_id", "blocked_by: [[[B]]]\nclaude_session_id", 1))
		}, "page changed"),
		ginkgo.Entry("index behind the page's park_event", func(w *wakeWorld) {
			w.write(strings.Replace(w.text(), "park_event: o/r#2", "park_event: Jana signs", 1))
		}, "page changed"),
		ginkgo.Entry("index behind the page's recurring", func(w *wakeWorld) {
			w.write(strings.Replace(w.text(), "claude_session_id", "recurring: weekly\nclaude_session_id", 1))
		}, "page changed"),
		ginkgo.Entry("text added above the indexed body", func(w *wakeWorld) {
			w.write(strings.Replace(w.text(), "---\n# Success", "---\nnew line\n# Success", 1))
		}, "page changed"),
		ginkgo.Entry("future schedule date", func(w *wakeWorld) {
			w.setPage(func(p *pkg.VaultWaitPage) { p.DeferDate, p.CreatedBy = future, "recurring-task-creator" })
			w.check()
		}, "schedule date"),
		ginkgo.Entry("index behind the page's body", func(w *wakeWorld) {
			w.write(w.text() + "- [ ] new\n")
		}, "page changed"),
		ginkgo.Entry("index behind the page's status", func(w *wakeWorld) {
			w.write(strings.Replace(w.text(), "status: in_progress", "status: hold", 1))
		}, "page changed"),
		ginkgo.Entry("index behind the page's defer_date", func(w *wakeWorld) {
			w.write(strings.Replace(w.text(), past, future, 1))
		}, "page changed"),
	)
	ginkgo.DescribeTable("a churn hold ends only on an entry the daemon reads",
		func(heading, reason string, want int) {
			w := newWake("", "", heading+"\n\n- 2026-12-21 a\n")
			w.readings = "1 | should-run | go |"
			w.rows[0]["reason"] = reason
			code, out, errOut := w.wake()
			gomega.Expect(code).To(gomega.Equal(want), out+errOut)
		},
		ginkgo.Entry("its own heading", "# Progress", "resume-churn", 4),
		ginkgo.Entry("a deeper one", "## Progress", "resume-churn", 3),
		ginkgo.Entry("a deeper one, stalled", "## Progress", "progress-stalled", 3),
		ginkgo.Entry("a deeper one, no churn", "## Progress", "held-no-park", 4),
	)
	ginkgo.It("refuses when the page changes during the check", func() {
		w := newWake(past, "", wakeBody)
		edited := w.text() + "- [[Y]]\n"
		w.onHold = func() { w.write(edited) }
		code, out, _ := w.wake()
		gomega.Expect(code).To(gomega.Equal(3))
		gomega.Expect(out).To(gomega.ContainSubstring("page changed"))
		gomega.Expect(w.text()).To(gomega.Equal(edited))
		gomega.Expect(w.calls).To(gomega.BeEmpty())
	})
	ginkgo.DescribeTable("a bad call or run file changes nothing",
		func(code int, want string, change func(w *wakeWorld), args ...string) {
			w := newWake(future, jana, wakeBody)
			w.readings = "1 | should-run | here |"
			w.check()
			change(w)
			before := w.text()
			got, _, errOut := w.wake(args...)
			gomega.Expect(got).To(gomega.Equal(code), errOut)
			gomega.Expect(errOut).To(gomega.ContainSubstring(want))
			gomega.Expect(w.text()).To(gomega.Equal(before))
		},
		ginkgo.Entry("row 0", 2, "usage", func(*wakeWorld) {}, "--row", "0"),
		ginkgo.Entry("the old flags", 2, "usage", func(*wakeWorld) {}, "--name", "T"),
		ginkgo.Entry("no such row", 1, "no row 2", func(*wakeWorld) {}, "--row", "2"),
		ginkgo.Entry("a check over an hour old", 1, "run it again", func(w *wakeWorld) { w.clock = now.Add(61 * time.Minute) }),
		ginkgo.Entry("a check from the future", 1, "run it again", func(w *wakeWorld) { w.clock = now.Add(-time.Hour) }),
		ginkgo.Entry("no report", 1, "no flagged-triage report", func(w *wakeWorld) {
			gomega.Expect(os.WriteFile(w.file("check"), []byte("{}"), 0o600)).To(gomega.Succeed())
		}),
		ginkgo.Entry("unknown row read", 1, "no such row", func(w *wakeWorld) { w.readings = "7 | should-run | x |" }),
		ginkgo.Entry("unknown verdict", 1, "not a reader's verdict", func(w *wakeWorld) { w.readings = "1 | running | x |" }),
		ginkgo.Entry("read twice", 1, "line 2", func(w *wakeWorld) { w.readings += "\n1 | reason-verified | y |" }),
		ginkgo.Entry("no reason", 1, "no reason", func(w *wakeWorld) { w.readings = "1 | should-run | |" }),
		ginkgo.Entry("question missing", 1, "no question", func(w *wakeWorld) { w.readings = "1 | needs-operator | x" }),
		ginkgo.Entry("a decided row read", 1, "decided this row", func(w *wakeWorld) {
			w.setPage(func(p *pkg.VaultWaitPage) { p.DeferDate, p.ParkEvent = past, "" })
			w.check()
		}),
	)
})

func (w *wakeWorld) setPage(change func(page *pkg.VaultWaitPage)) {
	page := w.pages["task:T"]
	change(&page)
	w.pages["task:T"] = page
}

var _ = ginkgo.Describe("wake writes", func() {
	ginkgo.It("adds one entry, clears the two keys and touches no other byte", func() {
		w := newWake(past, "o/r#2", wakeBody)
		w.prs = map[string]map[string]any{"o/r#2": {"state": "MERGED"}}
		before := w.text()
		code, out, _ := w.wake()
		gomega.Expect(code).To(gomega.Equal(4), out)
		entry := entryHead + "defer_date is past. Was parked until " + past + " on: o/r#2.\n"
		after := w.text()
		gomega.Expect(after).To(gomega.ContainSubstring("  more\n" + entry + "\n# Related"))
		restored := strings.Replace(after, entry, "", 1)
		restored = strings.Replace(restored, "flag: true", "defer_date: "+past+"\nflag: true", 1)
		restored = strings.Replace(restored, "status: in", "park_event: o/r#2\nstatus: in", 1)
		gomega.Expect(restored).To(gomega.Equal(before))
		gomega.Expect(w.calls).To(gomega.Equal([]string{"clear defer_date", "clear park_event"}))
		gomega.Expect(w.released).To(gomega.Equal([]string{sid}))
		info, err := os.Stat(w.path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(info.Mode().Perm()).To(gomega.Equal(os.FileMode(0o640)))
	})
	ginkgo.DescribeTable("the entry goes where the page appends",
		func(body, want string) {
			w := newWake("", "", body)
			w.readings = "1 | should-run | go |"
			_, _, _ = w.wake()
			gomega.Expect(w.calls).To(gomega.BeEmpty())
			_, after, _ := strings.Cut(w.text(), "\n---\n")
			gomega.Expect(after).To(gomega.Equal(strings.ReplaceAll(want, "ENTRY", entryHead+"go.")))
		},
		ginkgo.Entry("oldest first", "# Progress\n\n- 2026-12-21 a\n- 2026-12-22 b\n",
			"# Progress\n\n- 2026-12-21 a\n- 2026-12-22 b\nENTRY\n"),
		ginkgo.Entry("newest first", "# Progress\n\n- 2026-12-22 b\n- 2026-12-21 a\n",
			"# Progress\n\nENTRY\n- 2026-12-22 b\n- 2026-12-21 a\n"),
		ginkgo.Entry("no final newline", "# Progress\n- 2026-12-21 a", "# Progress\n- 2026-12-21 a\nENTRY\n"),
		ginkgo.Entry("deeper heading, next section kept", "## Progress\n- 2026-12-21 a\n### Sub\nx\n\n## Next\ny\n",
			"## Progress\n- 2026-12-21 a\n### Sub\nx\nENTRY\n\n## Next\ny\n"),
		ginkgo.Entry("a fenced comment is no heading", "# Progress\n- 2026-12-21 a\n```\n# Next\n- 2026-12-01 x\n```\n",
			"# Progress\n- 2026-12-21 a\n```\n# Next\n- 2026-12-01 x\n```\nENTRY\n"),
		ginkgo.Entry("an inline fence opens none", "# Progress\n- 2026-12-21 a\n```x```\n\n# Next\n```\ny\n```\n",
			"# Progress\n- 2026-12-21 a\n```x```\nENTRY\n\n# Next\n```\ny\n```\n"),
		ginkgo.Entry("a tilde line inside a backtick fence", "# Progress\n- 2026-12-21 a\n```\n~~~\n```\n\n# Next\n",
			"# Progress\n- 2026-12-21 a\n```\n~~~\n```\nENTRY\n\n# Next\n"),
		ginkgo.Entry("a fence nobody closed", "# Tasks\n```\n# Progress\n- 2026-12-21 a\n",
			"# Tasks\n```\n# Progress\n- 2026-12-21 a\nENTRY\n"),
		ginkgo.Entry("dated subheads", "# Progress\n## 2026-12-22\n- b\n## 2026-12-21\n- a\n\n# Next\n",
			"# Progress\n## 2026-12-22\nENTRY\n- b\n## 2026-12-21\n- a\n\n# Next\n"),
		ginkgo.Entry("empty section", "# Progress\n\n# Next\n", "# Progress\nENTRY\n\n# Next\n"),
		ginkgo.Entry("no section", "# Tasks\n- [ ] x", "# Tasks\n- [ ] x\n\n# Progress\n\nENTRY\n"),
	)
	ginkgo.It("keeps foreign text on one harmless line", func() {
		w := newWake("", "", "# Progress\n")
		w.readings = "1 | should-run | # done - [x] SC1 <!-- hide %% x' $(id) |"
		_, _, _ = w.wake()
		gomega.Expect(w.text()).To(gomega.HaveSuffix(
			"# Progress\n" + entryHead + "done - [x] SC1 <! -- hide % % x' $(id).\n"))
	})
	ginkgo.It("changes nothing else when the entry cannot be written", func() {
		w := newWake(past, "", wakeBody)
		before := w.text()
		w.park("T", sid)
		argv := w.argv()
		gomega.Expect(os.WriteFile(w.file("outcomes"), nil, 0o600)).To(gomega.Succeed())
		gomega.Expect(os.Chmod(w.dir, 0o500)).To(gomega.Succeed())
		ginkgo.DeferCleanup(os.Chmod, w.dir, os.FileMode(0o700))
		var out, errOut bytes.Buffer
		gomega.Expect(flaggedtriage.Run(context.Background(), argv, &out, &errOut, w.wakeDeps())).To(gomega.Equal(1))
		gomega.Expect(out.String()).To(gomega.BeEmpty())
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("write progress entry"))
		gomega.Expect(w.text()).To(gomega.Equal(before))
		gomega.Expect(w.calls).To(gomega.BeEmpty())
		gomega.Expect(w.members()).To(gomega.HaveLen(1))
	})
	ginkgo.It("leaves defer_date alone when the closer's park cannot be released", func() {
		w := newWake(past, "", wakeBody)
		w.releaseErr = errDown
		code, out, errOut := w.wake()
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(out).To(gomega.BeEmpty())
		gomega.Expect(errOut).To(gomega.ContainSubstring("closer park not released"))
		gomega.Expect(w.calls).To(gomega.BeEmpty())
		gomega.Expect(w.text()).To(gomega.ContainSubstring("defer_date: " + past))
	})
	ginkgo.It("releases through the daemon's own state directory", func() {
		w := newWake(past, "", wakeBody)
		state := filepath.Join(w.dir, "state")
		ginkgo.GinkgoT().Setenv(pkg.StateDirEnv, state)
		events := filepath.Join(state, "sessions", sid)
		gomega.Expect(os.MkdirAll(events, 0o700)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(events, "events.jsonl"), []byte(
			`{"type":"assistant","message":{"content":[{"type":"text","text":"⏰ Ends: 2027-01-01T09:00:00Z"}]}}`+"\n",
		), 0o600)).To(gomega.Succeed())
		deps := w.wakeDeps()
		deps.ReleasePark = nil
		var out, errOut bytes.Buffer
		code := flaggedtriage.Run(context.Background(), w.argv(), &out, &errOut, deps)
		gomega.Expect(code).To(gomega.Equal(4), errOut.String())
		baseline := pkg.NewParkedStore(filepath.Join(state, "parked")).Load(context.Background(), "release:"+sid)
		gomega.Expect(baseline).NotTo(gomega.BeNil())
		gomega.Expect(baseline.Class).To(gomega.Equal(pkg.ParkedUntil))
		gomega.Expect(baseline.Released.Equal(now)).To(gomega.BeTrue())
	})
	ginkgo.It("gives up on a vault-cli that hangs, and says which step", func() {
		w := newWake(past, "", wakeBody)
		deps := w.wakeDeps()
		deps.ProbeTimeout = 50 * time.Millisecond
		deps.Park = func(context.Context) (*parkevent.Deps, error) {
			return &parkevent.Deps{Store: w.store(), VaultCLI: func(ctx context.Context, args ...string) (string, string, int, error) {
				if args[1] == "clear" {
					<-ctx.Done()
					return "", "", -1, nil
				}
				return w.cli(ctx, args...)
			}}, nil
		}
		start := time.Now()
		var out, errOut bytes.Buffer
		code := flaggedtriage.Run(context.Background(), w.argv(), &out, &errOut, deps)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("defer_date not cleared"))
		gomega.Expect(time.Since(start)).To(gomega.BeNumerically("<", 5*time.Second))
	})
	ginkgo.It("reports a park it could not clear", func() {
		w := newWake(past, "", wakeBody)
		w.failClear = true
		code, _, errOut := w.wake()
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(errOut).To(gomega.ContainSubstring("defer_date not cleared"))
		gomega.Expect(errOut).To(gomega.ContainSubstring("disk full"))
		gomega.Expect(w.calls).To(gomega.Equal([]string{"clear defer_date"}))
	})
	ginkgo.It("wakes a row a reader decided", func() {
		w := newWake(future, jana, wakeBody)
		w.readings = "1 | should-run | file is here |"
		code, _, _ := w.wake()
		gomega.Expect(code).To(gomega.Equal(4))
		gomega.Expect(w.calls).To(gomega.HaveLen(2))
	})
	ginkgo.It("ends the waits before it", func() {
		w := newWake(past, "", "# Progress\n- 2026-12-23 — waiting for o/r#1\n")
		_, _, _ = w.wake()
		_, body, _ := strings.Cut(w.text(), "\n---\n")
		w.prs = map[string]map[string]any{"o/r#1": openPR("MERGEABLE", "SUCCESS")}
		w.pages["task:T"] = one(pkg.VaultWaitPage{Body: body}).pages["task:T"]
		gomega.Expect(only(w.world).Verdict).To(gomega.Equal(flaggedtriage.CouldNotVerify))
	})
	ginkgo.It("the check itself never writes", func() {
		w := newWake(past, "", wakeBody)
		w.park("T", sid)
		before := w.text()
		deps := w.wakeDeps()
		deps.Park = func(context.Context) (*parkevent.Deps, error) {
			ginkgo.Fail("the check opened the park store")
			return nil, errDown
		}
		var out, errOut bytes.Buffer
		gomega.Expect(flaggedtriage.Run(context.Background(), []string{"--json"}, &out, &errOut, deps)).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.ContainSubstring(`"should-run": 1`))
		gomega.Expect(w.text()).To(gomega.Equal(before))
		gomega.Expect(w.members()).To(gomega.HaveLen(1))
	})
})

// park registers a future watch with the given task → session members.
func (w *wakeWorld) park(pairs ...string) {
	watch := &parkevent.Watch{Event: "e", RecheckAt: future, CreatedAt: past, Tasks: map[string]string{}, Subject: "task:T"}
	slug, err := parkevent.Slugify(watch.Event)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	watch.Slug = slug
	for i := 0; i < len(pairs); i += 2 {
		watch.Sessions = append(watch.Sessions, pairs[i+1])
		watch.Tasks[pairs[i+1]] = pairs[i]
	}
	_, err = w.store().Write(context.Background(), watch.Event, watch)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
}

func (w *wakeWorld) members() []string {
	records, corrupt := w.store().All()
	gomega.Expect(corrupt).To(gomega.BeEmpty())
	var sessions []string
	for _, record := range records {
		sessions = append(sessions, record.Sessions...)
	}
	return sessions
}

var _ = ginkgo.Describe("wake park watches", func() {
	ginkgo.It("releases a future watch with the park", func() {
		w := newWake(past, "", wakeBody)
		w.park("T", sid)
		code, _, _ := w.wake()
		gomega.Expect(code).To(gomega.Equal(4))
		gomega.Expect(w.members()).To(gomega.BeEmpty())
	})
	ginkgo.It("leaves another task's membership in a shared watch", func() {
		w := newWake(past, "", wakeBody)
		w.park("T", sid, "Other", "other-session")
		_, _, _ = w.wake()
		gomega.Expect(w.members()).To(gomega.Equal([]string{"other-session"}))
	})
	ginkgo.It("leaves the same title under another session, it may be another vault's", func() {
		w := newWake(past, "", wakeBody)
		w.park("T", sid, "T", "namesake-session")
		_, _, _ = w.wake()
		gomega.Expect(w.members()).To(gomega.Equal([]string{"namesake-session"}))
	})
	ginkgo.It("writes nothing when the watch store is unreadable", func() {
		w := newWake(past, "", wakeBody)
		before := w.text()
		gomega.Expect(os.WriteFile(w.store().Dir, nil, 0o600)).To(gomega.Succeed())
		code, _, errOut := w.wake()
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(errOut).To(gomega.ContainSubstring("park watch"))
		gomega.Expect(w.text()).To(gomega.Equal(before))
	})
})

var _ = ginkgo.Describe("wake waits for the session", func() {
	ginkgo.It("reports the session that started after the write", func() {
		w := newWake(past, "", wakeBody)
		w.onSleep = func() {
			if w.clock.Sub(now) >= 20*time.Second {
				w.startSession(w.clock)
			}
		}
		code, out, _ := w.wake()
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(out).To(gomega.Equal("opened: " + sid))
		gomega.Expect(w.clock.Sub(now)).To(gomega.Equal(20 * time.Second))
	})
	ginkgo.DescribeTable("gives up at the timeout with the census reason",
		func(startedAt time.Time) {
			w := newWake(past, "", wakeBody)
			w.onSleep = func() {
				w.rows[0]["reason"] = "caps refused"
				w.startSession(startedAt)
			}
			code, out, _ := w.wake("--timeout", "12s")
			gomega.Expect(code).To(gomega.Equal(4))
			gomega.Expect(out).To(gomega.Equal("pending: caps refused"))
			gomega.Expect(w.clock.Sub(now)).To(gomega.Equal(12 * time.Second))
		},
		ginkgo.Entry("a session older than the write does not count", now.Add(-time.Second)),
		ginkgo.Entry("nor does one with an unknown start", time.Time{}),
	)
	ginkgo.DescribeTable("says when the closer's park still holds the row",
		func(reason string) {
			w := newWake(past, "", wakeBody)
			w.onSleep = func() { w.rows[0]["reason"] = reason }
			code, out, _ := w.wake("--timeout", "10s")
			gomega.Expect(code).To(gomega.Equal(4))
			gomega.Expect(out).To(gomega.Equal("pending: " + reason + " (the release of the closer's park did not take)"))
		},
		ginkgo.Entry("deadline", "parked-until"),
		ginkgo.Entry("no declaration", "held-no-park"),
	)
	ginkgo.It("keeps polling through a failed census read", func() {
		w := newWake(past, "", wakeBody)
		w.onSleep = func() { w.censusErr = errDown }
		code, out, _ := w.wake("--timeout", "10s")
		gomega.Expect(code).To(gomega.Equal(4))
		gomega.Expect(out).To(gomega.HavePrefix("pending: read openable census"))
	})
})

var _ = ginkgo.Describe("wake continues after a failure", func() {
	failed := func() *wakeWorld {
		w := newWake(past, jana, wakeBody)
		w.readings = "1 | should-run | here |"
		w.failClear = true
		code, _, errOut := w.wake()
		gomega.Expect(code).To(gomega.Equal(1), errOut)
		gomega.Expect(w.outcome()["result"]).To(gomega.Equal("failed"))
		w.failClear, w.calls = false, nil
		return w
	}
	ginkgo.It("clears what is left and writes no second entry", func() {
		w := failed()
		code, out, errOut := w.wake()
		gomega.Expect(code).To(gomega.Equal(4), out+errOut)
		gomega.Expect(strings.Count(w.text(), entryHead)).To(gomega.Equal(1))
		gomega.Expect(w.calls).To(gomega.Equal([]string{"clear defer_date", "clear park_event"}))
		gomega.Expect(w.outcome()["result"]).To(gomega.Equal("pending"))
	})
	ginkgo.It("continues a wake that was killed after its entry", func() {
		w := failed()
		raw, err := os.ReadFile(w.file("outcomes"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		first, _, _ := strings.Cut(string(raw), "\n")
		gomega.Expect(first).To(gomega.ContainSubstring(`"result":"started"`))
		gomega.Expect(os.WriteFile(w.file("outcomes"), []byte(first+"\n"), 0o600)).To(gomega.Succeed())
		code, _, _ := w.wake()
		gomega.Expect(code).To(gomega.Equal(4))
		gomega.Expect(strings.Count(w.text(), entryHead)).To(gomega.Equal(1))
	})
	ginkgo.It("starts over when it was killed before the page was written", func() {
		w := newWake(past, "", wakeBody)
		w.check()
		gomega.Expect(os.WriteFile(w.file("outcomes"), []byte(`{"row":1,"checked_at":"2026-12-23T12:00:00Z",`+
			`"page":"v/task/T","result":"started","entry":"- x"}`+"\n"), 0o600)).To(gomega.Succeed())
		code, _, errOut := w.wake()
		gomega.Expect(code).To(gomega.Equal(4), errOut)
		gomega.Expect(strings.Count(w.text(), entryHead)).To(gomega.Equal(1))
	})
	ginkgo.It("still continues after a read that failed in between", func() {
		w := failed()
		w.censusErr = errDown
		code, _, _ := w.wake()
		gomega.Expect(code).To(gomega.Equal(1))
		w.censusErr = nil
		code, out, errOut := w.wake()
		gomega.Expect(code).To(gomega.Equal(4), out+errOut)
	})
	ginkgo.It("continues a row whose blockers are done", func() {
		w := newWake("", "", wakeBody)
		w.setPage(func(p *pkg.VaultWaitPage) {
			p.DeferDate, p.BlockedBy, p.ParkEvent = past, []string{"[[B]]", "[[C]]"}, "[[B]]"
		})
		for _, name := range []string{"task:B", "task:C"} {
			w.pages[name] = pkg.VaultWaitPage{Status: "completed"}
		}
		w.write(strings.Replace(w.text(), "flag: true",
			"blocked_by: [[[B]] [[C]]]\ndefer_date: "+past+"\npark_event: [[B]]\nflag: true", 1))
		w.failClear = true
		code, out, _ := w.wake()
		gomega.Expect(code).To(gomega.Equal(1), out)
		w.failClear, w.calls = false, nil
		code, out, errOut := w.wake()
		gomega.Expect(code).To(gomega.Equal(4), out+errOut)
	})
	ginkgo.It("wakes a fresh page whose flag is spelled yes", func() {
		w := newWake(past, jana, wakeBody)
		w.write(strings.Replace(w.text(), "flag: true", "flag: yes", 1))
		w.readings = "1 | should-run | here |"
		code, out, errOut := w.wake()
		gomega.Expect(code).To(gomega.Equal(4), out+errOut)
	})
	ginkgo.It("continues after a refusal once the blocker is gone", func() {
		w := failed()
		w.holds = map[string]string{sid: "mine"}
		code, _, _ := w.wake()
		gomega.Expect(code).To(gomega.Equal(3))
		w.holds = nil
		code, out, errOut := w.wake()
		gomega.Expect(code).To(gomega.Equal(4), out+errOut)
		gomega.Expect(strings.Count(w.text(), entryHead)).To(gomega.Equal(1))
	})
	ginkgo.It("continues a page whose flag is spelled yes", func() {
		w := failed()
		w.write(strings.Replace(w.text(), "flag: true", "flag: yes", 1))
		code, out, errOut := w.wake()
		gomega.Expect(code).To(gomega.Equal(4), out+errOut)
	})
	ginkgo.It("keeps the continuation when the page cannot be read on a resume", func() {
		w := failed()
		gomega.Expect(os.Remove(w.path)).To(gomega.Succeed())
		code, _, _ := w.wake()
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(w.outcome()["entry"]).NotTo(gomega.BeEmpty())
	})
	ginkgo.It("reports a session that started meanwhile", func() {
		w := failed()
		w.startSession(now.Add(time.Second))
		code, out, _ := w.wake()
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(out).To(gomega.Equal("opened: " + sid))
		gomega.Expect(w.calls).To(gomega.BeEmpty())
	})
	ginkgo.DescribeTable("but not past anything that forbids a wake",
		func(change func(w *wakeWorld), want string) {
			w := failed()
			change(w)
			before := w.text()
			code, out, errOut := w.wake()
			gomega.Expect(code).To(gomega.Equal(3), errOut)
			gomega.Expect(out).To(gomega.ContainSubstring(want))
			gomega.Expect(w.text()).To(gomega.Equal(before))
			gomega.Expect(w.calls).To(gomega.BeEmpty())
			gomega.Expect(w.outcome()["entry"]).NotTo(gomega.BeEmpty())
		},
		ginkgo.Entry("hold", func(w *wakeWorld) { w.holds = map[string]string{sid: "mine"} }, "held by the operator"),
		ginkgo.Entry("older live session", func(w *wakeWorld) { w.sessions = live("idle", time.Hour) }, "session is live"),
		ginkgo.Entry("open card", func(w *wakeWorld) { w.openCards = []map[string]any{openCard()} }, "open question"),
		ginkgo.Entry("not flagged any more", func(w *wakeWorld) { w.rows[0]["flag_set_by"] = "" }, "not flagged"),
		ginkgo.Entry("status hold", func(w *wakeWorld) {
			w.write(strings.Replace(w.text(), "status: in_progress", "status: hold", 1))
		}, "page changed"),
		ginkgo.Entry("a new date", func(w *wakeWorld) { w.write(strings.Replace(w.text(), past, future, 1)) }, "page changed"),
		ginkgo.Entry("a new park_event", func(w *wakeWorld) {
			w.write(strings.Replace(w.text(), "park_event: "+jana, "park_event: Bob signs", 1))
		}, "page changed"),
		ginkgo.Entry("a new blocker", func(w *wakeWorld) {
			w.write(strings.Replace(w.text(), "status:", "blocked_by: [[[B]]]\nstatus:", 1))
		}, "page changed"),
		ginkgo.Entry("a note was added", func(w *wakeWorld) {
			w.write(strings.Replace(w.text(), "\n# Related", "- do not run, waiting for Bob\n\n# Related", 1))
		}, "page changed"),
		ginkgo.Entry("the entry was removed", func(w *wakeWorld) {
			w.write(strings.Replace(w.text(), entryHead, "- x ", 1))
		}, "page changed"),
	)
})

var _ = ginkgo.Describe("wake and a defer_date that comes back", func() {
	setBack := func(date string, times int) *wakeWorld {
		w := newWake(past, "", wakeBody)
		w.onSleep = func() {
			if times > 0 {
				times--
				w.write(strings.Replace(w.text(), "flag: true", "defer_date: "+date+"\nflag: true", 1))
			}
		}
		return w
	}
	ginkgo.It("clears the daemon's own late write once", func() {
		w := setBack(past, 1)
		_, out, _ := w.wake("--timeout", "20s")
		gomega.Expect(out).NotTo(gomega.ContainSubstring("set again"))
		gomega.Expect(w.text()).NotTo(gomega.ContainSubstring("defer_date: "))
	})
	ginkgo.It("says so when it returns again", func() {
		w := setBack(past, 2)
		_, out, _ := w.wake("--timeout", "20s")
		gomega.Expect(out).To(gomega.ContainSubstring("defer_date was set again to " + past))
	})
	ginkgo.It("leaves a date alone that is set before the clear", func() {
		w := newWake(past, "", wakeBody)
		deps := w.wakeDeps()
		deps.ReleasePark = func(context.Context, string, time.Time) error {
			w.write(strings.Replace(w.text(), past, future, 1))
			return nil
		}
		var out, errOut bytes.Buffer
		gomega.Expect(flaggedtriage.Run(context.Background(), w.argv(), &out, &errOut, deps)).To(gomega.Equal(1))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("was left alone"))
		gomega.Expect(w.calls).To(gomega.BeEmpty())
		gomega.Expect(w.text()).To(gomega.ContainSubstring("defer_date: " + future))
	})
	ginkgo.It("keeps a date somebody else chose", func() {
		w := setBack(future, 1)
		_, out, _ := w.wake("--timeout", "20s")
		gomega.Expect(out).To(gomega.ContainSubstring("defer_date was set again to " + future))
		gomega.Expect(w.text()).To(gomega.ContainSubstring("defer_date: " + future))
	})
})

var _ = ginkgo.Describe("wake keeps the page's file as it is", func() {
	ginkgo.It("writes through a symlink", func() {
		w := newWake(past, "", wakeBody)
		target := w.file("real.md")
		gomega.Expect(os.Rename(w.path, target)).To(gomega.Succeed())
		gomega.Expect(os.Symlink(target, w.path)).To(gomega.Succeed())
		code, _, errOut := w.wake()
		gomega.Expect(code).To(gomega.Equal(4), errOut)
		info, err := os.Lstat(w.path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(info.Mode() & os.ModeSymlink).NotTo(gomega.BeZero())
		raw, err := os.ReadFile(target)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(string(raw)).To(gomega.ContainSubstring(entryHead))
	})
	ginkgo.It("ends its line the way the page does", func() {
		w := newWake("", "", "# Progress\n- 2026-12-21 a\n")
		w.readings = "1 | should-run | go |"
		w.check()
		w.write(strings.ReplaceAll(w.text(), "\n", "\r\n"))
		code, _, errOut := w.wake()
		gomega.Expect(code).To(gomega.Equal(4), errOut)
		gomega.Expect(strings.Count(w.text(), "\n")).To(gomega.Equal(strings.Count(w.text(), "\r\n")))
	})
})
