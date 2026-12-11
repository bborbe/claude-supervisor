// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetkeeper_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetkeeper"
)

// This file is the port's parity gate. Every fixture is replayed through
// `scripts/fleet-keeper.py` (the reference, while it still exists) and through the
// Go port, each over its own identically seeded state tree, with the SAME stub
// scripts standing in for the keepalive probe, session-liveness, manager-liveness,
// attention-ask and the claude-wrapper restart. Asserted per fixture: exit code,
// stdout, the stub call log (so every card's dedup key, payload and options), the
// keeper.log lines without their clock stamp, and the state files.
//
// The Python leg is a REFERENCE, not a runtime dependency: with the script gone
// the leg is skipped and the pins (`word`, `exit`) still hold the Go verdicts.

const (
	fixedNow = 1800000000.0

	attentionStub = `import os, sys, json
calls = os.environ["FK_CALLS"]
with open(calls, "a") as fh:
    fh.write(json.dumps(sys.argv[1:]) + "\n")
if sys.argv[1] == "post":
    if os.environ.get("FK_POST_FAIL") == "1":
        print("store down", file=sys.stderr)
        sys.exit(1)
    n = sum(1 for _ in open(calls))
    print("ITEM_ID: item-%d" % n)
    sys.exit(0)
if sys.argv[1] == "poll":
    sys.stdout.write(os.environ.get("FK_POLL", ""))
    sys.exit(0)
`
	livenessStub = `import os, sys
sys.exit(int(os.environ.get("FK_LIVE_EXIT", "0")))
`
	managerStub = `import os, sys
sys.stdout.write(os.environ.get("FK_STATE", ""))
sys.exit(int(os.environ.get("FK_STATE_EXIT", "0")))
`
	wrapperStub = `#!/bin/sh
echo "WRAPPER $*" >> "$FK_CALLS"
case "$1" in
  fleet-keepalive) printf '%b' "$FK_KA"; exit ${FK_KA_EXIT:-0};;
  --restart-session) printf '%b' "$FK_RESTART_OUT"; printf '%b' "$FK_RESTART_ERR" >&2; exit ${FK_RESTART_EXIT:-0};;
esac
exit 9
`
)

type fixture struct {
	name string
	// word and exit pin the verdict the Go port must reach.
	word string
	exit int
	env  map[string]string
	// setup seeds the world's state.
	setup func(w *world)
}

type world struct {
	root string
}

func (w *world) state() string    { return filepath.Join(w.root, "state") }
func (w *world) register() string { return filepath.Join(w.root, "register") }
func (w *world) sessions() string { return filepath.Join(w.root, "sessions") }
func (w *world) projects() string { return filepath.Join(w.root, "projects") }
func (w *world) calls() string    { return filepath.Join(w.root, "calls") }

func (w *world) write(path, content string) {
	gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(path, []byte(content), 0o644)).To(gomega.Succeed())
}

func (w *world) age(path string, secondsAgo float64) {
	stamp := time.Unix(int64(fixedNow-secondsAgo), 0)
	gomega.Expect(os.Chtimes(path, stamp, stamp)).To(gomega.Succeed())
}

func (w *world) fleetRecord(sid string, secondsAgo float64) {
	path := filepath.Join(w.register(), sid+".json")
	w.write(path, `{"subject": "Fleet Manager", "branch": "fleet"}`)
	w.age(path, secondsAgo)
}

func (w *world) lapse(content string)    { w.write(filepath.Join(w.state(), "lapse.json"), content) }
func (w *world) episodes(content string) { w.write(filepath.Join(w.state(), "episodes.json"), content) }

func (w *world) transcript(sid string, secondsAgo float64) {
	path := filepath.Join(w.projects(), "proj", sid+".jsonl")
	w.write(path, "{}\n")
	w.age(path, secondsAgo)
}

const (
	staleKA = "stale\\ndigest d1 is 4000s old against a 1080s limit\\n"
	okKA    = "ok\\ndigest d1 is 100s old, inside its 1080s limit\\n"
	sid     = "aaaaaaaa-1111-2222-3333-444444444444"
)

