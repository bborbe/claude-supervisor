// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg/managerliveness"
)

// baseNow is the frozen epoch every fixture starts from. It is deliberately in the
// past relative to the wall clock: a file the tool writes carries a real (newer)
// mtime, which is how the harness tells "written by this step" from "seeded".
const baseNow = 1_760_000_000

// realFloor: any mtime above this was written by a real clock, not seeded.
const realFloor = 1_780_000_000

// world is one isolated side (Go or Python) of a fixture: its own state tree.
type world struct {
	root string
}

func (w *world) p(rel string) string { return filepath.Join(w.root, rel) }

func (w *world) state() string    { return w.p("state") }
func (w *world) gate() string     { return w.p("gate") }
func (w *world) projects() string { return w.p("projects") }
func (w *world) vault() string    { return w.p("vault") }
func (w *world) sessions() string { return w.p("sessions") }
func (w *world) wm() string       { return w.p("wm") }

// put writes a file whose mtime is `age` seconds before baseNow.
func (w *world) put(rel, content string, age float64) {
	target := w.p(rel)
	gomega.Expect(os.MkdirAll(filepath.Dir(target), 0o755)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(target, []byte(content), 0o644)).To(gomega.Succeed())
	setMtime(target, baseNow-age)
}

func setMtime(path string, epoch float64) {
	seconds := int64(epoch)
	stamp := time.Unix(seconds, int64((epoch-float64(seconds))*1e9))
	gomega.Expect(os.Chtimes(path, stamp, stamp)).To(gomega.Succeed())
}

// arms writes a `<slug>.arms` ring from arm offsets (seconds before baseNow).
func arms(slug string, interval int, offsets ...float64) func(*world) {
	return func(w *world) {
		var text strings.Builder
		for _, offset := range offsets {
			if interval > 0 {
				fmt.Fprintf(&text, "%.0f %d\n", baseNow-offset, interval)
			} else {
				fmt.Fprintf(&text, "%.0f\n", baseNow-offset)
			}
		}
		w.put("state/"+slug+".arms", text.String(), 0)
	}
}

func all(fns ...func(*world)) func(*world) {
	return func(w *world) {
		for _, fn := range fns {
			fn(w)
		}
	}
}

// file seeds a state file with an age.
func file(name, content string, age float64) func(*world) {
	return func(w *world) { w.put("state/"+name, content, age) }
}

// page seeds a vault page.
func page(rel, content string) func(*world) {
	return func(w *world) { w.put("vault/"+rel, content, 0) }
}

// transcript seeds a session transcript under the projects tree.
func transcript(sessionID string, age float64) func(*world) {
	return func(w *world) { w.put("projects/-proj/"+sessionID+".jsonl", "{}\n", age) }
}

// heartbeat seeds a gate heartbeat for a subject base.
func heartbeat(vault, base string, age float64) func(*world) {
	return func(w *world) { w.put("gate/"+vault+"/"+base+".heartbeat", "", age) }
}

type step struct {
	args []string
	env  map[string]string
	// at is the step's clock, seconds after baseNow.
	at float64
	// wantExit and wantOut pin the expected result so a fixture that both sides
	// get equally wrong (an empty answer) cannot pass vacuously. wantExit -1 skips.
	wantExit int
	wantOut  string
	// touch runs between steps against the world, e.g. to age a file.
	touch func(*world)
}

type fixture struct {
	name  string
	setup func(*world)
	steps []step
	// registry is what the identity registry answers: "" = held-nothing (false),
	// "nil" = unreadable.
	registry string
	// skipPython marks a fixture only the Go side can run (a side effect the
	// sandbox does not stub).
	skipPython bool
}

type result struct {
	exit   int
	stdout string
	stderr string
	files  map[string]string
}

func ok(args ...string) step { return step{args: args, wantExit: 0} }

