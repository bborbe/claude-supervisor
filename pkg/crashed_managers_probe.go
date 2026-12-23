// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/attentionaskbin"
)

// The two instruments and the poster the crashed-managers scan rests on, kept as
// script adapters for this iteration.
//
// ⚠️ **Exec'd, not re-derived.** `liveness-oracle.py` answers whether a session
// still exists, `claude-wrapper manager-liveness --state` answers a loop's arm record, and
// `attention-ask` owns the store's dedup and card schema. Re-deriving any of
// them in Go would put two definitions of one judgement in the fleet, and they
// would disagree. Their own ports are separate tasks under the same goal.
const (
	// crashedProbeTimeout bounds a liveness/cadence probe. The source's own
	// PROBE_TIMEOUT is the same 30 seconds.
	crashedProbeTimeout = 30 * time.Second
	// crashedPostTimeout bounds the card post. The source's own POST_TIMEOUT is 60.
	crashedPostTimeout = 60 * time.Second

	crashedStateDirEnv             = "MANAGER_LIVENESS_STATE_DIR"
	crashedAttentionPostRefusedFmt = "attention-ask refused: %s"
)

// crashedSessionVerdicts is `liveness-oracle.py --check`'s documented exit-code
// contract: the EXIT CODE, not the text, carries all five verdicts.
var crashedSessionVerdicts = map[int]string{
	0: "LIVE",
	1: "ABSENT",
	2: "UNKNOWN",
	3: "AMBIGUOUS",
	4: "MALFORMED",
}

// crashedDefaultProbes builds the live wiring for one scan.
func crashedDefaultProbes(vault, stateDir string) CrashedManagersProbes {
	return CrashedManagersProbes{
		CadenceState: func(ctx context.Context, name, branch string) (string, string) {
			return crashedCadenceState(ctx, name, branch, vault, stateDir)
		},
		SessionState: crashedSessionState,
		Post:         crashedPost,
	}
}

// crashedCadenceState answers `claude-wrapper manager-liveness --state` for one
// subject, and its detail (`age=…s limit=…s`).
//
// The subcommand is this same binary, so `os.Executable()` runs the Go port
// directly — no interpreter, no script. The state dir is passed through
// MANAGER_LIVENESS_STATE_DIR so the probe reads the same store the scan
// enumerated — without it a caller running a custom `--state-dir` would classify
// every subject from the DEFAULT store.
func crashedCadenceState(
	ctx context.Context,
	name, branch, vault, stateDir string,
) (string, string) {
	probeCtx, cancel := context.WithTimeout(ctx, crashedProbeTimeout)
	defer cancel()
	args := []string{"--state", "--subject", name, "--branch", branch}
	if vault != "" {
		args = append(args, "--vault", vault)
	}
	wrapper, err := os.Executable()
	if err != nil {
		return CrashedProbeFailed, ""
	}
	env := append(StripWorkerCredentialEnv(os.Environ(), nil), crashedStateDirEnv+"="+stateDir)
	out, _, code, err := crashedRunEnv(
		probeCtx, env, wrapper, append([]string{"manager-liveness"}, args...)...,
	)
	if err != nil || code != 0 {
		return CrashedProbeFailed, ""
	}
	fields := strings.Split(crashedFirstLine(out), "\t")
	state := strings.TrimSpace(fields[0])
	detail := ""
	if len(fields) > 2 {
		detail = strings.TrimSpace(fields[2])
	}
	if !crashedCadenceStates[state] {
		return CrashedProbeFailed, detail
	}
	return state, detail
}

