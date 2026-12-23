// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package selfexit_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
	"github.com/bborbe/claude-supervisor/pkg/selfexit"
)

const (
	sid   = "11111111-2222-3333-4444-555555555555"
	other = "99999999-2222-3333-4444-555555555555"
	sock  = "/tmp/cc-detach-501/cc-1.sock"
)

// The process table of a session (pid 4242) in each shape it can run in.
const (
	plainTab = "4242 1 ttys777 claude --resume x\n"
	// The tab that started the session still shows it.
	attached = `5001 1    ttys777 dtach -A ` + sock + ` -r winch -z cc-private
5000 5001 ??      dtach -A ` + sock + ` -r winch -z cc-private
4242 5000 ttys040 claude --resume x
`
	// That tab is gone; another one was attached later and is no ancestor.
	reattached = `5000 1    ??      dtach -A ` + sock + ` -r winch -z cc-private
4242 5000 ttys040 claude --resume x
6000 1    ttys300 /opt/homebrew/bin/dtach -a ` + sock + ` -r ctrl_l
`
	detached = `5000 1    ??      dtach -A ` + sock + ` -r winch -z cc-private
4242 5000 ttys040 claude --resume x
`
	// A claude started from the shell of a dtach-held session.
	nested = `5000 1    ??      dtach -A ` + sock + ` -r winch -z cc-private
4000 5000 ttys040 claude --resume parent
4100 4000 ??      /bin/zsh -c claude --print
4242 4100 ??      claude --print
`
	// The same, where the parent does not show up as `claude`.
	nestedInNode = `5000 1    ??      dtach -A ` + sock + ` -r winch -z cc-private
4000 5000 ttys040 node /opt/claude/cli.js
4242 4000 ??      claude
`
	inside  = "7000 4242 ?? /bin/zsh -c x\n7001 7000 ?? claude-wrapper self-exit\n"
	outside = "7000 9999 ?? /bin/zsh -c x\n7001 7000 ?? claude-wrapper self-exit\n9999 1 ttys001 claude\n"

	daemonWorker = "300 1 ?? claude-wrapper\n4242 300 ?? claude --print\n"
)

type fixture struct {
	root   string
	env    map[string]string
	ps     string
	caller string // the processes above this command
	cards  string
	out    bytes.Buffer
	errOut bytes.Buffer
	killed []string
	ended  []int
	deps   selfexit.Deps
}

func newFixture() *fixture {
	f := &fixture{root: GinkgoT().TempDir(), ps: plainTab, caller: inside, cards: "[]"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(f.cards))
	}))
	DeferCleanup(server.Close)
	f.env = map[string]string{
		"CLAUDE_CODE_SESSION_ID": sid, "WEZTERM_PANE": "777", "ATTENTION_STORE_URL": server.URL,
	}
	for name, dir := range map[string]string{
		"SESSIONS_DIR": "sessions", "TASKS_ROOTS": "tasks", "GOALS_ROOTS": "goals",
		"TOPICS_ROOTS": "topics", "ATTENTION_STATE_DIR": "attention", "PARK_EVENT_STATE_DIR": "parks",
	} {
		f.env[name] = filepath.Join(f.root, dir)
		Expect(os.MkdirAll(f.env[name], 0o750)).To(Succeed())
	}
	f.registry("cli")
	f.deps = selfexit.Deps{
		Getenv: func(name string) string { return f.env[name] },
		Home:   f.root,
		Now:    time.Now(),
		Processes: func(context.Context) (pkg.DtachSnapshot, error) {
			return pkg.ParseDtachProcs(f.ps + f.caller), nil
		},
		Panes: func(context.Context) ([]selfexit.Pane, error) {
			return []selfexit.Pane{{ID: 777, TTY: "/dev/ttys777"}, {ID: 300, TTY: "/dev/ttys300"}}, nil
		},
		VaultConfigs: func(context.Context) []selfexit.VaultConfig { return nil },
		KillPane: func(_ context.Context, pane string) error {
			f.killed = append(f.killed, pane)
			return nil
		},
		Terminate: func(_ context.Context, pid int) bool {
			Expect(f.killed).To(BeEmpty(), "the session ends before its tab closes")
			f.ended = append(f.ended, pid)
			return true
		},
		SelfPID: 7001,
		Stdout:  &f.out, Stderr: &f.errOut,
	}
	return f
}