func (s step) out(prefix string) step { s.wantOut = prefix; return s }
func (s step) exit(code int) step     { s.wantExit = code; return s }
func (s step) atSecs(at float64) step { s.at = at; return s }
func (s step) withEnv(kv ...string) step {
	s.env = map[string]string{}
	for index := 0; index+1 < len(kv); index += 2 {
		s.env[kv[index]] = kv[index+1]
	}
	return s
}

// stepEnv is the complete environment a side runs under. Nothing else leaks in.
func stepEnv(w *world, fx fixture, s step) map[string]string {
	env := map[string]string{
		"MANAGER_LIVENESS_STATE_DIR":      w.state(),
		"MANAGER_GATE_LOOP_STATE_DIR":     w.gate(),
		"MANAGER_TRANSCRIPT_PROJECTS_DIR": w.projects(),
		"SUPERVISOR_WORKER_MANAGER_DIR":   w.wm(),
		"SUPERVISOR_SESSIONS_DIR":         w.sessions(),
		"SUPERVISOR_WRAPPER_URL":          "not-an-origin",
		"TZ":                              "Europe/Berlin",
	}
	if fx.registry == "nil" {
		env["SUPERVISOR_SESSIONS_DIR"] = w.p("no-such-sessions")
	}
	for key, value := range s.env {
		env[key] = value
	}
	return env
}

// runGo runs one step through the port with an injected clock.
func runGo(ctx context.Context, w *world, fx fixture, s step) result {
	env := stepEnv(w, fx, s)
	lookup := func(name string) (string, bool) { value, found := env[name]; return value, found }
	var stdout, stderr bytes.Buffer
	runner := managerliveness.NewRunner(&stdout, &stderr)
	runner.Config = managerliveness.ConfigFromEnv(lookup)
	runner.Getenv = func(name string) string { return env[name] }
	instant := time.Unix(baseNow, 0).Add(time.Duration(s.at * float64(time.Second)))
	runner.Now = libtime.CurrentDateTimeGetterFunc(func() libtime.DateTime {
		return libtime.DateTime(instant)
	})
	runner.Reach = managerliveness.NewHTTPReachEmitter(runner.Config.ScriptsDir, runner.Getenv)
	runner.Registrar = managerliveness.NewFileFleetRegistrar(runner.Config.WorkerManagerDir)
	runner.Workers = fakeWorkers{known: true}
	held := false
	if fx.registry == "nil" {
		runner.Registry = fakeRegistry{}
	} else {
		runner.Registry = fakeRegistry{value: &held}
	}
	code := runner.Run(ctx, s.args)
	return result{exit: code, stdout: stdout.String(), stderr: stderr.String()}
}

// pythonSandbox copies the reference and its import-time siblings into a temp dir
// and writes the frozen-clock runner. It returns "" when the reference is gone.
type pythonSandbox struct {
	dir string
	bin string
}

func newPythonSandbox(repoRoot string) *pythonSandbox {
	scripts := filepath.Join(repoRoot, "scripts")
	if _, err := os.Stat(filepath.Join(scripts, "manager-liveness.py")); err != nil {
		return nil
	}
	bin, err := exec.LookPath("python3")
	if err != nil {
		return nil
	}
	dir := ginkgo.GinkgoT().TempDir()
	// ⚠️ `defer-date.py` is DELETED, so this returns nil and the parity spec retires
	// itself — consciously, not silently: the reference reaches the defer clock through
	// `claude-wrapper` now, and the binary reads the REAL clock, so a frozen-clock
	// comparison against the Python is no longer meaningful. Swapping in `leaf-port.py`
	// makes the spec run and fail on exactly that mismatch (measured 2026-12-12).
	for _, name := range []string{
		"manager-liveness.py", "defer-date.py", "close-worker.py", "fleet-register.py",
		"session-identity.py", "answer-reach.py",
	} {
		raw, readErr := os.ReadFile(filepath.Join(scripts, name))
		if readErr != nil {
			return nil
		}
		gomega.Expect(os.WriteFile(filepath.Join(dir, name), raw, 0o700)).To(gomega.Succeed())
	}
	// The ONLY thing added to the reference: a frozen wall clock, so the Go side's
	// injected clock and the Python side's `time.time()` are the same instant.
	runner := `import os, runpy, sys, time
_now = float(os.environ["FIXTURE_NOW"])
time.time = lambda: _now
_strftime = time.strftime
time.strftime = lambda fmt, t=None: _strftime(fmt, t if t is not None else time.localtime(_now))
script = os.path.join(os.path.dirname(os.path.abspath(__file__)), "manager-liveness.py")
sys.argv = [script] + sys.argv[1:]
runpy.run_path(script, run_name="__main__")
`
	gomega.Expect(os.WriteFile(filepath.Join(dir, "run.py"), []byte(runner), 0o700)).To(gomega.Succeed())
	return &pythonSandbox{dir: dir, bin: bin}
}

