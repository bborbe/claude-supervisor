// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"time"
)

// The two probes the topic keep-alive decision rests on, kept as script
// adapters for this iteration.
//
// ⚠️ **Exec'd, not re-derived.** `liveness-oracle.py` answers liveness from the
// attention store's heartbeat endpoint with three on-disk fallbacks, and
// `manager-liveness --state` answers a loop's arm record against a work
// signal. Re-deriving either in Go would put two definitions of one judgement in
// the fleet, and they would disagree — the same reason the flagged tick execs
// `flagged-rows.py`. Their own ports are separate tasks under the same goal.
const (
	// topicProbeTimeout bounds both probes: a hung liveness probe must not wedge a
	// tick. The source's own `PROBE_TIMEOUT` is the same 30 seconds.
	topicProbeTimeout = 30 * time.Second
	// SessionLivenessScript is the liveness instrument.
	SessionLivenessScript = SupervisorScriptsDir + "/liveness-oracle.py"
)

// sessionVerdictByExit is `liveness-oracle.py`'s documented contract: the EXIT
// CODE, not the text.
var sessionVerdictByExit = map[int]string{
	0: SessionVerdictLive,
	1: SessionVerdictAbsent,
	2: SessionVerdictUnknown,
	3: SessionVerdictAmbiguous,
	4: SessionVerdictMalformed,
}

// absentWord is `ABSENT` at the start of a line, on a word boundary.
//
// ⚠️ `ABSENT` is believed only when the instrument also says so in words. Exit 1
// is `ABSENT`'s code and every Python traceback's code, and `ABSENT` is the one
// verdict that authorises a resume — so a crashed instrument would read as a
// dead manager and a second writer would be started over a live one.
// `liveness-oracle.py --check` prints `ABSENT — <message>` to stderr on every
// genuine ABSENT; matched per line and on a word boundary, so `ABSENTEE` and a
// prose mention do not count.
var absentWord = regexp.MustCompile(`^ABSENT\b`)

// scriptRunner is runScript's signature — the seam the session probe test
// injects so the exit-code and ABSENT-corroboration rules are asserted without
// spawning a child.
type scriptRunner func(ctx context.Context, name string, args ...string) (string, string, int, error)

// NewSessionLivenessProbe answers this binary's `liveness-oracle --check <id>`
// subcommand.
//
// An unrunnable or hung probe is UNKNOWN, never ABSENT — the source's own rule,
// and the one that keeps an I/O error from becoming permission to resume.
func NewSessionLivenessProbe(script string) SessionLivenessProbe {
	return newSessionLivenessProbe(script, runScript)
}

func newSessionLivenessProbe(script string, runner scriptRunner) SessionLivenessProbe {
	_ = script
	return func(ctx context.Context, sessionID string) (string, error) {
		probeCtx, cancel := context.WithTimeout(ctx, topicProbeTimeout)
		defer cancel()
		wrapper, err := os.Executable()
		if err != nil {
			return SessionVerdictUnknown, nil
		}
		_, errText, code, err := runner(
			probeCtx, wrapper, "liveness-oracle", "--check", sessionID,
		)
		if err != nil {
			return SessionVerdictUnknown, nil
		}
		return sessionVerdictFromExit(code, errText), nil
	}
}

// sessionVerdictFromExit folds one probe exit code and its stderr into a session
// verdict. The exit code wins over a contradictory stdout; ABSENT is believed
// only when the instrument also says so in words.
func sessionVerdictFromExit(code int, stderr string) string {
	verdict := sessionVerdictByExit[code]
	if verdict == "" {
		return SessionVerdictUnknown
	}
	if verdict == SessionVerdictAbsent && !anyLineMatches(stderr, absentWord) {
		return SessionVerdictUnknown
	}
	return verdict
}

// NewLoopStateProbe answers `manager-liveness --state --subject <s> --branch <b>`.
//
// `--vault` is passed when the caller has one: `--state` answers UNARMED only once
// the subject's page resolves under it, so without the vault a never-armed goal
// whose page lives in another vault reads as a refused, unresolvable name instead
// of an unarmed loop.
//
// An unrecognised word is the INSTRUMENT's answer, not the subject's, so it reads
// as UNREADABLE — never INVALID, which the action ladder restarts a LIVE manager
// on.
func NewLoopStateProbe(invoke ManagerLivenessInvoker) LoopStateProbe {
	return func(ctx context.Context, subject, branch, vault string) (string, string, error) {
		args := []string{"--state", "--subject", subject, "--branch", branch}
		if vault != "" {
			args = append(args, "--vault", vault)
		}
		probeCtx, cancel := context.WithTimeout(ctx, topicProbeTimeout)
		defer cancel()
		out, _, code, err := invoke(probeCtx, args...)
		if err != nil {
			return LoopStateUnreadable, "", nil
		}
		// `--state` exits 0 for every state it can answer, so a non-zero exit is the
		// child dying.
		if code != 0 {
			return LoopStateUnreadable, "", nil
		}
		fields := strings.Split(topicFirstLine(out), "\t")
		state := strings.TrimSpace(fields[0])
		detail := ""
		if len(fields) > 2 {
			detail = strings.TrimSpace(fields[2])
		}
		if !LoopStateKnown(state) {
			return LoopStateUnreadable, detail, nil
		}
		return state, detail, nil
	}
}

// NewLiveSessionNamesProbe answers this binary's `liveness-oracle --list --json`
// subcommand with the names LIVE sessions carry.
//
// ⚠️ **An unreadable roster is `readable=false`, never an empty list.** "No live
// session carries this name" is the answer that licenses an open, so a failed
// probe must be undecidable rather than empty — otherwise an outage spawns a
// duplicate manager over a live one.
func NewLiveSessionNamesProbe(script string) LiveSessionNamesProbe {
	_ = script
	return func(ctx context.Context) ([]string, bool, error) {
		probeCtx, cancel := context.WithTimeout(ctx, topicProbeTimeout)
		defer cancel()
		wrapper, err := os.Executable()
		if err != nil {
			return nil, false, nil
		}
		out, _, code, err := runScript(
			probeCtx, wrapper, "liveness-oracle", "--list", "--json",
		)
		if err != nil || code != 0 {
			return nil, false, nil
		}
		var rows []struct {
			Alive       bool     `json:"alive"`
			Name        string   `json:"name"`
			FormerNames []string `json:"formerNames"`
		}
		if jsonErr := json.Unmarshal([]byte(out), &rows); jsonErr != nil {
			return nil, false, nil
		}
		// A JSON `null` unmarshals to a nil slice with no error; the source treats a
		// non-list as an unreadable roster, and so does this.
		if rows == nil {
			return nil, false, nil
		}
		names := make([]string, 0, len(rows))
		for _, row := range rows {
			if !row.Alive {
				continue
			}
			for _, name := range append([]string{row.Name}, row.FormerNames...) {
				if trimmed := strings.TrimSpace(name); trimmed != "" {
					names = append(names, trimmed)
				}
			}
		}
		return names, true, nil
	}
}

// anyLineMatches reports whether any line of text matches pattern.
func anyLineMatches(text string, pattern *regexp.Regexp) bool {
	for _, line := range strings.Split(text, "\n") {
		if pattern.MatchString(line) {
			return true
		}
	}
	return false
}

// firstLine is text's first line, or "".
func topicFirstLine(text string) string {
	if idx := strings.Index(text, "\n"); idx >= 0 {
		return text[:idx]
	}
	return text
}
