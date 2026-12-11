// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package sessionterminate is the daemon's targeted session termination: one
// session id in, one SIGTERM to the pid that session's harness-registry record
// names, out.
//
// It exists so a board can stop a session it is about to take over without
// running its own `ps` scan and signalling a pid itself. That scan was the last
// `exec.Command` in vault-ui's non-test code, and the goal it serves requires
// the board to reach session state only through this daemon — so the resolution
// moves here rather than being reimplemented in the board.
//
// Why this is not managerfleet.Stopper.CloseGuarded: that close is guarded
// against exactly the session a take-over must reach. It refuses a child that is
// mid-turn (`refused:busy-target`) and one parked on an unanswered gate
// (`refused:gate-held`), because an ordinary close must not discard in-flight
// work. A take-over is the opposite request — the operator wants this session
// dead so it can be relaunched — and it is the semantics the board has today.
// What this route adds over a bare kill is the identity check: the pid is
// signalled only when the registry record's procStart still matches the live
// holder, so a recycled pid is never signalled.
package sessionterminate

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"log"
	"os"
	"strconv"
	"strings"
	"syscall"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
)

// The result tokens one terminate answers with. `terminated` and `already-gone`
// are outcomes; every other value is a `refused:` token and means nothing was
// signalled.
const (
	// ResultTerminated is a session whose live process was signalled.
	ResultTerminated = "terminated"
	// ResultAlreadyGone is a session the registry lists with no live holder: the
	// process exited before the request, or its pid now belongs to another
	// process. Nothing was signalled.
	ResultAlreadyGone = "already-gone"
	// ResultRefusedRegistryUnreadable is a registry that could not be read. "Cannot
	// tell" is never reported as "nothing is live": that would answer a take-over
	// with a silent no-op.
	ResultRefusedRegistryUnreadable = "refused:registry-unreadable"
	// ResultRefusedUnknownSession is a session id the registry does not list, and
	// (when a name was supplied) no name that resolves to exactly one session.
	ResultRefusedUnknownSession = "refused:unknown-session"
	// ResultRefusedAmbiguousName is a name that more than one session answers to.
	// Refused rather than guessed, exactly as the board's own name resolution
	// refuses it.
	ResultRefusedAmbiguousName = "refused:ambiguous-name"
	// ResultRefusedIdentityUnproven is a record whose pid is occupied but whose
	// start time cannot be compared, so the pid cannot be proven to be that
	// session's. Signalling it would be a guess at a live process's identity.
	ResultRefusedIdentityUnproven = "refused:identity-unproven"
	// ResultRefusedSignalFailed is a signal the OS refused (typically EPERM).
	ResultRefusedSignalFailed = "refused:signal-failed"
)

// JobName is the `job=` value of the one line every terminate logs.
const JobName = "terminate"

// maxLogDetail caps the detail a terminate's log line carries.
const maxLogDetail = 200

// Registry answers which sessions the harness registry lists, and for each
// whether the pid holding it is still that session. *sessionidentity.Registry
// satisfies it.
//
// The false second result is "the registry could not be read", never "nothing is
// registered" — the two are different facts and only one of them may answer a
// take-over.
type Registry interface {
	Read() (map[string]sessionidentity.Entry, bool)
}

// Signaler delivers SIGTERM to a pid. Injectable so a test can assert the exact
// pid and simulate the failure arms; production uses ProcessSignaler.
type Signaler interface {
	Signal(pid int) error
}

// ProcessSignaler is the real signaler.
type ProcessSignaler struct{}

// Signal sends SIGTERM to pid. The returned error wraps os.ErrProcessDone for a
// dead pid and is a permission error (syscall.EPERM) for a foreign one.
func (ProcessSignaler) Signal(pid int) error {
	process, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return process.Signal(syscall.SIGTERM)
}