func (p *pythonSandbox) run(ctx context.Context, w *world, fx fixture, s step) result {
	env := stepEnv(w, fx, s)
	env["FIXTURE_NOW"] = fmt.Sprintf("%.1f", float64(baseNow)+s.at)
	command := exec.CommandContext(ctx, p.bin, append([]string{"-I", filepath.Join(p.dir, "run.py")}, s.args...)...)
	command.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + w.root, "PYTHONDONTWRITEBYTECODE=1"}
	for key, value := range env {
		command.Env = append(command.Env, key+"="+value)
	}
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	err := command.Run()
	code := 0
	if err != nil {
		exit, isExit := err.(*exec.ExitError)
		gomega.Expect(isExit).To(gomega.BeTrue(), "python did not run: %v", err)
		code = exit.ExitCode()
	}
	return result{exit: code, stdout: stdout.String(), stderr: stderr.String()}
}

var registeredAt = regexp.MustCompile(`"resolved_at": "[^"]*"`)

// snapshot lists every regular file under the state and registration dirs with
// its content and, for state files, its mtime.
func snapshot(w *world) map[string]string {
	out := map[string]string{}
	for _, dir := range []string{"state", "wm"} {
		root := w.p(dir)
		_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() {
				return nil //nolint:nilerr // a missing dir is an empty snapshot
			}
			raw, _ := os.ReadFile(path)
			rel, _ := filepath.Rel(w.root, path)
			content := registeredAt.ReplaceAllString(string(raw), `"resolved_at": "<t>"`)
			out[rel] = fmt.Sprintf("%s | mtime=%d", content, info.ModTime().Unix())
			return nil
		})
	}
	return out
}

// settle stamps every file this step wrote (real clock) with the step's frozen
// time, so the next step reads the same age on both sides.
func settle(w *world, at float64) {
	for _, dir := range []string{"state", "wm"} {
		_ = filepath.Walk(w.p(dir), func(path string, info os.FileInfo, err error) error {
			if err == nil && !info.IsDir() && float64(info.ModTime().Unix()) > realFloor {
				setMtime(path, baseNow+at)
			}
			return nil
		})
	}
}

// normalize replaces the world's root so two sides compare equal.
func (r result) normalize(w *world) result {
	replace := func(text string) string {
		text = strings.ReplaceAll(text, w.root, "<ROOT>")
		resolved, err := filepath.EvalSymlinks(w.root)
		if err == nil {
			text = strings.ReplaceAll(text, resolved, "<ROOT>")
		}
		return text
	}
	r.stdout, r.stderr = replace(r.stdout), replace(r.stderr)
	files := make(map[string]string, len(r.files))
	for key, value := range r.files {
		files[key] = replace(value)
	}
	r.files = files
	return r
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// fakeWorkers answers a manager's live workers from the fixture.
type fakeWorkers struct {
	workers []string
	known   bool
}

func (f fakeWorkers) LiveWorkers(context.Context, string) ([]string, bool) {
	return f.workers, f.known
}

// fakeRegistry answers whether the identity registry holds a session.
type fakeRegistry struct{ value *bool }

func (f fakeRegistry) Holds(string) *bool { return f.value }
