// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
)

// The three side effects below sit behind interfaces so the arm and the stop can
// be exercised without a wrapper, a spawn ledger or a registry. Two of the
// defaults still exec an existing Python helper — those scripts belong to other
// ports and are named on the types that use them.

// ReachEmitter emits this session's `wrapper` answer-reach beside an arm.
//
// ⚠️ Best-effort, never fatal: an arm is the liveness reading and must succeed
// even when the wrapper is down, so an implementation reports on w and returns.
type ReachEmitter interface {
	Emit(ctx context.Context, sessionID string, w io.Writer)
}

// FleetRegistrar writes the fleet tier's `worker-manager` registration — the
// record `answer-path-check.py` gates every headless spawn on.
type FleetRegistrar interface {
	Register(ctx context.Context, sessionID, vault string, now time.Time) error
}

// LiveWorkerLister counts the live workers a manager spawned.
//
// known is false when the ledger or liveness could not be read: that is NOT
// "none live", and the caller must not refuse on it nor stand down silently.
type LiveWorkerLister interface {
	LiveWorkers(ctx context.Context, managerSessionID string) (workers []string, known bool)
}

// SessionRegistry answers whether the identity registry still holds a session.
//
// The result is a three-state: true (a non-dead entry exists), false (read, and
// no non-dead entry), nil (could not tell — never a death verdict).
type SessionRegistry interface {
	Holds(sessionID string) *bool
}

// ---- answer-reach ----

type httpReachEmitter struct {
	scriptsDir string
	getenv     func(string) string
	client     *http.Client
}

// NewHTTPReachEmitter POSTs the sentinel answer to the wrapper and records the
// status through `scripts/answer-reach.py`.
//
// ⚠️ **Python exec:** the recorder (`answer-reach.py`) is another script's
// concern and is still exec'd, with the same arguments the reference passes.
func NewHTTPReachEmitter(scriptsDir string, getenv func(string) string) ReachEmitter {
	return &httpReachEmitter{
		scriptsDir: scriptsDir,
		getenv:     getenv,
		client:     &http.Client{Timeout: 10 * time.Second},
	}
}

func (e *httpReachEmitter) Emit(ctx context.Context, sessionID string, w io.Writer) {
	raw := e.getenv("SUPERVISOR_WRAPPER_URL")
	if raw == "" {
		raw = "http://localhost:18090"
	}
	base := originOf(raw)
	if base == "" {
		fmt.Fprintf(w, "reach: SUPERVISOR_WRAPPER_URL %s is not an origin — no wrapper reach written\n",
			pyRepr(raw))
		return
	}
	endpoint := base + "/api/1.0/sessions/" +
		strings.ReplaceAll(url.QueryEscape(sessionID), "+", "%20") + "/answer"
	body := []byte(`{"request_id": "answer-path-reach-sentinel", "behavior": "allow"}`)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		fmt.Fprintf(w, "reach: wrapper call failed (%v) — no wrapper reach written\n", err)
		return
	}
	request.Header.Set("content-type", "application/json")
	response, err := e.client.Do(request)
	if err != nil {
		fmt.Fprintf(w, "reach: wrapper call failed (%v) — no wrapper reach written\n", err)
		return
	}
	status := response.StatusCode
	_ = response.Body.Close()
	recorder := filepath.Join(e.scriptsDir, "answer-reach.py")
	runCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	command := exec.CommandContext(
		runCtx, pythonBinary(), recorder, "--session-id", sessionID, "--status", strconv.Itoa(status),
	)
	if err := command.Run(); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			fmt.Fprintf(w, "reach: recorder could not run (%v) — no wrapper reach written\n", err)
		}
	}
}

// originOf returns `scheme://netloc` or "" when raw is not an origin.
func originOf(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return ""
	}
	netloc := parsed.Host
	if parsed.User != nil {
		netloc = parsed.User.String() + "@" + netloc
	}
	return parsed.Scheme + "://" + netloc
}

// ---- fleet registration ----

type fileFleetRegistrar struct{ dir string }

// NewFileFleetRegistrar writes the registration natively: the same JSON, the
// same `0o600` + `O_EXCL|O_NOFOLLOW` temp file and rename the Python writer uses.
func NewFileFleetRegistrar(dir string) FleetRegistrar { return &fileFleetRegistrar{dir: dir} }