func stale(extra map[string]string) map[string]string {
	env := map[string]string{"FK_KA": staleKA, "FK_KA_EXIT": "10", "FK_STATE": "OK\tx\n"}
	for key, value := range extra {
		env[key] = value
	}
	return env
}

func withFleet(w *world) { w.fleetRecord(sid, 100) }

func fixtures() []fixture {
	oldLapse := `{"since": 1799997000, "reported": null}`
	reportedLapse := `{"since": 1799997000, "reported": "item-1", "reported_day": 0}`
	return []fixture{
		{name: "ok, nothing owed", word: "ok", exit: 0,
			env: map[string]string{"FK_KA": okKA, "FK_KA_EXIT": "0"}},
		{name: "ok, recovers a lapse and an episode", word: "ok", exit: 0,
			env: map[string]string{"FK_KA": okKA, "FK_KA_EXIT": "0"},
			setup: func(w *world) {
				w.lapse(reportedLapse)
				w.episodes(`{"unknown": {"since": 1799990000, "item": "item-9", "day": 0}}`)
			}},
		{name: "ok, no detail line", word: "ok", exit: 0,
			env: map[string]string{"FK_KA": "ok\\n", "FK_KA_EXIT": "0"}},
		{name: "unknown, ledger unreadable", word: "cannot-tell", exit: 1,
			env: map[string]string{"FK_KA": "unknown\\nno readable digest reading\\n", "FK_KA_EXIT": "2"}},
		{name: "unknown, word and exit disagree", word: "cannot-tell", exit: 1,
			env: map[string]string{"FK_KA": okKA, "FK_KA_EXIT": "10"}},
		{name: "unknown, unseen word", word: "cannot-tell", exit: 1,
			env: map[string]string{"FK_KA": "weird\\n", "FK_KA_EXIT": "0"}},
		{name: "unknown, episode already carded same day", word: "cannot-tell", exit: 1,
			env: map[string]string{"FK_KA": "unknown\\nx\\n", "FK_KA_EXIT": "2"},
			setup: func(w *world) {
				w.episodes(`{"unknown": {"since": 1799999000, "item": "item-7", "day": 0}}`)
			}},
		{name: "unknown, card post fails", word: "cannot-tell", exit: 1,
			env: map[string]string{"FK_KA": "unknown\\nx\\n", "FK_KA_EXIT": "2", "FK_POST_FAIL": "1"}},
		{name: "stale, stopped on purpose", word: "stopped", exit: 0,
			env: stale(map[string]string{"FK_STATE": "STOPPED\tx\n"}),
			setup: func(w *world) {
				withFleet(w)
				w.lapse(reportedLapse)
			}},
		{name: "stale, stop state unreadable, pending", word: "pending", exit: 0,
			env:   stale(map[string]string{"FK_STATE": "garbage\n"}),
			setup: withFleet},
		{name: "pending, first tick starts the timer", word: "pending", exit: 0,
			env: stale(nil), setup: withFleet},
		{name: "pending, held 600 s", word: "pending", exit: 0,
			env: stale(nil),
			setup: func(w *world) {
				withFleet(w)
				w.lapse(`{"since": 1799999400, "reported": null}`)
			}},
		{name: "pending, clock skew restarts the timer", word: "pending", exit: 0,
			env: stale(nil),
			setup: func(w *world) {
				withFleet(w)
				w.lapse(`{"since": 1800005000, "reported": null}`)
			}},
		{name: "reported, new lapse, live manager offers restart fresh", word: "reported", exit: 1,
			env:   stale(nil),
			setup: func(w *world) { withFleet(w); w.lapse(oldLapse) }},
		{name: "reported, new lapse, no registered manager", word: "reported", exit: 1,
			env:   stale(nil),
			setup: func(w *world) { w.lapse(oldLapse) }},
		{name: "reported, new lapse, stop state unreadable", word: "reported", exit: 1,
			env:   stale(map[string]string{"FK_STATE": "nope\n", "FK_STATE_EXIT": "3"}),
			setup: func(w *world) { withFleet(w); w.lapse(oldLapse) }},
		{name: "reported, card post fails", word: "cannot-tell", exit: 1,
			env:   stale(map[string]string{"FK_POST_FAIL": "1"}),
			setup: func(w *world) { withFleet(w); w.lapse(oldLapse) }},
		{name: "reported, same day, unanswered", word: "reported", exit: 1,
			env:   stale(nil),
			setup: func(w *world) { withFleet(w); w.lapse(reportedLapse) }},
		{name: "reported, next day re-raises", word: "reported", exit: 1,
			env: stale(nil),
			setup: func(w *world) {
				withFleet(w)
				w.lapse(`{"since": 1799900000, "reported": "item-1", "reported_day": 0}`)
			}},
		{name: "reported, restart fresh answered and done", word: "reported", exit: 1,
			env: stale(map[string]string{
				"FK_POLL":        "ANSWERED: option: restart fresh\nANSWERED_AT: 2026-12-10T08:00:00.5Z\n",
				"FK_RESTART_OUT": "{\"ok\": true}\\n",
			}),
			setup: func(w *world) { withFleet(w); w.lapse(reportedLapse) }},
		{name: "reported, restart fresh answered, refused busy re-arms", word: "reported", exit: 1,
			env: stale(map[string]string{
				"FK_POLL":         "ANSWERED: option: restart fresh\n",
				"FK_RESTART_ERR":  "restart: daemon returned 409: busy-target: mid-turn\\n",
				"FK_RESTART_EXIT": "2",
			}),
			setup: func(w *world) { withFleet(w); w.lapse(reportedLapse) }},
		{name: "reported, restart fresh answered, hard failure uses the answer up", word: "reported", exit: 1,
			env: stale(map[string]string{
				"FK_POLL":         "ANSWERED: option: restart fresh\n",
				"FK_RESTART_OUT":  "header\\n❌ error: wezterm missing\\n  killing-pid\\n",
				"FK_RESTART_EXIT": "1",
			}),
			setup: func(w *world) { withFleet(w); w.lapse(reportedLapse) }},
		{name: "reported, restart fresh already consumed", word: "reported", exit: 1,
			env: stale(map[string]string{"FK_POLL": "ANSWERED: option: restart fresh\n"}),
			setup: func(w *world) {
				withFleet(w)
				w.lapse(`{"since": 1799997000, "reported": "item-1", "reported_day": 0, "fresh_consumed": "item-1"}`)
			}},
		{name: "reported, answered acknowledge does nothing", word: "reported", exit: 1,
			env:   stale(map[string]string{"FK_POLL": "ANSWERED: option: acknowledge\n"}),
			setup: func(w *world) { withFleet(w); w.lapse(reportedLapse) }},
		{name: "liveness unknown is carded and the lapse timing continues", word: "pending", exit: 0,
			env:   stale(map[string]string{"FK_LIVE_EXIT": "2"}),
			setup: withFleet},
		{name: "liveness ambiguous plus an owed lapse", word: "reported", exit: 1,
			env:   stale(map[string]string{"FK_LIVE_EXIT": "3"}),
			setup: func(w *world) { withFleet(w); w.lapse(oldLapse) }},
		{name: "absent, reported with a resume card", word: "dead", exit: 1,
			env:   stale(map[string]string{"FK_LIVE_EXIT": "1"}),
			setup: withFleet},
		{name: "absent, stop state unreadable says so on the card", word: "dead", exit: 1,
			env:   stale(map[string]string{"FK_LIVE_EXIT": "1", "FK_STATE": "?\n"}),
			setup: withFleet},
		{name: "absent, episode already carded", word: "dead", exit: 1,
			env: stale(map[string]string{"FK_LIVE_EXIT": "1"}),
			setup: func(w *world) {
				withFleet(w)
				w.episodes(`{"absent-aaaaaaaa": {"since": 1799999000, "item": "item-3", "day": 0}}`)
			}},
		{name: "absent, resume answered and death corroborated", word: "dead", exit: 1,
			env: stale(map[string]string{
				"FK_LIVE_EXIT":   "1",
				"FK_POLL":        "ANSWERED: option: resume it\nANSWERED_AT: 2026-12-10T08:00:00Z\n",
				"FK_RESTART_OUT": "resumed pane 7\\n",
			}),
			setup: func(w *world) {
				withFleet(w)
				w.transcript(sid, 4000)
				w.episodes(`{"absent-aaaaaaaa": {"since": 1799999000, "item": "item-3", "day": 0}}`)
			}},
		{name: "absent, resume answered but the transcript is fresh: held", word: "dead", exit: 1,
			env: stale(map[string]string{"FK_LIVE_EXIT": "1", "FK_POLL": "ANSWERED: option: resume it\n"}),
			setup: func(w *world) {
				withFleet(w)
				w.transcript(sid, 10)
				w.episodes(`{"absent-aaaaaaaa": {"since": 1799999000, "item": "item-3", "day": 0}}`)
			}},
		{name: "absent, resume answered but a registry entry names the session: dropped", word: "dead", exit: 1,
			env: stale(map[string]string{"FK_LIVE_EXIT": "1", "FK_POLL": "ANSWERED: option: resume it\n"}),
			setup: func(w *world) {
				withFleet(w)
				w.write(filepath.Join(w.sessions(), "1.json"), `{"sessionId": "`+sid+`"}`)
				w.transcript(sid, 4000)
				w.episodes(`{"absent-aaaaaaaa": {"since": 1799999000, "item": "item-3", "day": 0}}`)
			}},
		{name: "absent, resume answered, no transcript: dropped", word: "dead", exit: 1,
			env: stale(map[string]string{"FK_LIVE_EXIT": "1", "FK_POLL": "ANSWERED: option: resume it\n"}),
			setup: func(w *world) {
				withFleet(w)
				w.episodes(`{"absent-aaaaaaaa": {"since": 1799999000, "item": "item-3", "day": 0}}`)
			}},
		{name: "absent, resume answered, wrapper fails", word: "dead", exit: 1,
			env: stale(map[string]string{
				"FK_LIVE_EXIT":    "1",
				"FK_POLL":         "ANSWERED: option: resume it\n",
				"FK_RESTART_OUT":  "refused: not-absent\\n",
				"FK_RESTART_EXIT": "1",
			}),
			setup: func(w *world) {
				withFleet(w)
				w.transcript(sid, 4000)
				w.episodes(`{"absent-aaaaaaaa": {"since": 1799999000, "item": "item-3", "day": 0}}`)
			}},
		{name: "absent, resume answer already consumed", word: "dead", exit: 1,
			env: stale(map[string]string{"FK_LIVE_EXIT": "1", "FK_POLL": "ANSWERED: option: resume it\n"}),
			setup: func(w *world) {
				withFleet(w)
				w.episodes(`{"absent-aaaaaaaa": {"since": 1799999000, "item": "item-3", "day": 0, "consumed_item": "item-3"}}`)
			}},
		{name: "absent, the keeper's own fresh restart suppresses the card", word: "pending", exit: 0,
			env: stale(map[string]string{"FK_LIVE_EXIT": "1"}),
			setup: func(w *world) {
				withFleet(w)
				w.lapse(`{"since": 1799997000, "reported": "item-1", "reported_day": 0, "fresh_consumed": "item-1", ` +
					`"fresh_first_try": 1799999500, "fresh_sid": "` + sid + `"}`)
			}},
		{name: "absent, a different session died: the suppression does not apply", word: "dead", exit: 1,
			env: stale(map[string]string{"FK_LIVE_EXIT": "1"}),
			setup: func(w *world) {
				withFleet(w)
				w.lapse(`{"since": 1799997000, "reported": "item-1", "reported_day": 0, "fresh_consumed": "item-1", ` +
					`"fresh_first_try": 1799999500, "fresh_sid": "bbbbbbbb-0000"}`)
			}},
		{name: "the newest registration wins", word: "reported", exit: 1,
			env: stale(nil),
			setup: func(w *world) {
				w.fleetRecord("bbbbbbbb-old", 5000)
				w.fleetRecord(sid, 100)
				w.write(filepath.Join(w.register(), "other.json"), `{"subject": "Goal", "branch": "goal"}`)
				w.write(filepath.Join(w.register(), "junk.json"), `not json`)
				w.lapse(oldLapse)
			}},
		{name: "state unwritable: the lapse timer cannot persist", word: "cannot-tell", exit: 1,
			env: stale(nil),
			setup: func(w *world) {
				withFleet(w)
				// The state dir is a regular file: nothing under it can be written.
				gomega.Expect(os.Remove(w.state())).To(gomega.Succeed())
				w.write(w.state(), "not a directory")
			}},
	}
}

