// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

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
	// onSleep runs at each poll wait; onHold when the hold store is read, which is
	// the last step of the evaluation.
	onSleep func()
	onHold  func()
	// released records the sessions whose closer park was released, with the
	// vault-cli writes made before.
	released   []string
	releaseErr error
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
		for _, line := range strings.Split(w.text(), "\n") {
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

func (w *wakeWorld) wake(args ...string) (int, string, string) {
	argv := append([]string{"wake", "--vault", "v", "--kind", "task", "--name", "T"}, args...)
	var out, errOut bytes.Buffer
	code := flaggedtriage.Run(context.Background(), argv, &out, &errOut, w.wakeDeps())
	return code, strings.TrimSpace(out.String()), errOut.String()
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
			setup(w)
			before := w.text()
			code, out, _ := w.wake(append([]string{"--reason", "PR merged"}, args...)...)
			gomega.Expect(out).To(gomega.HavePrefix("refused: "))
			gomega.Expect(out).To(gomega.ContainSubstring(want))
			gomega.Expect(code).To(gomega.Equal(3))
			gomega.Expect(w.text()).To(gomega.Equal(before))
			gomega.Expect(w.calls).To(gomega.BeEmpty())
			gomega.Expect(w.released).To(gomega.BeEmpty())
		},
		ginkgo.Entry("empty reason", func(*wakeWorld) {}, "--reason is empty", "--reason", " \n "),
		ginkgo.Entry("verified wait", func(w *wakeWorld) {
			w.pages["task:T"] = parked("24 h window closes 2026-12-28T08:00:00Z").pages["task:T"]
		}, "reason-verified"),
		ginkgo.Entry("needs reading without a reader", func(w *wakeWorld) {
			w.pages["task:T"] = parked("Jana hands it over").pages["task:T"]
		}, "could-not-verify: needs reading"),
		ginkgo.Entry("failed probe despite a reader", func(w *wakeWorld) { w.pageErr = errDown },
			"page could not be read", "--accept-reading"),
		ginkgo.Entry("live session", func(w *wakeWorld) { w.sessions = live("idle", time.Hour) }, "session is live (idle)"),
		ginkgo.Entry("session hold", func(w *wakeWorld) { w.holds = map[string]string{sid: "mine"} }, "held by the operator"),
		ginkgo.Entry("session hold on a read row", func(w *wakeWorld) {
			w.pages["task:T"] = parked("Jana hands it over").pages["task:T"]
			w.holds = map[string]string{sid: "mine"}
		}, "held by the operator", "--accept-reading"),
		ginkgo.Entry("status hold", func(w *wakeWorld) { w.setPage(func(p *pkg.VaultWaitPage) { p.Status = "hold" }) }, "operator hold"),
		ginkgo.Entry("completed", func(w *wakeWorld) { w.setPage(func(p *pkg.VaultWaitPage) { p.Status = "completed" }) }, "already completed"),
		ginkgo.Entry("aborted", func(w *wakeWorld) { w.setPage(func(p *pkg.VaultWaitPage) { p.Status = "aborted" }) }, "already aborted"),
		ginkgo.Entry("flag off", func(w *wakeWorld) { w.setPage(func(p *pkg.VaultWaitPage) { p.Flagged = false }) }, "flag is not on"),
		ginkgo.Entry("agent flag", func(w *wakeWorld) { w.rows[0]["flag_set_by"] = "agent" }, "not by the operator"),
		ginkgo.Entry("not in the census", func(w *wakeWorld) { w.rows[0]["flag_set_by"] = "" }, "not flagged in the census"),
		ginkgo.Entry("recently spawned", func(w *wakeWorld) { w.rows[0]["reason"] = "recently-spawned" }, "holds it as"),
		ginkgo.Entry("recently spawned on a read row", func(w *wakeWorld) {
			w.pages["task:T"] = parked("Jana hands it over").pages["task:T"]
			w.rows[0]["reason"] = "recently-spawned"
		}, "holds it as", "--accept-reading"),
		ginkgo.Entry("session not proven absent", func(w *wakeWorld) { w.rows[0]["reason"] = "not-absent" }, "holds it as"),
		ginkgo.Entry("census and page name different sessions", func(w *wakeWorld) { w.rows[0]["session_id"] = "other" }, "session changed"),
		ginkgo.Entry("census and page name different sessions, read row", func(w *wakeWorld) {
			w.pages["task:T"] = parked("Jana hands it over").pages["task:T"]
			w.rows[0]["session_id"] = ""
		}, "session changed", "--accept-reading"),
		ginkgo.Entry("open row without a session", func(w *wakeWorld) {
			w.rows[0]["session_id"], w.rows[0]["reason"] = "", ""
			w.setPage(func(p *pkg.VaultWaitPage) { p.SessionID = "" })
			w.write(strings.Replace(w.text(), "claude_session_id: "+sid+"\n", "", 1))
		}, "the daemon may have just opened it", "--accept-reading"),
		ginkgo.Entry("index behind the page's session", func(w *wakeWorld) {
			w.write(strings.Replace(w.text(), sid, "other", 1))
		}, "page changed"),
		ginkgo.Entry("open card", func(w *wakeWorld) { w.openCards = []map[string]any{openCard()} }, "open question"),
		ginkgo.Entry("recurring", func(w *wakeWorld) { w.setPage(func(p *pkg.VaultWaitPage) { p.Recurring = "weekly" }) }, "recurring"),
		ginkgo.Entry("future schedule date", func(w *wakeWorld) {
			w.setPage(func(p *pkg.VaultWaitPage) { p.DeferDate, p.CreatedBy = future, "recurring-task-creator" })
			w.prs = map[string]map[string]any{"o/r#2": {"state": "MERGED"}}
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
	ginkgo.It("refuses when the page changes during the check", func() {
		w := newWake(past, "", wakeBody)
		edited := w.text() + "- [[Y]]\n"
		w.onHold = func() { w.write(edited) }
		code, out, _ := w.wake("--reason", "done")
		gomega.Expect(code).To(gomega.Equal(3))
		gomega.Expect(out).To(gomega.ContainSubstring("page changed"))
		gomega.Expect(w.text()).To(gomega.Equal(edited))
		gomega.Expect(w.calls).To(gomega.BeEmpty())
	})
	ginkgo.DescribeTable("a bad call is a usage error",
		func(args ...string) {
			var out, errOut bytes.Buffer
			code := flaggedtriage.Run(context.Background(), append([]string{"wake"}, args...), &out, &errOut, (&world{}).deps())
			gomega.Expect(code).To(gomega.Equal(2))
		},
		ginkgo.Entry("no name", "--vault", "v", "--kind", "task", "--reason", "x"),
		ginkgo.Entry("unknown kind", "--vault", "v", "--kind", "page", "--name", "T", "--reason", "x"),
		ginkgo.Entry("unknown flag", "--vault", "v", "--kind", "task", "--name", "T", "--force"),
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
		before := w.text()
		code, out, _ := w.wake("--reason", "o/r#2 merged.")
		gomega.Expect(code).To(gomega.Equal(4), out)
		entry := entryHead + "o/r#2 merged. Was parked until " + past + " on: o/r#2.\n"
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
			_, _, _ = w.wake("--reason", "go")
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
		ginkgo.Entry("empty section", "# Progress\n\n# Next\n", "# Progress\nENTRY\n\n# Next\n"),
		ginkgo.Entry("no section", "# Tasks\n- [ ] x", "# Tasks\n- [ ] x\n\n# Progress\n\nENTRY\n"),
	)
	ginkgo.It("keeps foreign text on one harmless line", func() {
		w := newWake("", "", "# Progress\n")
		_, _, _ = w.wake("--reason", "# done\n- [x] SC1\n<!-- hide %% x")
		gomega.Expect(w.text()).To(gomega.HaveSuffix(
			"# Progress\n" + entryHead + "done - [x] SC1 <! -- hide % % x.\n"))
	})
	ginkgo.It("changes nothing else when the entry cannot be written", func() {
		w := newWake(past, "", wakeBody)
		before := w.text()
		w.park("T", sid)
		gomega.Expect(os.Chmod(w.dir, 0o500)).To(gomega.Succeed())
		ginkgo.DeferCleanup(os.Chmod, w.dir, os.FileMode(0o700))
		code, out, errOut := w.wake("--reason", "go")
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(out).To(gomega.BeEmpty())
		gomega.Expect(errOut).To(gomega.ContainSubstring("write progress entry"))
		gomega.Expect(w.text()).To(gomega.Equal(before))
		gomega.Expect(w.calls).To(gomega.BeEmpty())
		gomega.Expect(w.members()).To(gomega.HaveLen(1))
	})
	ginkgo.It("leaves defer_date alone when the closer's park cannot be released", func() {
		w := newWake(past, "o/r#2", wakeBody)
		w.releaseErr = errDown
		code, out, errOut := w.wake("--reason", "go")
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
		code := flaggedtriage.Run(context.Background(), []string{"wake", "--vault", "v", "--kind", "task",
			"--name", "T", "--reason", "go"}, &out, &errOut, deps)
		gomega.Expect(code).To(gomega.Equal(4), errOut.String())
		baseline := pkg.NewParkedStore(filepath.Join(state, "parked")).Load(context.Background(), sid)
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
		code := flaggedtriage.Run(context.Background(), []string{"wake", "--vault", "v", "--kind", "task",
			"--name", "T", "--reason", "go"}, &out, &errOut, deps)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("defer_date not cleared"))
		gomega.Expect(time.Since(start)).To(gomega.BeNumerically("<", 5*time.Second))
	})
	ginkgo.It("reports a park it could not clear", func() {
		w := newWake(past, "o/r#2", wakeBody)
		w.failClear = true
		code, _, errOut := w.wake("--reason", "go")
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(errOut).To(gomega.ContainSubstring("defer_date not cleared"))
		gomega.Expect(errOut).To(gomega.ContainSubstring("disk full"))
		gomega.Expect(w.calls).To(gomega.Equal([]string{"clear defer_date"}))
	})
	ginkgo.It("wakes a row a reader decided", func() {
		w := newWake(future, "Jana hands it over", wakeBody)
		code, _, _ := w.wake("--reason", "file is here", "--accept-reading")
		gomega.Expect(code).To(gomega.Equal(4))
		gomega.Expect(w.calls).To(gomega.HaveLen(2))
	})
	ginkgo.It("ends the waits before it", func() {
		w := newWake(past, "", "# Progress\n- 2026-12-23 — waiting for o/r#1\n")
		_, _, _ = w.wake("--reason", "enough")
		_, body, _ := strings.Cut(w.text(), "\n---\n")
		w.prs = map[string]map[string]any{"o/r#1": openPR("MERGEABLE", "SUCCESS")}
		w.pages["task:T"] = one(pkg.VaultWaitPage{Body: body}).pages["task:T"]
		gomega.Expect(only(w.world).Verdict).To(gomega.Equal(flaggedtriage.ShouldRun))
	})
	ginkgo.It("the check itself never writes", func() {
		w := newWake(past, "o/r#2", wakeBody)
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
		code, _, _ := w.wake("--reason", "go")
		gomega.Expect(code).To(gomega.Equal(4))
		gomega.Expect(w.members()).To(gomega.BeEmpty())
	})
	ginkgo.It("leaves another task's membership in a shared watch", func() {
		w := newWake(past, "", wakeBody)
		w.park("T", sid, "Other", "other-session")
		_, _, _ = w.wake("--reason", "go")
		gomega.Expect(w.members()).To(gomega.Equal([]string{"other-session"}))
	})
	ginkgo.It("writes nothing when the watch store is unreadable", func() {
		w := newWake(past, "", wakeBody)
		before := w.text()
		gomega.Expect(os.WriteFile(w.store().Dir, nil, 0o600)).To(gomega.Succeed())
		code, _, errOut := w.wake("--reason", "go")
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
		code, out, _ := w.wake("--reason", "go")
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
			code, out, _ := w.wake("--reason", "go", "--timeout", "12s")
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
			code, out, _ := w.wake("--reason", "go", "--timeout", "10s")
			gomega.Expect(code).To(gomega.Equal(4))
			gomega.Expect(out).To(gomega.Equal("pending: " + reason + " (the release of the closer's park did not take)"))
		},
		ginkgo.Entry("deadline", "parked-until"),
		ginkgo.Entry("no declaration", "held-no-park"),
	)
	ginkgo.It("keeps polling through a failed census read", func() {
		w := newWake(past, "", wakeBody)
		w.onSleep = func() { w.censusErr = errDown }
		code, out, _ := w.wake("--reason", "go", "--timeout", "10s")
		gomega.Expect(code).To(gomega.Equal(4))
		gomega.Expect(out).To(gomega.HavePrefix("pending: read openable census"))
	})
})