func (r *fileFleetRegistrar) Register(
	ctx context.Context,
	sessionID, vault string,
	now time.Time,
) error {
	if sessionID == "" || sessionID == "." || sessionID == ".." ||
		strings.ContainsAny(sessionID, "/\\\x00") {
		return errors.Errorf(ctx, "session id %s is not a bare filename", pyRepr(sessionID))
	}
	if err := os.MkdirAll(r.dir, 0o755); err != nil {
		return errors.Wrapf(ctx, err, "create %s failed", r.dir)
	}
	payload := "{\n" +
		`  "branch": "fleet",` + "\n" +
		`  "resolved_at": ` + pyJSONString(isoWithMicros(now.UTC())) + ",\n" +
		`  "subject": "Fleet Manager",` + "\n" +
		`  "vault": ` + pyJSONString(vault) + "\n" +
		"}\n"
	target := filepath.Join(r.dir, sessionID+".json")
	temp := fmt.Sprintf("%s.tmp.%d", target, os.Getpid())
	_ = os.Remove(temp)
	handle, err := os.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|noFollow, 0o600)
	if err != nil {
		return errors.Wrapf(ctx, err, "open %s failed", temp)
	}
	if _, err := handle.WriteString(payload); err != nil {
		_ = handle.Close()
		_ = os.Remove(temp)
		return errors.Wrapf(ctx, err, "write %s failed", temp)
	}
	if err := handle.Close(); err != nil {
		_ = os.Remove(temp)
		return errors.Wrapf(ctx, err, "close %s failed", temp)
	}
	if err := os.Rename(temp, target); err != nil {
		_ = os.Remove(temp)
		return errors.Wrapf(ctx, err, "rename %s failed", temp)
	}
	return nil
}

// isoWithMicros is Python's `datetime.isoformat()` for an aware UTC value.
func isoWithMicros(t time.Time) string {
	text := t.Format("2006-01-02T15:04:05")
	if micros := t.Nanosecond() / 1000; micros != 0 {
		text += fmt.Sprintf(".%06d", micros)
	}
	return text + "+00:00"
}

// ---- live spawned workers ----

type pythonLiveWorkers struct{ scriptsDir string }

// loadLiveWorkers imports `close-worker.py` by path and prints its
// `read_live_spawned_workers` answer as JSON (`null` = could not be counted).
const loadLiveWorkers = `import importlib.util, json, sys
spec = importlib.util.spec_from_file_location("close_worker", sys.argv[1])
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)
print(json.dumps(module.read_live_spawned_workers(sys.argv[2])))
`

// NewPythonLiveWorkers counts a manager's live workers through
// `close-worker.py`'s `read_live_spawned_workers`.
//
// ⚠️ **Python exec:** that join (spawn ledger + registry ∪ heartbeat) belongs to
// the close-worker port. Re-deriving it here would put two definitions of "live
// worker" in the fleet, so this execs the one that exists until it is ported.
func NewPythonLiveWorkers(scriptsDir string) LiveWorkerLister {
	return &pythonLiveWorkers{scriptsDir: scriptsDir}
}

func (l *pythonLiveWorkers) LiveWorkers(
	ctx context.Context,
	managerSessionID string,
) ([]string, bool) {
	runCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	command := exec.CommandContext(
		runCtx, pythonBinary(), "-c", loadLiveWorkers,
		filepath.Join(l.scriptsDir, "close-worker.py"), managerSessionID,
	)
	output, err := command.Output()
	if err != nil {
		return nil, false
	}
	text := strings.TrimSpace(string(output))
	if idx := strings.LastIndex(text, "\n"); idx >= 0 {
		text = strings.TrimSpace(text[idx+1:])
	}
	if text == "null" {
		return nil, false
	}
	var workers []string
	if err := decodeJSON([]byte(text), &workers); err != nil {
		return nil, false
	}
	return workers, true
}

// defaultPython is the interpreter the daemon's other script ticks use.
const defaultPython = "/opt/homebrew/bin/python3"

// pythonBinary resolves the interpreter: MANAGER_LIVENESS_PYTHON when set and
// non-empty, else the daemon's own homebrew python, so on the laptop the result
// does not depend on the caller's shell (a pyenv shim has no `-c` import path).
// Only where that interpreter is absent (a Linux CI runner) does PATH decide.
func pythonBinary() string {
	if value := os.Getenv("MANAGER_LIVENESS_PYTHON"); value != "" {
		return expandUser(value)
	}
	if _, err := os.Stat(defaultPython); err == nil {
		return defaultPython
	}
	if path, err := exec.LookPath("python3"); err == nil {
		return path
	}
	return defaultPython
}

// ---- identity registry ----

type identityRegistry struct{ registry *sessionidentity.Registry }

// NewIdentityRegistry reads the session registry through the one reader.
func NewIdentityRegistry() SessionRegistry {
	return &identityRegistry{registry: sessionidentity.NewRegistry("")}
}

func (r *identityRegistry) Holds(sessionID string) *bool {
	entries, ok := r.registry.Read()
	if !ok {
		return nil
	}
	for key, entry := range entries {
		if !strings.EqualFold(key, sessionID) {
			continue
		}
		if entry.Alive == nil || *entry.Alive {
			held := true
			return &held
		}
	}
	held := false
	return &held
}