type result struct {
	exit   int
	stdout string
	files  map[string]string
}

func (r *result) normalize(root string) {
	for name, content := range r.files {
		content = strings.ReplaceAll(content, root, "<ROOT>")
		if name == "state/keeper.log" {
			var lines []string
			for _, line := range strings.Split(content, "\n") {
				if _, rest, ok := strings.Cut(line, "\t"); ok {
					line = rest
				}
				lines = append(lines, line)
			}
			content = strings.Join(lines, "\n")
		}
		if strings.HasSuffix(name, ".json") {
			var decoded any
			if json.Unmarshal([]byte(content), &decoded) == nil {
				raw, _ := json.Marshal(decoded)
				content = string(raw)
			}
		}
		r.files[name] = content
	}
	r.stdout = strings.ReplaceAll(r.stdout, root, "<ROOT>")
}

func snapshot(w *world) map[string]string {
	files := map[string]string{}
	for _, dir := range []string{"state", "register", "sessions", "projects"} {
		_ = filepath.Walk(filepath.Join(w.root, dir), func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() {
				return nil
			}
			raw, _ := os.ReadFile(path)
			rel, _ := filepath.Rel(w.root, path)
			files[rel] = string(raw)
			return nil
		})
	}
	if raw, err := os.ReadFile(w.calls()); err == nil {
		files["calls"] = string(raw)
	}
	return files
}

