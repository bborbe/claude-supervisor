// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/bborbe/errors"
)

// NewKeepalivePaneRecreator builds the pane-missing recovery seam for the
// keep-alive restart act.
//
// The pane-missing state is a LIVE session whose WezTerm pane is gone: the claude
// process survived the pane close (e.g. it was frozen, so the SIGHUP did not end
// it), so the registry still names it and a `resume` cannot open it — the open
// decision reads `live` and opens nothing. The restart act cannot type into a
// pane that does not exist, so it fails `session has no pane` on every tick.
//
// This seam re-creates the pane through the wrapper's own restart_session verb:
// kill the pane-less pid and resume the SAME session id in a new tab, with the
// manager's own loop command as the opening turn, and return the new pane id from
// the verb's reply.
//
// ⚠️ **A frozen (T) claude is sent SIGCONT first.** The verb kills with SIGTERM,
// and a STOPped process never handles a pending SIGTERM — the verb would wait out
// its bound and refuse `kill-not-confirmed`. SIGCONT is harmless on a running
// process and is what lets the verb's own kill land on a frozen one.
//
// ⚠️ **No `allow_busy_lapse`.** The operator ruled (2026-11-12) that an unattended
// round may not lift `busy-target` — separating a lapse from a slow round is their
// judgement. A session the verb reads `busy` is refused and the act reports the
// refusal, exactly as it would for any other refusal.
func NewKeepalivePaneRecreator(
	restarter Restarter,
	registry SessionRegistry,
	workerManagerDir string,
) KeepalivePaneRecreator {
	return func(ctx context.Context, sessionID string) (string, error) {
		if restarter == nil {
			return "", errors.New(ctx, "pane recreator has no restarter")
		}
		if registry == nil {
			return "", errors.New(ctx, "pane recreator has no session registry")
		}
		if err := unstopSessionPID(ctx, registry, sessionID); err != nil {
			return "", err
		}
		prompt, err := managerLoopPrompt(ctx, workerManagerDir, sessionID)
		if err != nil {
			return "", err
		}
		body, err := json.Marshal(map[string]any{
			"session_id": sessionID,
			"mode":       RestartModeInteractive,
			"prompt":     prompt,
			"reason":     "lapse",
		})
		if err != nil {
			return "", errors.Wrap(ctx, err, "marshal restart request failed")
		}
		out, err := restarter.RestartSession(ctx, body)
		if err != nil {
			return "", errors.Wrapf(ctx, err, "restart session %s failed", sessionID)
		}
		var reply struct {
			PaneID string `json:"pane_id"`
		}
		if err := json.Unmarshal(out, &reply); err != nil {
			return "", errors.Wrapf(ctx, err, "decode restart reply failed: %s", string(out))
		}
		if strings.TrimSpace(reply.PaneID) == "" {
			return "", errors.Errorf(
				ctx, "restart session %s returned no pane_id: %s", sessionID, string(out),
			)
		}
		return reply.PaneID, nil
	}
}

// unstopSessionPID sends SIGCONT to the session's registry pid when one is live.
//
// A missing pid is not an error: the restart verb resolves the target itself and
// reports `unknown-session-id` when it cannot. The SIGCONT is best-effort because
// a failed signal means the pid is gone — the verb's kill is about to answer the
// same question.
func unstopSessionPID(
	ctx context.Context,
	registry SessionRegistry,
	sessionID string,
) error {
	entries, err := registry.Live(ctx)
	if err != nil {
		return errors.Wrap(ctx, err, "read live registry failed")
	}
	for _, entry := range entries {
		select {
		case <-ctx.Done():
			return errors.Wrap(ctx, ctx.Err(), "unstop session pid cancelled")
		default:
		}
		if entry.SessionID != sessionID || entry.PID == 0 {
			continue
		}
		_ = syscall.Kill(entry.PID, syscall.SIGCONT)
		return nil
	}
	return nil
}

// managerLoopPrompt composes the opening turn a resumed manager works, from its
// worker-manager registration — the same join `commands/restart.md` Step 2 makes.
//
// A missing or subject-less registration yields the empty prompt (an interactive
// resume may legitimately carry no opening turn); only an unreadable record is an
// error.
func managerLoopPrompt(
	ctx context.Context,
	workerManagerDir string,
	sessionID string,
) (string, error) {
	dir := strings.TrimSpace(workerManagerDir)
	if dir == "" {
		dir = DefaultManagerStateDir
	}
	expanded, err := expandHome(dir)
	if err != nil {
		return "", errors.Wrapf(ctx, err, "expand worker-manager dir %q failed", dir)
	}
	raw, err := os.ReadFile(filepath.Join(expanded, sessionID+".json"))
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", errors.Wrapf(ctx, err, "read worker-manager record for %s failed", sessionID)
	}
	var record struct {
		Subject string `json:"subject"`
		Branch  string `json:"branch"`
	}
	if err := json.Unmarshal(raw, &record); err != nil {
		return "", errors.Wrapf(ctx, err, "decode worker-manager record for %s failed", sessionID)
	}
	subject := strings.TrimSpace(record.Subject)
	branch := strings.TrimSpace(record.Branch)
	if subject == "" {
		return "", nil
	}
	switch branch {
	case "topic":
		return `/supervisor:topic-loop "` + subject + `"`, nil
	case "goal":
		return `/supervisor:goal-loop "` + subject + `"`, nil
	case "fleet":
		return "/supervisor:fleet-loop", nil
	default:
		return "", nil
	}
}
