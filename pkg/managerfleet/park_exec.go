// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
)

// CloseWorkerTimeout bounds one close-worker.py run. Its guards read a worktree,
// a transcript and every vault's task directory, and it then waits for the pid to
// leave, so the script runner's 30 s default is too short for it.
const CloseWorkerTimeout = 3 * time.Minute

// NewVaultCLIDeferrer writes, reads and restores the subject's defer_date through
// vault-cli, the one writer of vault frontmatter — the choice
// pkg.VaultCLIDeferWriter makes for the parked-row gate, with the same argv plus
// a `--`:
//
//	vault-cli --vault <vault> <kind> defer -- <subject> <RFC3339>   set
//	vault-cli --vault <vault> <kind> defer -- <subject> <previous>  restore a future date
//	vault-cli --vault <vault> <kind> clear -- <subject> defer_date  restore "no date"
//	vault-cli --vault <vault> <kind> get   -- <subject> defer_date  read
//
// The `--` ends option parsing before the subject: a page whose title begins with
// a dash must be read as a name, never as a flag.
func NewVaultCLIDeferrer(runner pkg.CommandRunner) SubjectDeferrer {
	return &vaultCLIDeferrer{runner: runner}
}

type vaultCLIDeferrer struct {
	runner pkg.CommandRunner
}

// run runs one vault-cli verb on the row's subject.
func (d *vaultCLIDeferrer) run(
	ctx context.Context,
	row Row,
	verb string,
	args ...string,
) ([]byte, error) {
	if d.runner == nil {
		return nil, errors.Errorf(ctx, "command runner is not configured")
	}
	if row.Vault == "" || row.Kind == "" || row.Subject == "" {
		return nil, errors.Errorf(ctx, "row carries no vault, kind or subject to %s", verb)
	}
	argv := append([]string{"--vault", row.Vault, row.Kind, verb, "--", row.Subject}, args...)
	out, err := d.runner.Run(ctx, "vault-cli", argv...)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "vault-cli %s %s %q", row.Kind, verb, row.Subject)
	}
	return out, nil
}

func (d *vaultCLIDeferrer) Defer(ctx context.Context, row Row, wake time.Time) error {
	// The full RFC3339 instant, never the date-only form: the wake names a clock.
	if _, err := d.run(ctx, row, "defer", wake.Format(time.RFC3339)); err != nil {
		return errors.Wrapf(ctx, err, "defer %s %q to %s", row.Kind, row.Subject,
			wake.Format(time.RFC3339))
	}
	return nil
}

func (d *vaultCLIDeferrer) Restore(ctx context.Context, row Row, previous string) error {
	if previous == "" {
		// No date to go back to, so there must be none after a refused park: a
		// leftover date would hide the subject from every tick.
		if _, err := d.run(ctx, row, "clear", "defer_date"); err != nil {
			return errors.Wrapf(ctx, err, "clear defer_date of %s %q", row.Kind, row.Subject)
		}
		return nil
	}
	// The value goes back exactly as the page wrote it — a bare date stays a bare
	// date — because `defer` takes both shapes verbatim. The caller only hands a
	// date still in the future here: vault-cli refuses a past one.
	if _, err := d.run(ctx, row, "defer", previous); err != nil {
		return errors.Wrapf(ctx, err, "restore defer_date %q of %s %q",
			previous, row.Kind, row.Subject)
	}
	return nil
}

func (d *vaultCLIDeferrer) Read(ctx context.Context, row Row) (string, error) {
	out, err := d.run(ctx, row, "get", "defer_date")
	if err != nil {
		return "", errors.Wrapf(ctx, err, "read defer_date of %s %q", row.Kind, row.Subject)
	}
	// A page with no defer_date prints an empty line and exits 0.
	return strings.TrimSpace(string(out)), nil
}

// closeToken is the shape of close-worker.py's reason tokens: one bare word.
var closeToken = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// CloseErrorToken stands in for a close-worker.py failure that named no reason
// token — an operational error, which it prints as a sentence.
const CloseErrorToken = "close-worker-error"

// closeOutcomeUnanchored is the one token close-worker.py prints for a CLOSE
// rather than a refusal.
const closeOutcomeUnanchored = "unanchored-closed"

// NewScriptCloser closes a session with claude-supervisor's close-worker.py,
// unchanged: `<python> <script> <session-id>`.
//
// The EXIT CODE is the authority, never the text:
//
//	exit 0                       closed, whatever it printed. `unanchored-closed`
//	                             printed before the header is a close outcome.
//	exit != 0, bare first line   refused: that line is the script's stable reason
//	                             token, returned verbatim, the rest is the sentence.
//	exit != 0, anything else     refused: CloseErrorToken, the output is the detail
//	                             (an operational or usage error prints a sentence).
//
// A non-zero exit whose first line is a CLOSE token (`unanchored-closed`) is still
// a refusal, reported under that token verbatim, and the detail says the exit code
// contradicted it: the session must be treated as open.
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
	if first == closeOutcomeUnanchored {
		sentence = fmt.Sprintf(
			"close-worker.py printed the close outcome %q and then exited %d; "+
				"the exit code decides, so the session is treated as NOT closed: %s",
			first, result.ExitCode, sentence)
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
