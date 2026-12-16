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
	"strings"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg/answerreach"
	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
)

// The three side effects below sit behind interfaces so the arm and the stop can
// be exercised without a wrapper, a spawn ledger or a registry. Two of the
// defaults still exec an existing Python helper — those scripts belong to other
// ports and are named on the types that use them.

// ReachEmitter emits this session's `wrapper` answer-reach beside an arm.
//
// ⚠️ The ARM is never failed by the reach: the cadence is the liveness reading
// and must land even when the wrapper is down, so an implementation reports on
// w and returns. The bool is whether a reach was WRITTEN, which is a separate
// fact — the caller turns `false` into a non-zero exit, so a caller checking
// status cannot read success while the reach file is stale.
type ReachEmitter interface {
	Emit(ctx context.Context, sessionID string, w io.Writer) bool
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
	// now stamps the reach record. Injected so a test asserts the exact `ts` the
	// deleted script wrote, rather than a wall clock it cannot reproduce.
	now libtime.CurrentDateTimeGetter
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
		now:        libtime.NewCurrentDateTime(),
	}
}

// Emit POSTs the sentinel answer and reports whether a reach was written.
//
// `false` means the file is unchanged, and every branch that returns it has
// already printed why on w. The caller must turn it into a non-zero exit: a
// reach that did not land is exactly the state a caller checking status would
// otherwise read as success.
func (e *httpReachEmitter) Emit(ctx context.Context, sessionID string, w io.Writer) bool {
	raw := e.getenv("SUPERVISOR_WRAPPER_URL")
	if raw == "" {
		raw = "http://localhost:18090"
	}
	base := originOf(raw)
	if base == "" {
		fmt.Fprintf(w, "reach: SUPERVISOR_WRAPPER_URL %s is not an origin — no wrapper reach written\n",
			pyRepr(raw))
		return false
	}
	endpoint := base + "/api/1.0/sessions/" +
		strings.ReplaceAll(url.QueryEscape(sessionID), "+", "%20") + "/answer"
	body := []byte(`{"request_id": "answer-path-reach-sentinel", "behavior": "allow"}`)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		fmt.Fprintf(w, "reach: wrapper call failed (%v) — no wrapper reach written\n", err)
		return false
	}
	request.Header.Set("content-type", "application/json")
	response, err := e.client.Do(request)
	if err != nil {
		fmt.Fprintf(w, "reach: wrapper call failed (%v) — no wrapper reach written\n", err)
		return false
	}
	status := response.StatusCode
	_ = response.Body.Close()
	// In-process since 2026-12-13 — `scripts/answer-reach.py` is deleted. The contract
	// is unchanged: only 404/409 write a reach, and every other status writes nothing
	// without being an error. A refused or failed command must not look like a delivery.
	recorded, reason := answerreach.RecordWrapper(ctx, sessionID, status, e.now.Now(), e.getenv)
	if !recorded {
		fmt.Fprintf(w, "reach: %s — no wrapper reach written\n", reason)
	}
	return recorded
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

// notWiredLister is the default when no caller injects a lister.
//
// It reports UNKNOWN, never "none live": the guard that reads it must refuse a
// stand-down it could not check, and an empty answer would let one through. Every
// production caller passes the Go lister with WithWorkers.
type notWiredLister struct{}

func (notWiredLister) LiveWorkers(context.Context, string) ([]string, bool) {
	return nil, false
}

// NewNotWiredLiveWorkers is the fail-closed default. A caller that can supply the
// Go lister should pass it with WithWorkers; one that cannot gets a refusal rather
// than a silent "no workers".
func NewNotWiredLiveWorkers() LiveWorkerLister { return notWiredLister{} }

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