func (f *fixture) write(dirVar, name, content string) {
	Expect(os.WriteFile(filepath.Join(f.env[dirVar], name), []byte(content), 0o600)).To(Succeed())
}

func (f *fixture) registry(entrypoint string) {
	f.write("SESSIONS_DIR", "4242.json",
		fmt.Sprintf(`{"pid": 4242, "sessionId": %q, "entrypoint": %q}`, sid, entrypoint))
}

// page writes a vault page; extra is raw frontmatter.
func (f *fixture) page(dirVar, name, status, owner, extra, body string) {
	f.write(dirVar, name, fmt.Sprintf("---\nstatus: %s\nclaude_session_id: %s\n%s---\n%s", status, owner, extra, body))
}

func (f *fixture) task(status, extra, body string) {
	f.page("TASKS_ROOTS", "Anchor.md", status, sid, extra, body)
}

func (f *fixture) log(lines ...string) {
	f.write("ATTENTION_STATE_DIR", sid+".events.jsonl", strings.Join(lines, "\n")+"\n")
}

func (f *fixture) run(dryRun bool) int {
	f.out.Reset()
	return selfexit.Run(context.Background(), f.deps, "", dryRun)
}

func (f *fixture) expectStay(reason string) {
	GinkgoHelper()
	code := f.run(false)
	Expect(f.out.String()).To(HavePrefix("SELF-EXIT: stay — "))
	Expect(f.out.String()).To(ContainSubstring(reason))
	Expect(code).To(Equal(selfexit.ExitRefused))
	Expect(f.killed).To(BeEmpty())
	Expect(f.ended).To(BeEmpty())
}

func (f *fixture) expectExit(reason string) {
	GinkgoHelper()
	code := f.run(true)
	Expect(f.out.String()).To(HavePrefix("SELF-EXIT: exit — "))
	Expect(f.out.String()).To(ContainSubstring(reason))
	Expect(code).To(Equal(selfexit.ExitTaken))
	Expect(f.killed).To(BeEmpty(), "a dry run ends nothing")
	Expect(f.ended).To(BeEmpty(), "a dry run ends nothing")
}

const (
	done      = "phase: done\n"
	handover  = "metrics_sessions:\n    - session_id: " + sid + "\n      started_at: \"2026-10-20T11:51:47+02:00\"\n"
	openCard  = `[{"item_id":"store1","dedup_key":"k1","producer_id":"` + sid + `","state":"open"}]`
	answered  = `[{"item_id":"store1","dedup_key":"k1","producer_id":"` + sid + `","state":"open","answered_at":"2026-12-20T21:18:52Z"}]`
	closerRec = `{"type":"open","item_id":"k1","kind":"question","event":"Stop"}`
	askRec    = `{"type":"open","item_id":"k1","kind":"question","tool_name":"AskUserQuestion","event":"PreToolUse","agent_id":""}`
	turnEnd   = `{"type":"open","item_id":"idle","kind":"idle","event":"Stop","agent_id":""}`
)