// Result is the answer to one terminate request.
type Result struct {
	SessionID string `json:"session_id"`
	// PID is the pid that was resolved, or 0 when none was.
	PID int `json:"pid"`
	// Terminated reports that the signal was delivered. It is false for every
	// refusal and for an already-gone session.
	Terminated bool `json:"terminated"`
	// Result is one of the package's tokens.
	Result string `json:"result"`
	// Detail says more where the token alone does not.
	Detail string `json:"detail"`
}

// Terminator serves one terminate request: the daemon's targeted SIGTERM.
type Terminator struct {
	Registry Registry
	Signaler Signaler
	// Logf writes the one log line. Nil means log.Printf.
	Logf func(line string)
}

// New creates a Terminator over the environment's harness registry.
func New(signaler Signaler) *Terminator {
	return &Terminator{
		Registry: sessionidentity.NewRegistry(""),
		Signaler: signaler,
	}
}

// terminateRequest is the body of one terminate.
type terminateRequest struct {
	SessionID string `json:"session_id"`
	// Name is the fallback target: a card whose launch has not yet recorded a
	// session id still has a tab title, and the registry is the join from that
	// title back to the id.
	Name string `json:"name"`
}

// TerminateSession decodes a `{"session_id": "…", "name": "…"}` body, terminates
// that session and returns the result as JSON. A body that is not that request
// wraps pkg.ErrInvalidTerminateRequest, before anything is signalled.
func (t *Terminator) TerminateSession(ctx context.Context, body []byte) ([]byte, error) {
	var request terminateRequest
	if err := json.Unmarshal(body, &request); err != nil {
		return nil, errors.Wrapf(ctx, pkg.ErrInvalidTerminateRequest,
			"body is not a JSON terminate request: %v", err)
	}
	request.SessionID = strings.TrimSpace(request.SessionID)
	request.Name = strings.TrimSpace(request.Name)
	if err := validateTerminateRequest(ctx, request); err != nil {
		return nil, errors.Wrapf(ctx, err, "validate terminate request")
	}
	result := t.Terminate(ctx, request.SessionID, request.Name)
	t.logf(result)
	encoded, err := json.Marshal(result)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "marshal terminate result")
	}
	return encoded, nil
}

// validateTerminateRequest refuses a request that names neither a session id nor
// a name, or a value that could split a log line.
func validateTerminateRequest(ctx context.Context, request terminateRequest) error {
	if request.SessionID == "" && request.Name == "" {
		return errors.Wrapf(ctx, pkg.ErrInvalidTerminateRequest,
			"neither session_id nor name is set: nothing to terminate")
	}
	for _, value := range []string{request.SessionID, request.Name} {
		if strings.ContainsAny(value, "\r\n\x00") {
			return errors.Wrapf(ctx, pkg.ErrInvalidTerminateRequest,
				"value %q carries a control character", value)
		}
		if len(value) > pkg.MaxOpenBody {
			return errors.Wrapf(ctx, pkg.ErrInvalidTerminateRequest,
				"value is %d bytes, over %d", len(value), pkg.MaxOpenBody)
		}
	}
	return nil
}

// Terminate resolves the target and signals it.
//
// Resolution is two-step, matching the board's own take-over: the session id
// when the registry lists it, else the one session registered under name. Every
// failure is a Result token, never an error — a caller reads the token, and the
// route answers 200 for every well-formed request that got its turn.
func (t *Terminator) Terminate(ctx context.Context, sessionID, name string) Result {
	result := Result{SessionID: sessionID}
	if t.Registry == nil {
		return refuse(result, ResultRefusedRegistryUnreadable,
			"no registry is configured")
	}
	if t.Signaler == nil {
		return refuse(result, ResultRefusedSignalFailed,
			"no signaler is configured")
	}
	entries, ok := t.Registry.Read()
	if !ok {
		return refuse(result, ResultRefusedRegistryUnreadable,
			"the harness session registry could not be read; refusing to answer "+
				"nothing-to-terminate on no evidence")
	}
	entry, resolvedID, refusal := resolveTarget(entries, sessionID, name)
	if refusal != "" {
		return refuse(result, refusal, detailForResolved(refusal, sessionID, name))
	}
	result.SessionID = resolvedID
	result.PID = entry.PID
	return signalTarget(t.Signaler, result, entry)
}

