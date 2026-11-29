// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-wrapper/pkg"
)

// CloseWorkerTimeout bounds one close-worker.py run. Its guards read a worktree,
// a transcript and every vault's task directory, and it then waits for the pid to
// leave, so the script runner's 30 s default is too short for it.
const CloseWorkerTimeout = 3 * time.Minute

// NewVaultCLIDeferrer writes the subject's defer_date through vault-cli, the one
// writer of vault frontmatter: `<kind> defer` to set it (pkg.VaultCLIDeferWriter,
// the writer the parked-row gate already uses), and `<kind> defer` with the
// previous value or `<kind> clear` to put it back.
func NewVaultCLIDeferrer(runner pkg.CommandRunner) SubjectDeferrer {
	return &vaultCLIDeferrer{runner: runner}
}

type vaultCLIDeferrer struct {
	runner pkg.CommandRunner
}

func (d *vaultCLIDeferrer) Defer(ctx context.Context, row Row, wake time.Time) error {
	err := pkg.VaultCLIDeferWriter{Runner: d.runner}.WriteDefer(ctx, pkg.FlaggedRow{
		Kind: row.Kind, Vault: row.Vault, Name: row.Subject,
	}, wake)
	if err != nil {
		return errors.Wrapf(ctx, err, "defer %s %q to %s", row.Kind, row.Subject,
			wake.Format(time.RFC3339))
	}
	return nil
}

func (d *vaultCLIDeferrer) Restore(ctx context.Context, row Row, previous string) error {
	if d.runner == nil {
		return errors.Errorf(ctx, "command runner is not configured")
	}
	if previous == "" {
		// There was no date before the park, so there must be none after a refused
		// one: a leftover date would hide the subject from every tick.
		if _, err := d.runner.Run(ctx, "vault-cli", "--vault", row.Vault,
			row.Kind, "clear", row.Subject, "defer_date"); err != nil {
			return errors.Wrapf(ctx, err, "clear defer_date of %s %q", row.Kind, row.Subject)
		}
		return nil
	}
	// The previous value goes back exactly as the page wrote it — a bare date
	// stays a bare date — because `defer` takes both shapes verbatim.
	if _, err := d.runner.Run(ctx, "vault-cli", "--vault", row.Vault,
		row.Kind, "defer", row.Subject, previous); err != nil {
		return errors.Wrapf(ctx, err, "restore defer_date %q of %s %q",
			previous, row.Kind, row.Subject)
	}
	return nil
}

// closeToken is the shape of close-worker.py's reason tokens: one bare word.
var closeToken = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// CloseErrorToken stands in for a close-worker.py failure that named no reason
// token — an operational error, which it prints as a sentence.
const CloseErrorToken = "close-worker-error"

// NewScriptCloser closes a session with claude-supervisor's close-worker.py,
// unchanged: `<python> <script> <session-id>`.
//
// Exit 0 is a close, whatever it printed (`unanchored-closed` is a close outcome,
// not a refusal). Any other exit is a refusal: the script prints its stable reason
// token as the FIRST line of stdout and the sentence after it, and that token is
// returned verbatim. A failure that printed no bare token — an operational error,
// a usage error — is CloseErrorToken, with the output as the detail.
func NewScriptCloser(scripts pkg.ScriptRunner, python, script string) SessionCloser {
	return &scriptCloser{scripts: scripts, python: python, script: script}
}

type scriptCloser struct {
	scripts pkg.ScriptRunner
	python  string
	script  string
}

func (c *scriptCloser) Close(ctx context.Context, sessionID string) (string, string, error) {
	if c.scripts == nil || strings.TrimSpace(c.script) == "" {
		return "", "", errors.Errorf(ctx, "close-worker.py is not configured")
	}
	result, err := c.scripts.RunScript(ctx, c.python, c.script, sessionID)
	if err != nil {
		return "", "", errors.Wrapf(ctx, err, "run close-worker.py for %s", sessionID)
	}
	output := strings.TrimSpace(result.Stdout)
	if result.ExitCode == 0 {
		return "", output, nil
	}
	if output == "" {
		output = strings.TrimSpace(result.Stderr)
	}
	first, rest, _ := strings.Cut(output, "\n")
	first = strings.TrimSpace(first)
	if !closeToken.MatchString(first) {
		if output == "" {
			output = "close-worker.py exited without a reason"
		}
		return CloseErrorToken, output, nil
	}
	sentence := strings.TrimSpace(rest)
	if sentence == "" {
		sentence = first
	}
	return first, sentence, nil
}

// NewScriptCardPoster posts a card with claude-supervisor's attention-ask.py:
// `<python> <script> post --dedup-key … --payload … --mechanism ack --producer-id
// <session> --producer-kind manager`.
//
// The mechanism is `ack`: the card reports a condition and asks nothing, so it
// needs no session alive to poll an answer back — the manager it is about has just
// been closed.
func NewScriptCardPoster(scripts pkg.ScriptRunner, python, script string) CardPoster {
	return &scriptCardPoster{scripts: scripts, python: python, script: script}
}

type scriptCardPoster struct {
	scripts pkg.ScriptRunner
	python  string
	script  string
}

func (p *scriptCardPoster) Post(ctx context.Context, card ParkCard) error {
	if p.scripts == nil || strings.TrimSpace(p.script) == "" {
		return errors.Errorf(ctx, "attention-ask.py is not configured")
	}
	result, err := p.scripts.RunScript(ctx, p.python, p.script, "post",
		"--dedup-key", card.DedupKey,
		"--payload", card.Payload,
		"--mechanism", "ack",
		"--producer-id", card.SessionID,
		"--producer-kind", "manager",
	)
	if err != nil {
		return errors.Wrapf(ctx, err, "run attention-ask.py")
	}
	if result.ExitCode != 0 {
		message := strings.TrimSpace(result.Stdout)
		if message == "" {
			message = strings.TrimSpace(result.Stderr)
		}
		return errors.Errorf(ctx, "attention-ask.py exited %d: %s", result.ExitCode, message)
	}
	return nil
}