func envFor(w *world, scripts, python string, extra map[string]string) map[string]string {
	env := map[string]string{
		"SUPERVISOR_FLEET_KEEPER_DIR":   w.state(),
		"SUPERVISOR_WORKER_MANAGER_DIR": w.register(),
		"SUPERVISOR_SESSIONS_DIR":       w.sessions(),
		"SUPERVISOR_PROJECTS_DIR":       w.projects(),
		"CLAUDE_WRAPPER_BIN":            filepath.Join(scripts, "claude-wrapper-stub"),
		"FLEET_KEEPER_SCRIPTS_DIR":      scripts,
		"FLEET_KEEPER_PYTHON":           python,
		"FK_CALLS":                      w.calls(),
		"MANAGER_LIVENESS_SCRIPTS_DIR":  scripts,
		"FK_RESTART_OUT":                "",
		"FK_RESTART_ERR":                "",
		"FK_RESTART_EXIT":               "0",
		"FK_POLL":                       "",
		"FK_POST_FAIL":                  "",
		"FK_LIVE_EXIT":                  "0",
		"FK_STATE_EXIT":                 "0",
		"FK_STATE":                      "",
		"FK_KA":                         "",
		"FK_KA_EXIT":                    "0",
	}
	for key, value := range extra {
		env[key] = value
	}
	return env
}