// resolveTarget picks the one entry a request names, with its session id — the
// registry's map key, since an Entry does not carry its own id — or returns the
// refusal token that says why it cannot. An empty token means the entry is
// resolved.
func resolveTarget(
	entries map[string]sessionidentity.Entry,
	sessionID, name string,
) (sessionidentity.Entry, string, string) {
	if sessionID != "" {
		if entry, found := entries[sessionID]; found {
			return entry, sessionID, ""
		}
	}
	if name == "" {
		return sessionidentity.Entry{}, "", ResultRefusedUnknownSession
	}
	var matches []string
	for id, entry := range entries {
		if entry.Name == name {
			matches = append(matches, id)
		}
	}
	switch len(matches) {
	case 0:
		return sessionidentity.Entry{}, "", ResultRefusedUnknownSession
	case 1:
		return entries[matches[0]], matches[0], ""
	default:
		return sessionidentity.Entry{}, "", ResultRefusedAmbiguousName
	}
}

// detailForResolved explains a resolution refusal in one line.
func detailForResolved(token, sessionID, name string) string {
	switch token {
	case ResultRefusedAmbiguousName:
		return "more than one registry entry is named " + strconv.Quote(name) +
			"; refusing to pick one"
	case ResultRefusedUnknownSession:
		if sessionID == "" {
			return "no registry entry is named " + strconv.Quote(name)
		}
		if name == "" {
			return "the registry does not list session " + sessionID
		}
		return "the registry lists neither session " + sessionID +
			" nor an entry named " + strconv.Quote(name)
	default:
		return ""
	}
}

// signalTarget applies the identity check and signals the entry's pid.
func signalTarget(signaler Signaler, result Result, entry sessionidentity.Entry) Result {
	if entry.Alive == nil {
		return refuse(result, ResultRefusedIdentityUnproven,
			"pid "+strconv.Itoa(entry.PID)+" is occupied but its start time cannot be "+
				"compared, so it cannot be proven to be this session's; refusing to "+
				"signal a pid that may belong to another process")
	}
	if !*entry.Alive {
		result.Result = ResultAlreadyGone
		result.Detail = "no live process holds this session id"
		return result
	}
	if err := signaler.Signal(entry.PID); err != nil {
		if stderrors.Is(err, os.ErrProcessDone) {
			result.Result = ResultAlreadyGone
			result.Detail = "the process exited between the registry read and the signal"
			return result
		}
		return refuse(result, ResultRefusedSignalFailed,
			"signal pid "+strconv.Itoa(entry.PID)+": "+err.Error())
	}
	result.Terminated = true
	result.Result = ResultTerminated
	result.Detail = "sent SIGTERM to pid " + strconv.Itoa(entry.PID)
	return result
}

// refuse sets a refusal token and its detail, leaving Terminated false.
func refuse(result Result, token, detail string) Result {
	result.Result = token
	result.Detail = detail
	result.Terminated = false
	return result
}

// logf writes the one line a terminate logs:
//
//	job=terminate action=terminate session=<id or -> pid=<pid or -> result=<r> detail="<first 200 chars>"
func (t *Terminator) logf(result Result) {
	session := result.SessionID
	if session == "" {
		session = "-"
	}
	pid := "-"
	if result.PID != 0 {
		pid = strconv.Itoa(result.PID)
	}
	line := pkg.JobLine(JobName, "terminate",
		"session", session,
		"pid", pid,
		"result", result.Result,
		"detail", strconv.Quote(truncateRunes(result.Detail, maxLogDetail)),
	)
	if t.Logf != nil {
		t.Logf(line)
		return
	}
	log.Printf("%s", line)
}

// truncateRunes keeps the first n runes of s.
func truncateRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n])
}
