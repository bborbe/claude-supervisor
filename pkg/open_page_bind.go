// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"strings"

	"github.com/bborbe/errors"
)

// OpenPageBinder records an opened tab's session on the row's own page, the way a
// headless spawn binds its task. A nil binder writes nothing and reports no bind.
//
// ⚠️ This exists because a row's page stamp cannot be left to its start command.
// The start command is typed into a freshly spawned pane and may never take
// effect: observed 2026-11-23 20:51:49, where SendWhenReadyWithin returned "the
// Enter did not take effect", `/vault-cli:work-on-goal` was never submitted, and
// the goal page kept no `claude_session_id` while its manager ran. Binding at
// open time removes that dependency.
//
// ⚠️ It covers TASK rows too, and that arm is not redundant with the headless
// spawn's bind: a `role: human` (or `manager`) task never takes the spawn path,
// so nothing else stamps it at open. Measured 2026-12-01: three flagged
// `role: human` rows opened as tabs at 10:43 and the board showed `Start` for
// each until `/vault-cli:work-on-task` ran behind the readiness gate ~9 minutes
// later — and one row never got the stamp at all, leaving it `Start` while its
// session was live.
type OpenPageBinder interface {
	BindOpenedPage(
		ctx context.Context,
		request OpenTabRequest,
		sessionID string,
	) (*OpenBind, error)
}

// vaultCLIPageBinder binds a goal page through `vault-cli goal get/set`, so the
// ownership rule stays in one implementation — vault-cli owns it, and a second
// frontmatter writer here would fork it into two that can drift.
type vaultCLIPageBinder struct {
	runner CommandRunner
}

// NewVaultCLIPageBinder returns a binder that writes through `vault-cli`.
func NewVaultCLIPageBinder(runner CommandRunner) OpenPageBinder {
	return &vaultCLIPageBinder{runner: runner}
}

// BindOpenedPage stamps the row page's `claude_session_id` when it is empty and
// reports the action, mirroring bindSpawnedTask's ownership rule.
//
// It writes nothing — returning a nil bind — for a topic row (a topic manager
// opens through a different start command and is a separate defect), for an
// empty session id (a create whose registration timed out must not stamp an
// empty string), or when the row names no page.
//
// ⚠️ No metrics row is recorded here. `vault-cli goal` has no
// `append-metrics-session` subcommand at all, and on the task arm the metrics
// entry stays with `/vault-cli:work-on-task` — one writer per field, so the two
// cannot disagree about when the session started.
func (b *vaultCLIPageBinder) BindOpenedPage(
	ctx context.Context,
	request OpenTabRequest,
	sessionID string,
) (*OpenBind, error) {
	if b == nil || b.runner == nil {
		return nil, nil
	}
	sessionID = strings.TrimSpace(sessionID)
	vault := strings.TrimSpace(request.Vault.Name)
	subject := strings.TrimSpace(request.Subject)
	if sessionID == "" || strings.TrimSpace(request.PagePath) == "" ||
		vault == "" || subject == "" {
		return nil, nil
	}
	verb, ok := bindVerb(request.Kind)
	if !ok {
		return nil, nil
	}
	owner, err := b.pageClaudeSessionID(ctx, vault, verb, subject)
	if err != nil {
		return nil, err
	}
	// ⚠️ Accepted last-write-wins race, the same one vault-cli's work-on path and
	// bindSpawnedTask document: two opens onto the same unowned page can both read
	// empty and both stamp, and the later write wins. vault-cli offers no
	// compare-and-set, so a fix belongs there rather than in a second
	// implementation here.
	action := OpenBindAppended
	if strings.TrimSpace(owner) == "" {
		if err := b.stampPage(ctx, vault, verb, subject, sessionID); err != nil {
			return nil, err
		}
		action = OpenBindStamped
	}
	// ⚠️ The session id alone is not enough: the flagged tick's candidate set is the
	// union of flag-eligible rows and `running` rows, so a page carrying neither
	// `flag` nor `running` is in neither arm and can never be reopened once its
	// session dies. Stamping the id alone left exactly that orphan — measured
	// 2026-12-13: two `open_rows` rows lost at one daemon restart, neither reopened.
	// Set on both branches: the page has a live session either way.
	if err := b.setRunningPage(ctx, vault, verb, subject); err != nil {
		return nil, err
	}
	return &OpenBind{Task: subject, SessionID: sessionID, Action: action}, nil
}

// bindVerb maps an open kind to the vault-cli verb whose page carries the
// session id. A topic row has no verb: its manager opens through its own start
// command and stays unbound — a separate defect.
func bindVerb(kind string) (string, bool) {
	switch kind {
	case OpenKindGoal:
		return "goal", true
	case OpenKindTask:
		return "task", true
	default:
		return "", false
	}
}

// pageClaudeSessionID reads a page's recorded session id.
func (b *vaultCLIPageBinder) pageClaudeSessionID(
	ctx context.Context,
	vault string,
	verb string,
	subject string,
) (string, error) {
	out, err := b.run(ctx, vault, verb, "get", subject, "claude_session_id")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// stampPage writes the session id onto a page that carries none.
func (b *vaultCLIPageBinder) stampPage(
	ctx context.Context,
	vault string,
	verb string,
	subject string,
	sessionID string,
) error {
	if _, err := b.run(ctx, vault, verb, "set", subject, "claude_session_id", sessionID); err != nil {
		return errors.Wrapf(ctx, err, "stamp claude_session_id of %s %q", verb, subject)
	}
	return nil
}

// setRunningPage writes `running: true` so the flagged tick's candidate set
// includes the page. The tick unions flag-eligible rows with `running` rows, so a
// page carrying neither is invisible to it and its session can never be reopened
// after a restart.
func (b *vaultCLIPageBinder) setRunningPage(
	ctx context.Context,
	vault string,
	verb string,
	subject string,
) error {
	if _, err := b.run(ctx, vault, verb, "set", subject, "running", "true"); err != nil {
		return errors.Wrapf(ctx, err, "set running on %s %q", verb, subject)
	}
	return nil
}

// run executes one `vault-cli --vault <vault> …` as an argv, never a shell.
func (b *vaultCLIPageBinder) run(
	ctx context.Context,
	vault string,
	args ...string,
) ([]byte, error) {
	argv := append([]string{"--vault", vault}, args...)
	out, err := b.runner.Run(ctx, "vault-cli", argv...)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "vault-cli %s", strings.Join(argv, " "))
	}
	return out, nil
}
