// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package heartbeatstate records what a session is doing, for the heartbeat timer to read.
//
// The supervisor's heartbeat timer stamps a session every 30 s so any process can decide
// liveness from the stamp's age alone. Age answers *is it alive*; it cannot answer *what is
// it doing*, because the timer fires on a clock rather than on an event. This package is the
// event half: a Claude Code hook calls it, it records the state, and the next timer tick
// carries that state onto the stamp.
//
//	UserPromptSubmit -> busy                  (a turn started)
//	Stop             -> idle                  (the turn ended, waiting for the next prompt)
//	Notification     -> notification          (a real prompt records waiting-on-operator;
//	                                           an idle reminder records nothing)
//	SessionEnd       -> clear                 (the session is over — unlink its record)
//
// ⚠️ **Fail-open, and silent.** This runs inside the operator's turn on every prompt and
// every stop. A hook that blocks, prompts, or exits non-zero degrades the session it is
// meant to observe — so every failure path here returns 0 having done nothing. The cost of
// a missed write is one stamp reporting a stale state for up to 30 s, which is strictly
// better than a hook that stalls a turn.
//
// ⚠️ **The state is passed as an ARGUMENT, not read from the hook payload.** The manifest
// entry already knows which event it is; inferring it from `hook_event_name` would add a
// dependency on a field this repo has never verified is present. An unknown argument writes
// nothing rather than guessing a state. The one exception is the `notification` mode: the
// manifest cannot know which kind of Notification fired, so it passes `notification` and
// `notificationState` reads `notification_type` from the payload — a field the installed
// Claude Code sends (attention-log.py reads it the same way).
//
// ⚠️ **`idle_prompt` is NOT waiting on the operator.** Claude Code emits it about 60 s
// after a turn ends, and recording `waiting-on-operator` for it flipped an untouched tab's
// record to `busy` with no open question (observed 2026-12-22, session 0fcca9f0).
package heartbeatstate

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"
)

// The vocabulary the heartbeat contract names. An argument outside it is a caller bug, not
// a value to repair.
const (
	// StateBusy is a turn that started.
	StateBusy = "busy"
	// StateIdle is a turn that ended, waiting for the next prompt.
	StateIdle = "idle"
	// StateWaitingOnOperator is an open permission prompt or question.
	StateWaitingOnOperator = "waiting-on-operator"
	// StateClear is a COMMAND, not a state: the SessionEnd hook calls it so a finished
	// session leaves nothing behind.
	StateClear = "clear"
	// StateNotification is a MODE, not a state: the Notification hook passes it so the
	// wrapper reads `notification_type` from the payload and records `waiting-on-operator`
	// only for a prompt that parks the session on a person.
	StateNotification = "notification"
)

// stampFormat is Python's `datetime.now(timezone.utc).isoformat()` with `+00:00` replaced
// by `Z` — microseconds, not RFC3339's whole seconds.
const stampFormat = "2006-01-02T15:04:05.000000Z"

// sessionIDPattern is what a session id may look like before it becomes a FILENAME.
//
// ⚠️ The id arrives from the hook payload, so it is untrusted input on a path-join. Without
// this, a `../` component or a leading `/` writes outside the state directory. The guard is
// applied on the CLEAR path as well as the write path, because both build a filename.
//
// Shape-only rather than a UUID pattern: a stricter rule would reject ids the registry
// genuinely holds.
var sessionIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// AllowedStates is the vocabulary `Run` accepts as a state.
var AllowedStates = []string{StateBusy, StateIdle, StateWaitingOnOperator}

// SafeSessionID returns the id when it can safely become a filename, else "".
//
// A bare `.` or `..` passes the character class and must be refused explicitly — it is a
// valid path component that resolves to a directory rather than a file.
func SafeSessionID(raw string) string {
	if raw == "" || raw == "." || raw == ".." {
		return ""
	}
	if !sessionIDPattern.MatchString(raw) {
		return ""
	}
	return raw
}

// StateDir returns the directory the timer reads.
//
// ⚠️ The XDG resolution and the override name match what the supervisor server uses, so a
// hook and the stamp timer cannot disagree about the path — a disagreement would look
// exactly like a hook that never fired.
func StateDir() string {
	if override := os.Getenv("SUPERVISOR_HEARTBEAT_STATE_DIR"); override != "" {
		return override
	}
	stateHome := os.Getenv("XDG_STATE_HOME")
	if stateHome == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return filepath.Join("claude-supervisor", "heartbeat-state")
		}
		stateHome = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(stateHome, "claude-supervisor", "heartbeat-state")
}

