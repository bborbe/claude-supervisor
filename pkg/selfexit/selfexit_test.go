// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package selfexit_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
	"github.com/bborbe/claude-supervisor/pkg/selfexit"
	"github.com/bborbe/claude-supervisor/pkg/sessionholds"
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
	pages  *pages
	deps   selfexit.Deps

	holdPanes error // what listing the panes for the Hold window fails with
}

// pages is vault-api with the given pages, keyed by kind and title.
type pages struct {
	rows   map[string]map[string]pkg.VaultAPIRow
	bodies map[string]string
	down   string // the kind whose list fails, or "body"
}

func (p *pages) ListFields(_ context.Context, kind string, _ []string) ([]pkg.VaultAPIRow, error) {
	if p.down == kind {
		return nil, errors.New("vault-api is down")
	}
	var rows []pkg.VaultAPIRow
	for _, title := range slices.Sorted(maps.Keys(p.rows[kind])) {
		rows = append(rows, p.rows[kind][title])
	}
	return rows, nil
}

func (p *pages) Page(_ context.Context, _, id, vault string) (pkg.VaultAPIPage, error) {
	if p.down == "body" || vault != "v" {
		return pkg.VaultAPIPage{}, errors.New("vault-api is down")
	}
	return pkg.VaultAPIPage{Body: p.bodies[id]}, nil
}

func newFixture() *fixture {
	f := &fixture{root: GinkgoT().TempDir(), ps: plainTab, caller: inside, cards: "[]",
		pages: &pages{rows: map[string]map[string]pkg.VaultAPIRow{"task": {}, "goal": {}, "topic": {}}, bodies: map[string]string{}}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(f.cards))
	}))
	DeferCleanup(server.Close)
	f.env = map[string]string{
		"CLAUDE_CODE_SESSION_ID": sid, "WEZTERM_PANE": "777", "ATTENTION_STORE_URL": server.URL,
	}
	for name, dir := range map[string]string{
		"SESSIONS_DIR": "sessions", "ATTENTION_STATE_DIR": "attention", "PARK_EVENT_STATE_DIR": "parks",
		"PROJECTS_DIR": "projects/vault", "HOLDS_DIR": "holds", "CWD": "cwd",
	} {
		f.env[name] = filepath.Join(f.root, dir)
		Expect(os.MkdirAll(f.env[name], 0o750)).To(Succeed())
	}
	f.env["PROJECTS_DIR"] = filepath.Dir(f.env["PROJECTS_DIR"]) // the transcript lies one level below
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
		Pages: f.pages,
		Holds: sessionholds.Deps{
			StorePath:   filepath.Join(f.root, "holds", "holds.json"),
			RoleMapPath: filepath.Join(f.root, "holds", "roles.json"),
			RegistryDir: f.env["SESSIONS_DIR"],
			Panes: func(context.Context) ([]sessionholds.Pane, error) {
				window := 9
				return []sessionholds.Pane{{PaneID: "777", WindowID: &window}}, f.holdPanes
			},
		},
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
		fmt.Sprintf(`{"pid": 4242, "sessionId": %q, "entrypoint": %q, "cwd": %q}`, sid, entrypoint, f.env["CWD"]))
}

type row = pkg.VaultAPIRow

// page puts one page into the vault.
func (f *fixture) page(kind, title, status, owner string, r row, body string) {
	r.ID, r.Vault, r.Title, r.Status, r.SessionID = kind+title, "v", title, status, owner
	f.pages.rows[kind][title] = r
	f.pages.bodies[r.ID] = body
}

func (f *fixture) task(status string, r row, body string) {
	f.page("task", "Anchor", status, sid, r, body)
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
	openCard  = `[{"item_id":"store1","dedup_key":"k1","producer_id":"` + sid + `","state":"open"}]`
	answered  = `[{"item_id":"store1","dedup_key":"k1","producer_id":"` + sid + `","state":"open","answered_at":"2026-12-20T21:18:52Z"}]`
	closerRec = `{"type":"open","item_id":"k1","kind":"question","event":"Stop"}`
	askRec    = `{"type":"open","item_id":"k1","kind":"question","tool_name":"AskUserQuestion","event":"PreToolUse","agent_id":""}`
	turnEnd   = `{"type":"open","item_id":"idle","kind":"idle","event":"Stop","agent_id":""}`
)

var (
	done     = row{Phase: "done"}
	handover = row{MetricsSessions: []string{sid, other}}
)