var _ = Describe("Run", func() {
	var f *fixture

	BeforeEach(func() {
		f = newFixture()
		f.task("completed", done, "- [x] done\n")
	})

	parked := func(at time.Time) string { return `defer_date: "` + at.Format(time.RFC3339) + "\"\n" }
	future := func() time.Time { return f.deps.Now.Add(time.Hour) }
	watch := func(session string) { f.write("PARK_EVENT_STATE_DIR", "w.json", `{"sessions": ["`+session+`"]}`) }

	Describe("the terminal it ends", func() {
		DescribeTable("ends exactly this session",
			func(ps string, panes []string, pids []int) {
				f.ps = ps
				Expect(f.run(false)).To(Equal(selfexit.ExitTaken), f.out.String())
				Expect(f.killed).To(Equal(panes))
				Expect(f.ended).To(Equal(pids))
			},
			Entry("a tab without dtach", plainTab, []string{"777"}, nil),
			Entry("a dtach session its tab still shows", attached, []string{"777"}, []int{4242}),
			Entry("a session reattached elsewhere: the tab showing it, not $WEZTERM_PANE",
				reattached, []string{"300"}, []int{4242}),
			Entry("a session whose tab is gone", detached, nil, []int{4242}),
		)

		It("derives the pane when $WEZTERM_PANE is unset", func() {
			delete(f.env, "WEZTERM_PANE")
			f.expectExit("pane 777")
		})

		DescribeTable("never ends the session a headless worker came from",
			func(ps, entrypoint string) {
				f.ps = ps
				f.registry(entrypoint)
				f.expectStay("pid 4242 has no controlling tty")
			},
			Entry("spawned by the daemon", daemonWorker, "sdk-cli"),
			Entry("started from a dtach-held session's shell", nested, "sdk-cli"),
			Entry("the same, even if the registry calls it a tab", nested, "cli"),
			Entry("a parent that does not show up as claude", nestedInNode, "cli"),
		)

		It("ends only the session that runs it, and lets a dry run ask about others", func() {
			for _, ps := range []string{detached, plainTab} {
				f.ps, f.caller = ps, outside
				f.expectStay("a session may only end itself")
				Expect(f.run(true)).To(Equal(selfexit.ExitRefused), "a dry run answers like the real one")
				f.out.Reset()
				Expect(selfexit.Run(context.Background(), f.deps, sid, true)).To(Equal(selfexit.ExitTaken))
				Expect(f.out.String()).To(ContainSubstring("asked from outside"))
				Expect(selfexit.Run(context.Background(), f.deps, sid, false)).To(Equal(selfexit.ExitRefused))
			}
		})

		DescribeTable("does not let a claude end the session it was started from",
			func(child string) {
				f.ps = strings.Replace(nested, "claude --print\n", child+" --print\n", 2)
				f.registry("sdk-cli")
				f.write("SESSIONS_DIR", "4000.json", fmt.Sprintf(`{"pid": 4000, "sessionId": %q, "entrypoint": "cli"}`, other))
				f.task("completed", done, "")
				f.page("TASKS_ROOTS", "Parent.md", "completed", other, done, "")
				Expect(selfexit.Run(context.Background(), f.deps, other, false)).To(Equal(selfexit.ExitRefused))
				Expect(f.out.String()).To(ContainSubstring("pid 4000 does not run this command"))
				Expect(f.ended).To(BeEmpty())
			},
			Entry("known by its process name", "claude"),
			Entry("known by its registry entry", "node"),
		)

		It("picks the entry of the running process over a stale one", func() {
			f.write("SESSIONS_DIR", "1111.json", fmt.Sprintf(`{"pid": 1111, "sessionId": %q, "entrypoint": "cli"}`, sid))
			f.ps = detached + "1110 1 ?? dtach -A /tmp/other.sock\n1111 1110 ttys050 claude --resume someone-else\n"
			Expect(f.run(false)).To(Equal(selfexit.ExitTaken), f.out.String())
			Expect(f.ended).To(Equal([]int{4242}))
		})

		It("does not end a dtach session for a headless entrypoint", func() {
			f.ps = detached
			f.registry("sdk-cli")
			f.expectStay("not owned by this session")
		})

		It("refuses a pane on another session's tty", func() {
			f.env["WEZTERM_PANE"] = "300"
			f.expectStay("pane tty /dev/ttys300, pid 4242 tty /dev/ttys777")
		})

		It("refuses a pane wezterm does not list", func() {
			f.env["WEZTERM_PANE"] = "555"
			f.expectStay("wezterm lists no tty for it")
		})

		It("refuses a pane id that is not a number", func() {
			f.env["WEZTERM_PANE"] = "--help"
			f.expectStay("is not a pane id")
		})

		It("refuses when the registry does not know the session", func() {
			Expect(os.Remove(filepath.Join(f.env["SESSIONS_DIR"], "4242.json"))).To(Succeed())
			f.expectStay("no session-registry entry")
		})

		It("refuses when the process table is unreadable", func() {
			f.deps.Processes = func(context.Context) (pkg.DtachSnapshot, error) { return nil, errors.New("ps failed") }
			f.expectStay("process table is unreadable")
		})

		It("ends a dtach session even when the pane list or the pane kill fails", func() {
			f.ps = attached
			f.deps.KillPane = func(context.Context, string) error { return errors.New("no such pane") }
			Expect(f.run(false)).To(Equal(selfexit.ExitTaken))
			f.deps.Panes = func(context.Context) ([]selfexit.Pane, error) { return nil, errors.New("wezterm down") }
			Expect(f.run(false)).To(Equal(selfexit.ExitTaken))
			Expect(f.ended).To(Equal([]int{4242, 4242}))
		})

		It("reports a failed act as a refusal", func() {
			f.deps.KillPane = func(context.Context, string) error { return errors.New("no such pane") }
			Expect(f.run(false)).To(Equal(selfexit.ExitRefused))
			f.ps = attached
			f.deps.KillPane = func(context.Context, string) error { Fail("the tab must stay open"); return nil }
			f.deps.Terminate = func(context.Context, int) bool { return false }
			Expect(f.run(false)).To(Equal(selfexit.ExitRefused))
			Expect(f.out.String()).To(ContainSubstring("SELF-EXIT: stay — pid 4242 is still running after SIGTERM"))
		})

		It("ends a real detached session and never a parent one", func() {
			if _, err := exec.LookPath("dtach"); err != nil {
				Skip("dtach is not installed")
			}
			// Under /tmp: a unix socket path is limited to about 100 bytes.
			dir, err := os.MkdirTemp("/tmp", "selfexit")
			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(os.RemoveAll, dir)
			socket := filepath.Join(dir, "s.sock")
			script := fmt.Sprintf(`echo $$ > %[1]s/parent
exec -a claude bash -c 'bash -c "exec -a claude sleep 60" & echo $! > %[1]s/child; wait'`, dir)
			Expect(exec.Command("dtach", "-n", socket, "bash", "-c", script).Run()).To(Succeed())
			pidOf := func(name string) int {
				raw, _ := os.ReadFile(filepath.Join(dir, name))
				pid, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
				return pid
			}
			Eventually(func() int { return pidOf("child") }, 5*time.Second).Should(BeNumerically(">", 0))
			DeferCleanup(func() { _ = syscall.Kill(pidOf("child"), syscall.SIGKILL) })
			var snap pkg.DtachSnapshot
			Eventually(func() string {
				snap, err = pkg.ReadDtachSnapshot(context.Background())
				Expect(err).NotTo(HaveOccurred())
				return snap.OwnSocketForPID(pidOf("parent"))
			}, 5*time.Second).Should(Equal(socket))
			Expect(snap.SocketForPID(pidOf("child"))).To(Equal(socket), "the loose walk is what must not be used")
			Expect(snap.OwnSocketForPID(pidOf("child"))).To(BeEmpty())

			f.write("SESSIONS_DIR", "4242.json",
				fmt.Sprintf(`{"pid": %d, "sessionId": %q, "entrypoint": "cli"}`, pidOf("parent"), sid))
			f.deps.Processes, f.deps.Terminate = pkg.ReadDtachSnapshot, managerfleet.TerminateSession
			f.deps.SelfPID = pidOf("child")
			Expect(f.run(false)).To(Equal(selfexit.ExitTaken), f.out.String())
			Expect(syscall.Kill(pidOf("parent"), 0)).To(Equal(syscall.ESRCH))
			Eventually(socket, 5*time.Second).ShouldNot(BeAnExistingFile())
		})
	})

	Describe("the task", func() {
		It("frees a completed or aborted task", func() {
			f.expectExit("Anchor.md is completed, no open card, pane 777")
			f.task("aborted", "", "- [ ] open\n")
			f.expectExit("Anchor.md is aborted")
		})

		DescribeTable("refuses unfinished work", func(status, extra, body, reason string) {
			f.task(status, extra, body)
			f.expectStay(reason)
		},
			Entry("phase not done", "completed", "phase: execution\n", "", "phase is execution, not done"),
			Entry("open boxes", "completed", done, "- [ ] a\n  - [/] b\n", "carries 2 open box(es)"),
			Entry("hold", "hold", "", "", "task status is hold"),
			Entry("in progress", "in_progress", "", "", "task status is in_progress"),
			Entry("date-only defer", "in_progress", "defer_date: \"2999-01-01\"\n", "", "is not a future instant"),
			Entry("offset-less defer", "in_progress", "defer_date: \"2999-01-01T10:00:00\"\n", "", "is not a future instant"),
			Entry("elapsed defer", "in_progress", "defer_date: \"2020-01-01T10:00:00Z\"\n", "", "has already elapsed"),
		)

		It("refuses while any held task is unfinished", func() {
			f.page("TASKS_ROOTS", "Later.md", "in_progress", sid, "", "")
			f.expectStay("Later.md: task status is in_progress")
		})

		It("frees a watched park, and only a watched one", func() {
			f.task("in_progress", parked(future()), "- [ ] open\n")
			f.expectStay("no registered park watch names session " + sid)
			watch(other)
			f.expectStay("no registered park watch names session " + sid)
			f.write("PARK_EVENT_STATE_DIR", "a.json", "{")
			f.write("PARK_EVENT_STATE_DIR", "b.json", `{"sessions": "x"}`)
			f.write("PARK_EVENT_STATE_DIR", "c.json.lock", "")
			watch(sid)
			f.expectExit("parked until ")
			Expect(f.errOut.String()).To(ContainSubstring("a.json is unreadable or malformed"))
			Expect(f.errOut.String()).To(ContainSubstring("non-list `sessions`"))
			f.registry("sdk-cli")
			f.expectStay("headless SDK query")
		})

		It("frees a session that handed its task over", func() {
			f.page("TASKS_ROOTS", "Anchor.md", "in_progress", other, handover, "")
			f.expectExit("handed off to " + other)
			f.page("TASKS_ROOTS", "Anchor.md", "in_progress", "", handover, "")
			f.expectStay("nothing proves the work is finished")
		})

		It("refuses when another task file cannot be read", func() {
			f.write("TASKS_ROOTS", "Broken.md", "---\nstatus: in_progress\nclaude_session_id: "+sid+"\n")
			f.expectStay("unreadable task file")
			f.write("TASKS_ROOTS", "Broken.md", "---\nstatus: in_progress\nclaude_session_id: "+sid+"\n---")
			f.expectStay("Broken.md: task status is in_progress")
		})

		It("refuses when no page records the session, or one is unreadable", func() {
			f.page("TASKS_ROOTS", "Anchor.md", "completed", other, done, "mentions "+sid)
			f.expectStay("nothing proves the work is finished")
			Expect(os.Mkdir(filepath.Join(f.env["TASKS_ROOTS"], "Broken.md"), 0o750)).To(Succeed())
			f.expectStay("unreadable task file")
		})
	})

	for _, kind := range []struct{ name, dirVar string }{{"goal", "GOALS_ROOTS"}, {"topic", "TOPICS_ROOTS"}} {
		Describe("the "+kind.name, func() {
			BeforeEach(func() {
				Expect(os.Remove(filepath.Join(f.env["TASKS_ROOTS"], "Anchor.md"))).To(Succeed())
			})
			put := func(status, owner, extra string) { f.page(kind.dirVar, "P.md", status, owner, extra, "- [ ] open\n") }

			It("frees an ended, handed-over or parked page and refuses a held one", func() {
				put("completed", sid, "")
				f.expectExit("P.md is completed (session " + sid + ")")
				put("in_progress", other, handover)
				f.expectExit("P.md handed off to " + other)
				put("in_progress", sid, "")
				f.expectStay("this session still holds the " + kind.name)
				put("in_progress", sid, parked(future()))
				f.expectStay("no registered park watch")
				watch(sid)
				f.expectExit("parked until ")
			})

			It("refuses a headless session on any of them", func() {
				f.registry("sdk-cli")
				put("completed", sid, "")
				f.expectStay("headless SDK query")
				put("in_progress", other, handover)
				f.expectStay("headless SDK query")
			})

			It("does not outrank a held task, and outranks a handed-over one", func() {
				put("completed", sid, "")
				f.task("in_progress", "", "")
				f.expectStay("task status is in_progress")
				put("in_progress", sid, "")
				f.page("TASKS_ROOTS", "Anchor.md", "in_progress", other, handover, "")
				f.expectStay("this session still holds the " + kind.name)
			})
		})
	}

	It("requires every held goal and topic to have ended", func() {
		Expect(os.Remove(filepath.Join(f.env["TASKS_ROOTS"], "Anchor.md"))).To(Succeed())
		f.page("GOALS_ROOTS", "G.md", "completed", sid, "", "")
		f.page("TOPICS_ROOTS", "T.md", "in_progress", sid, "", "")
		f.expectStay("this session still holds the topic")
	})

	It("applies vault-cli's default goal and topic folders", func() {
		vault := filepath.Join(f.root, "vault")
		f.deps.VaultConfigs = func(context.Context) []selfexit.VaultConfig {
			return []selfexit.VaultConfig{{Path: vault, TasksDir: "25 Tasks"}}
		}
		for name, dir := range map[string]string{"GOALS_ROOTS": "Goals", "TOPICS_ROOTS": "23 Topics"} {
			delete(f.env, name)
			Expect(os.MkdirAll(filepath.Join(vault, dir), 0o750)).To(Succeed())
			f.env["PAGE_DIR"] = filepath.Join(vault, dir)
			f.page("PAGE_DIR", "P.md", "completed", sid, "", "")
		}
		delete(f.env, "TASKS_ROOTS")
		f.expectExit("goal " + vault + "/Goals/P.md is completed; topic " + vault + "/23 Topics/P.md is completed")
	})

	Describe("the attention store", func() {
		DescribeTable("refuses on an open question", func(cards string, log []string) {
			f.cards = cards
			if log != nil {
				f.log(log...)
			}
			f.expectStay("open attention card store1")
		},
			Entry("with no log", openCard, nil),
			Entry("one id used by a question and a report", openCard, []string{askRec, closerRec}),
			Entry("the same in the other order", openCard, []string{closerRec, askRec}),
			Entry("a turn-end record that is not a report", openCard,
				[]string{`{"type":"open","item_id":"k1","kind":"idle","event":"Stop"}`}),
			Entry("a numeric key", strings.Replace(openCard, `"k1"`, "1", 1),
				[]string{strings.Replace(closerRec, "k1", "1", 1)}),
			Entry("an object key", strings.Replace(openCard, `"k1"`, `{"a":1}`, 1), []string{closerRec}),
			Entry("a question not answered", openCard, []string{askRec, turnEnd}),
			Entry("an answer whose turn has not ended", answered, []string{askRec}),
			Entry("a question asked again", answered, []string{askRec, turnEnd, askRec}),
			Entry("only a sub-agent's turn ended", answered,
				[]string{askRec, strings.Replace(turnEnd, `"agent_id":""`, `"agent_id":"a7"`, 1)}),
			Entry("an answered permission card", answered,
				[]string{`{"type":"open","item_id":"k1","kind":"permission","event":"PermissionRequest"}`, turnEnd}),
		)

		It("ignores the session's own turn-end report, past corrupt log and store rows", func() {
			f.cards = "[null," + openCard[1:]
			f.log("null", "[1]", "{", "\xe2\x82", `{"type":"open","item_id":["x"]}`, closerRec)
			f.expectExit("no open card (1 closer report(s) ignored)")
		})

		It("ignores an answered question whose turn ended", func() {
			f.cards = answered
			f.log(askRec, turnEnd)
			f.expectExit("1 answered question(s) ignored")
		})

		It("ignores other sessions' cards", func() {
			f.cards = strings.ReplaceAll(openCard, sid, other)
			f.expectExit("no open card")
		})

		It("refuses when the store cannot be read", func() {
			f.cards = `{"error":"x"}`
			f.expectStay("attention store unreadable")
			f.env["ATTENTION_STORE_URL"] = "http://127.0.0.1:1"
			f.expectStay("attention store unreadable")
		})

		It("says what the card is", func() {
			f.cards = strings.Replace(openCard, `"item_id"`, `"kind":"question","payload":"Merge   it?","item_id"`, 1)
			f.expectStay("open attention card store1 — question · Merge it?")
		})
	})

	It("refuses without a session id", func() {
		f.env["CLAUDE_CODE_SESSION_ID"] = ""
		f.expectStay("no session id")
	})
})