// payloadFromStdin decodes the hook JSON.
//
// ⚠️ Read only when stdin is not a TTY. Run by hand — which is how this gets tested — stdin
// is the terminal, and decoding would block waiting for a line that never comes.
func payloadFromStdin(stdin io.Reader, isTTY bool) map[string]interface{} {
	if isTTY {
		return nil
	}
	var payload map[string]interface{}
	if err := json.NewDecoder(stdin).Decode(&payload); err != nil {
		return nil
	}
	return payload
}

// payloadString reads one string field from a decoded hook payload.
func payloadString(payload map[string]interface{}, key string) string {
	if payload == nil {
		return ""
	}
	if value, ok := payload[key].(string); ok {
		return value
	}
	return ""
}

// SessionIDFromStdin returns the calling session's id from the hook JSON.
func SessionIDFromStdin(stdin io.Reader, isTTY bool) string {
	return payloadString(payloadFromStdin(stdin, isTTY), "session_id")
}

// notificationState maps Claude Code's `notification_type` onto the state the Notification
// hook records, or "" when the notification is not a wait on a person.
//
// ⚠️ `idle_prompt` is NOT an ask — it fires about 60 s after a turn ends, and recording
// `waiting-on-operator` for it flipped an untouched tab's record to `busy` with no open
// question. Only the prompt kinds that park the session on a person are a wait; everything
// else, the idle reminder included, writes nothing so the state the Stop hook set stands.
func notificationState(notificationType string) string {
	switch notificationType {
	case "permission_prompt", "elicitation_dialog", "elicitation_url_dialog", "agent_needs_input":
		return StateWaitingOnOperator
	default:
		return ""
	}
}

// Run performs one hook call and returns the process exit.
//
// The return is always 0: see the fail-open note on the package.
func Run(argv []string, stdin io.Reader, isTTY bool, now time.Time) int {
	// The Python read `argv[1]` because `argv[0]` was the script path. A subcommand's
	// argv carries no program name, so the state is the FIRST element here — indexing
	// at 1 would silently read nothing and write no record.
	state := ""
	if len(argv) > 0 {
		state = argv[0]
	}

	// ⚠️ The kill switch, mirroring `SUPERVISOR_PERMISSION_POLL=off` on the sibling
	// PermissionRequest hook in the same manifest. Without it the only way to stop four
	// spawns per turn — for EVERY session on the machine, `Notification` included — is to
	// edit a plugin manifest, which is not a lever an operator can reach in the moment.
	if os.Getenv("SUPERVISOR_HEARTBEAT_STATE") == "off" {
		return 0
	}

	if state == StateClear {
		sessionID := SafeSessionID(SessionIDFromStdin(stdin, isTTY))
		if sessionID == "" {
			return 0
		}
		// Fail-open: an unclearable record costs a stale file, which is strictly better
		// than failing the turn that is ending.
		_ = os.Remove(filepath.Join(StateDir(), sessionID+".json"))
		return 0
	}

	// ⚠️ The payload is decoded ONCE: the notification mode needs `notification_type` and
	// every mode needs `session_id`, and a second decode would read an exhausted stream.
	payload := payloadFromStdin(stdin, isTTY)
	if state == StateNotification {
		state = notificationState(payloadString(payload, "notification_type"))
	}

	if !isAllowedState(state) {
		return 0
	}

	sessionID := SafeSessionID(payloadString(payload, "session_id"))
	if sessionID == "" {
		// No usable id means there is nothing to key the record on — and an id carrying a
		// path separator is the one input that could write outside this directory.
		return 0
	}

	directory := StateDir()
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return 0
	}
	target := filepath.Join(directory, sessionID+".json")
	// ⚠️ The temp name carries the PID. A per-session name alone is NOT enough for
	// atomicity: two hooks for one session can overlap — `Stop` and `Notification` land
	// together — and a plain truncating write would let the second truncate the first's
	// file, the first rename it into place, and the published record be the second's
	// partial content.
	temp := filepath.Join(directory, "."+sessionID+".json."+pid()+".tmp")
	body, err := json.Marshal(map[string]string{
		"session_id": sessionID,
		"state":      state,
		"at":         now.UTC().Format(stampFormat),
	})
	if err != nil {
		return 0
	}
	body = append(body, '\n')
	if err := os.WriteFile(temp, body, 0o644); err != nil {
		_ = os.Remove(temp)
		return 0
	}
	if err := os.Rename(temp, target); err != nil {
		_ = os.Remove(temp)
		return 0
	}
	return 0
}

// isAllowedState reports whether state is one of the three the contract names.
func isAllowedState(state string) bool {
	for _, allowed := range AllowedStates {
		if state == allowed {
			return true
		}
	}
	return false
}

// pid renders the process id.
func pid() string {
	return strconv.Itoa(os.Getpid())
}