var _ = Describe("Run", func() {
	var f *fixture

	BeforeEach(func() {
		f = newFixture()
		f.task("completed", done, "- [x] done\n")
	})

	parked := func(at time.Time) row { return row{DeferDate: at.Format(time.RFC3339)} }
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
				f.page("task", "Parent", "completed", other, done, "")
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

		It("refuses a headless entrypoint even on a finished task and a matching pane", func() {
			f.registry("sdk-cli")
			f.expectStay("Anchor.md: this session is a headless SDK query")
			Expect(f.killed).To(BeEmpty())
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
exec -a claude bash -c 'bash -c "exec -a claude sleep 60" & echo $! > %[1]s/child; sleep 60 & echo $! > %[1]s/command; wait'`, dir)
			Expect(exec.Command("dtach", "-n", socket, "bash", "-c", script).Run()).To(Succeed())
			pidOf := func(name string) int {
				raw, _ := os.ReadFile(filepath.Join(dir, name))
				pid, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
				return pid
			}
			Eventually(func() int { return min(pidOf("child"), pidOf("command")) }, 5*time.Second).Should(BeNumerically(">", 0))
			DeferCleanup(func() {
				_ = syscall.Kill(pidOf("child"), syscall.SIGKILL)
				_ = syscall.Kill(pidOf("command"), syscall.SIGKILL)
			})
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
			Eventually(func() string { f.run(false); return f.out.String() }, 5*time.Second).
				Should(ContainSubstring("a session may only end itself"))
			Expect(syscall.Kill(pidOf("parent"), 0)).To(Succeed())
			f.deps.SelfPID = pidOf("command")
			Expect(f.run(false)).To(Equal(selfexit.ExitTaken), f.out.String())
			Expect(syscall.Kill(pidOf("parent"), 0)).To(Equal(syscall.ESRCH))
			Eventually(socket, 5*time.Second).ShouldNot(BeAnExistingFile())
		})
	})

	Describe("the task", func() {
		It("frees a completed or aborted task", func() {
			f.expectExit("Anchor.md is completed, no open card, pane 777")
			f.task("aborted", row{}, "- [ ] open\n")
			f.expectExit("Anchor.md is aborted")
		})

		DescribeTable("refuses unfinished work", func(status string, r row, body, reason string) {
			f.task(status, r, body)
			f.expectStay(reason)
		},
			Entry("phase not done", "completed", row{Phase: "execution"}, "", "phase is execution, not done"),
			Entry("a phase vault-api could not read", "completed", row{Phase: "done", PhaseRaw: "in_progress"}, "", "phase is in_progress"),
			Entry("open boxes", "completed", done, "- [ ] a\n  - [/] b\n", "carries 2 open box(es)"),
			Entry("open boxes on * bullets", "completed", done, "* [ ] a\n  * [/] b\n", "carries 2 open box(es)"),
			Entry("hold", "hold", row{}, "", "task status is hold"),
			Entry("in progress", "in_progress", row{}, "", "task status is in_progress"),
			Entry("date-only defer", "in_progress", row{DeferDate: "2999-01-01T00:00:00Z", DeferDateRaw: "2999-01-01"}, "", "is not a future instant"),
			Entry("offset-less defer", "in_progress", row{DeferDate: "2999-01-01T10:00:00"}, "", "is not a future instant"),
			Entry("elapsed defer", "in_progress", row{DeferDate: "2020-01-01T10:00:00Z"}, "", "has already elapsed"),
		)

		It("refuses while any held task is unfinished", func() {
			f.page("task", "Later", "in_progress", sid, row{}, "")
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
			f.page("task", "Anchor", "in_progress", other, handover, "")
			f.expectExit("handed off to " + other)
			f.page("task", "Anchor", "in_progress", "", handover, "")
			f.expectStay("nothing proves the work is finished")
		})

		It("refuses when no page records the session", func() {
			f.page("task", "Anchor", "completed", other, done, "mentions "+sid)
			f.expectStay("nothing proves the work is finished")
		})

		DescribeTable("refuses while vault-api cannot answer", func(down, reason string) {
			f.pages.down = down
			if down == "goal" || down == "topic" {
				f.expectExit("Anchor.md is completed") // the held task decides alone
				delete(f.pages.rows["task"], "Anchor")
			}
			f.expectStay(reason)
		},
			Entry("tasks", "task", "task pages unreadable"),
			Entry("goals", "goal", "goal pages unreadable"),
			Entry("topics", "topic", "topic pages unreadable"),
			Entry("the task's body", "body", "open boxes cannot be ruled out"),
		)
	})

	for _, kind := range []string{"goal", "topic"} {
		Describe("the "+kind, func() {
			BeforeEach(func() {
				delete(f.pages.rows["task"], "Anchor")
			})
			put := func(status, owner string, r row) { f.page(kind, "P", status, owner, r, "- [ ] open\n") }

			It("frees an ended, handed-over or parked page and refuses a held one", func() {
				put("completed", sid, row{})
				f.expectExit("P is completed (session " + sid + ")")
				put("in_progress", other, handover)
				f.expectExit("P handed off to " + other)
				put("in_progress", sid, row{})
				f.expectStay("this session still holds the " + kind)
				put("in_progress", sid, parked(future()))
				f.expectStay("no registered park watch")
				watch(sid)
				f.expectExit("parked until ")
				put("in_progress", sid, row{DeferDate: "2999-12-24 15:30:00 +0100 +0100"})
				f.expectExit("parked until 2999-12-24 15:30:00 +0100")
				put("in_progress", sid, row{DeferDate: "2999-12-24 00:00:00 +0000 UTC"})
				f.expectStay("is not a future instant")
				put("in_progress", sid, row{DeferDate: "2020-12-24 15:30:00 +0100 +0100"})
				f.expectStay("has already elapsed")
			})

			It("refuses a headless session on any of them", func() {
				f.registry("sdk-cli")
				put("completed", sid, row{})
				f.expectStay("headless SDK query")
				put("in_progress", other, handover)
				f.expectStay("headless SDK query")
			})

			It("does not outrank a held task, and outranks a handed-over one", func() {
				put("completed", sid, row{})
				f.task("in_progress", row{}, "")
				f.expectStay("task status is in_progress")
				put("in_progress", sid, row{})
				f.page("task", "Anchor", "in_progress", other, handover, "")
				f.expectStay("this session still holds the " + kind)
			})
		})
	}

	It("requires every held goal and topic to have ended", func() {
		delete(f.pages.rows["task"], "Anchor")
		f.page("goal", "G", "completed", sid, row{}, "")
		f.page("topic", "T", "in_progress", sid, row{}, "")
		f.expectStay("this session still holds the topic")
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