var _ = ginkgo.Describe("the fleet-keeper parity", func() {
	ctx := context.Background()

	pythonBin := func() string {
		found, err := exec.LookPath("python3")
		if err != nil {
			return ""
		}
		return found
	}()
	repoRoot := func() string {
		wd, err := os.Getwd()
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		return filepath.Dir(filepath.Dir(wd))
	}()

	// scriptsDir builds the sandbox: the reference script beside the stubs.
	scriptsDir := func() (string, bool) {
		dir := ginkgo.GinkgoT().TempDir()
		stubs := map[string]string{
			"attention-ask.py": attentionStub,
			// ⚠️ BOTH names, and that is the honest state of the migration rather
			// than belt-and-braces: the PYTHON reference (`fleet-keeper.py`) now
			// calls `liveness-oracle.py`, while the GO port still execs
			// `session-liveness.py`. One stub body serves both, because both ask the
			// same question — the exit code. Drop the old name once the Go port is
			// repointed, which is PR 4's work.
			"liveness-oracle.py":  livenessStub,
			"session-liveness.py": livenessStub,
			"manager-liveness.py": managerStub,
		}
		for name, body := range stubs {
			gomega.Expect(os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644)).To(gomega.Succeed())
		}
		gomega.Expect(os.WriteFile(filepath.Join(dir, "claude-wrapper-stub"), []byte(wrapperStub), 0o755)).To(gomega.Succeed())
		raw, err := os.ReadFile(filepath.Join(repoRoot, "scripts", "fleet-keeper.py"))
		if err != nil || pythonBin == "" {
			return dir, false
		}
		gomega.Expect(os.WriteFile(filepath.Join(dir, "fleet-keeper.py"), raw, 0o644)).To(gomega.Succeed())
		return dir, true
	}

	newWorld := func(fx fixture) *world {
		w := &world{root: ginkgo.GinkgoT().TempDir()}
		resolved, err := filepath.EvalSymlinks(w.root)
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		w.root = resolved
		for _, dir := range []string{w.state(), w.register(), w.sessions(), w.projects()} {
			gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
		}
		if fx.setup != nil {
			fx.setup(w)
		}
		return w
	}

	runGo := func(w *world, scripts string, env map[string]string) result {
		for key, value := range env {
			ginkgo.GinkgoT().Setenv(key, value)
		}
		keeper := fleetkeeper.New()
		keeper.Err = &bytes.Buffer{}
		wrapper := env["CLAUDE_WRAPPER_BIN"]
		// The probe and the stand-down read run the same stubs the reference runs.
		keeper.Keepalive = func(ctx context.Context, _ string) (string, int, error) {
			res, err := fleetkeeper.DefaultExec(ctx, wrapper, "fleet-keepalive")
			return res.Stdout, res.Code, err
		}
		keeper.StandDown = func(ctx context.Context, args ...string) (string, string, int, error) {
			res, err := fleetkeeper.DefaultExec(ctx, pythonBin,
				append([]string{filepath.Join(scripts, "manager-liveness.py")}, args...)...)
			return res.Stdout, res.Stderr, res.Code, err
		}
		out, code := keeper.Run(ctx, []string{"--now", strconv.FormatFloat(fixedNow, 'f', -1, 64)})
		return result{exit: code, stdout: out, files: snapshot(w)}
	}

	runPython := func(w *world, scripts string, env map[string]string) result {
		cmd := exec.CommandContext(ctx, pythonBin, filepath.Join(scripts, "fleet-keeper.py"),
			"--now", strconv.FormatFloat(fixedNow, 'f', -1, 64))
		cmd.Env = os.Environ()
		for key, value := range env {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
		var out bytes.Buffer
		cmd.Stdout = &out
		err := cmd.Run()
		code := 0
		if err != nil {
			exitErr, ok := err.(*exec.ExitError)
			gomega.Expect(ok).To(gomega.BeTrue(), "python run failed: %v", err)
			code = exitErr.ExitCode()
		}
		return result{exit: code, stdout: out.String(), files: snapshot(w)}
	}

	for _, fx := range fixtures() {
		ginkgo.It(fx.name, func() {
			scripts, haveReference := scriptsDir()
			goWorld := newWorld(fx)
			got := runGo(goWorld, scripts, envFor(goWorld, scripts, pythonBin, fx.env))
			got.normalize(goWorld.root)

			gomega.Expect(got.exit).To(gomega.Equal(fx.exit), "exit pin; stdout=%q", got.stdout)
			gomega.Expect(strings.SplitN(got.stdout, "\n", 2)[0]).To(gomega.Equal(fx.word), "verdict pin")
			if !haveReference {
				return
			}
			pyWorld := newWorld(fx)
			want := runPython(pyWorld, scripts, envFor(pyWorld, scripts, pythonBin, fx.env))
			want.normalize(pyWorld.root)

			gomega.Expect(got.exit).To(gomega.Equal(want.exit), "exit code")
			gomega.Expect(got.stdout).To(gomega.Equal(want.stdout), "stdout")
			gomega.Expect(keys(got.files)).To(gomega.Equal(keys(want.files)), "state file set")
			for _, name := range keys(want.files) {
				if name == "state/heartbeat" || strings.HasSuffix(name, ".tmp") {
					gomega.Expect(got.files[name]).To(gomega.Equal(want.files[name]), name)
					continue
				}
				gomega.Expect(got.files[name]).To(gomega.Equal(want.files[name]), name)
			}
		})
	}
})

func keys(files map[string]string) []string {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