// crashedSessionState answers this binary's `liveness-oracle --check` subcommand for
// one session id.
//
// An unrunnable or hung probe is UNKNOWN, never ABSENT — a probe failure is a fact
// about the probe, and ABSENT is the one verdict that could authorize a resume.
func crashedSessionState(ctx context.Context, sessionID string) string {
	probeCtx, cancel := context.WithTimeout(ctx, crashedProbeTimeout)
	defer cancel()
	wrapper, err := os.Executable()
	if err != nil {
		return "UNKNOWN"
	}
	_, _, code, err := crashedRunEnv(
		probeCtx, StripWorkerCredentialEnv(os.Environ(), nil), wrapper, "liveness-oracle", "--check", sessionID,
	)
	if err != nil {
		return "UNKNOWN"
	}
	if verdict, ok := crashedSessionVerdicts[code]; ok {
		return verdict
	}
	return "UNKNOWN"
}

// crashedPost raises one card through the attention-ask binary and returns the store's line.
func crashedPost(ctx context.Context, row CrashedManagersRow) (string, error) {
	postCtx, cancel := context.WithTimeout(ctx, crashedPostTimeout)
	defer cancel()
	args := []string{
		"post",
		"--dedup-key", crashedDedupKey(row),
		"--payload", crashedPayload(row),
		"--option", CrashedCardOptionRestart,
		"--option", CrashedCardOptionNotNow,
		"--recommend", CrashedCardRecommend,
		"--producer-kind", "manager",
	}
	out, errOut, code, err := runScript(postCtx, attentionaskbin.Bin(), args...)
	if err != nil {
		return "", errors.Wrapf(ctx, err, "attention-ask did not answer")
	}
	if code != 0 {
		message := strings.TrimSpace(errOut)
		if message == "" {
			message = strings.TrimSpace(out)
		}
		if len(message) > 300 {
			message = message[:300]
		}
		return "", errors.Errorf(ctx, crashedAttentionPostRefusedFmt, message)
	}
	trimmed := strings.TrimSpace(out)
	if trimmed == "" {
		return "posted", nil
	}
	lines := strings.Split(trimmed, "\n")
	return strings.TrimSpace(lines[len(lines)-1]), nil
}

// crashedDedupKey is the card's dedup key. The branch is load-bearing: a goal and
// a topic may share a name, so a subject-only key would let one card suppress the
// other and the suppressed subject's crash would never be raised.
func crashedDedupKey(row CrashedManagersRow) string {
	return CrashedCardPrefix + row.Branch + "--" + row.Base
}

// crashedPayload renders the card's payload, with the age detail when the probe
// carried one.
func crashedPayload(row CrashedManagersRow) string {
	age := ""
	if row.Detail != "" {
		age = " (" + row.Detail + ")"
	}
	return "manager lapsed: " + row.Subject + " [" + row.Branch + "] — session " +
		crashedFirst8(row.Session) + " is live but its loop stopped" + age +
		", and no keep-alive covers it"
}

// crashedFirstLine returns the first line of a probe's output, or "".
func crashedFirstLine(out string) string {
	if line, _, found := strings.Cut(out, "\n"); found {
		return line
	}
	return out
}

// crashedScalarLine is the raw regex capture of one frontmatter scalar, before the
// surrounding quotes are stripped.
//
// ⚠️ `[ \t]*`, never `\s*` — see crashedScalar.
func crashedScalarLine(fm, key string) string {
	re := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:[ \t]*(.*)$`)
	match := re.FindStringSubmatch(fm)
	if match == nil {
		return ""
	}
	return match[1]
}

// crashedRunEnv runs a child with an explicit environment, mirroring runScript's
// exit-code contract (a non-zero exit is a code, not an error).
func crashedRunEnv(
	ctx context.Context,
	env []string,
	name string,
	args ...string,
) (string, string, int, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = env
	var out bytes.Buffer
	var errOut bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	err := cmd.Run()
	if err == nil {
		return out.String(), errOut.String(), 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return out.String(), errOut.String(), -1, errors.Wrapf(ctx, ctxErr, "run %s cancelled", name)
		}
		return out.String(), errOut.String(), exitErr.ExitCode(), nil
	}
	return out.String(), errOut.String(), -1, errors.Wrapf(ctx, err, "run %s failed: %s",
		name, strings.TrimSpace(errOut.String()))
}
