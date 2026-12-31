// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"
)

// promptGlyph marks the composer line of a Claude Code tab.
const promptGlyph = "❯"

// TabClient drives WezTerm's CLI for the local-tab spawn path.
//
// An interface so the orchestration can be tested without a terminal: every
// method here shells out to a GUI application, and a test that needs one is a
// test that only runs on the operator's laptop.
type TabClient interface {
	// Spawn opens a tab and returns its pane id.
	Spawn(ctx context.Context, options TabSpawnOptions) (string, error)
	// Activate focuses a pane.
	Activate(ctx context.Context, paneID string) error
	// SendText types text into a pane and submits it.
	SendText(ctx context.Context, paneID string, text string) error
	// Text returns the pane's recent output.
	Text(ctx context.Context, paneID string) (string, error)
}

// TabSpawnOptions is everything one tab spawn needs.
type TabSpawnOptions struct {
	Cwd      string
	Launcher string
	TabName  string
	Prompt   string
	// Env is exported into the pane before the launcher runs.
	Env map[string]string
	// WindowID is the WezTerm window, or nil for the current one.
	WindowID *int
	// ExitRecord is the session-exit recorder handed to the pane.
	//
	// Empty omits the hook entirely rather than naming a script that does not
	// exist: every call in the hook is `|| true`, so a missing script costs a
	// record, but an empty path would run `"" append …` and print noise into the
	// worker's own tab.
	ExitRecord string
	// Resume is the full session id the launcher continues with `--resume`, or
	// empty for a fresh conversation. Only the open endpoint sets it.
	Resume string
	// ResetSessionEnv clears the spawning process's session identity in the
	// pane and marks the session a CLI one, as claude-supervisor's own spawn
	// recipe does: the spawn command forwards the caller's environment, so
	// without the unset the session registers under its spawner's name, and
	// without CLAUDE_CODE_ENTRYPOINT=cli it registers as sdk-cli. Only the open
	// endpoint sets it; existing tab spawns are unchanged.
	ResetSessionEnv bool
}

// NewTabClient creates a TabClient over the wezterm binary.
//
// bin defaults to "wezterm" when empty.
func NewTabClient(bin string) TabClient {
	if bin == "" {
		bin = "wezterm"
	}
	return newTabClientWithSubmitDelay(bin, defaultSubmitDelay)
}

// defaultSubmitDelay is the pause between typing a message and pressing Enter.
//
// Measured 2026-11-18 on freshly spawned Claude Code panes: text and `\r` sent
// in one send-text submitted 0/5 times, the Enter swallowed while the composer
// still held the text; the same text, a 1 s pause, then `\r` as its own
// send-text submitted 5/5. One second is the delay that measurement used.
const defaultSubmitDelay = time.Second

func newTabClientWithSubmitDelay(bin string, submitDelay time.Duration) TabClient {
	return &tabClient{bin: bin, submitDelay: submitDelay}
}

type tabClient struct {
	bin         string
	submitDelay time.Duration
}

// Spawn opens a tab and returns its pane id.
func (t *tabClient) Spawn(ctx context.Context, options TabSpawnOptions) (string, error) {
	args := []string{"cli", "spawn"}
	if options.WindowID != nil {
		args = append(args, "--window-id", strconv.Itoa(*options.WindowID))
	}
	args = append(args, "--")
	if options.ExitRecord != "" {
		args = append(args, "env", "SESSION_EXIT_RECORD="+options.ExitRecord)
	}
	args = append(args, "bash", "-lc", BuildTabInner(options))
	// #nosec G204 -- t.bin is the configured wezterm binary, and every
	// caller-supplied value (cwd, launcher, tab name, prompt, env) is single-quoted
	// into the one bash -lc string BuildTabInner renders, so none of them reaches
	// this argv as a separate word.
	cmd := exec.CommandContext(ctx, t.bin, args...)
	// wezterm's CLI snapshots its own environment into the spawn request
	// (portable-pty CommandBuilder::from_argv reads the CLI process env), so the
	// child must not inherit the daemon's worker credentials, and the A2A token
	// names are stripped here as spawnEnv does for a headless child.
	cmd.Env = withoutEnv(StripWorkerCredentialEnv(os.Environ(), nil), strippedEnvPrefix)
	output, err := cmd.Output()
	if err != nil {
		return "", errors.Wrapf(ctx, err, "could not open a tab")
	}
	return strings.TrimSpace(string(output)), nil
}

// Activate focuses a pane.
//
// By PANE id, never tab id: WezTerm renumbers tab ids when a tab moves between
// windows, so a tab id recorded at spawn time addresses the wrong tab later.
func (t *tabClient) Activate(ctx context.Context, paneID string) error {
	// #nosec G204 -- t.bin is the configured wezterm binary and paneID is an
	// identifier WezTerm assigned to a pane this daemon opened.
	if _, err := exec.CommandContext(ctx, t.bin, "cli", "activate-pane", "--pane-id", paneID).
		Output(); err != nil {
		return errors.Wrapf(ctx, err, "could not activate pane %s", paneID)
	}
	return nil
}

// SendText types text into a pane and submits it.
//
// The text and the Enter are two send-text calls with a pause between them.
// One call carrying `text\r` lets a just-drawn Claude Code composer swallow the
// Enter (0/5 submitted, measured 2026-11-18), leaving the message unsent in
// the box; the split submitted 5/5. Empty text sends only the Enter, which is
// how SendWhenReadyWith re-presses a swallowed submit.
//
// `--no-paste` sends keystrokes rather than a bracketed paste, which would keep
// the carriage return inside the composer. `\r` and not `\n` — a terminal's
// Enter is a carriage return, and a bare `\n` types a line break.
//
// The pane is NOT activated. Measured 2026-11-09: `send-text` reaches a pane in
// a background tab — 6/6 bytes arrived, and `focused_pane_id` was unchanged
// before and after the send. Activating pulled the operator's WezTerm tab away
// on every fleet wake, so it is not done here. Callers confirm delivery from the
// pane's output (see SendWhenReady), not from focus; the send's exit code only
// says the keystrokes reached the pty.
func (t *tabClient) SendText(ctx context.Context, paneID string, text string) error {
	body := strings.TrimSuffix(text, "\r")
	if body != "" {
		if err := t.sendKeys(ctx, paneID, body); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return errors.Wrapf(ctx, ctx.Err(), "send to pane %s cancelled before submit", paneID)
		case <-time.After(t.submitDelay):
		}
	}
	return t.sendKeys(ctx, paneID, "\r")
}

func (t *tabClient) sendKeys(ctx context.Context, paneID string, keys string) error {
	// #nosec G204 -- t.bin is the configured wezterm binary; paneID is an
	// identifier WezTerm assigned, and keys is passed as one argv word with
	// --no-paste, so it is typed into the pty rather than interpreted by a shell.
	if _, err := exec.CommandContext(
		ctx, t.bin, "cli", "send-text", "--pane-id", paneID, "--no-paste", keys,
	).Output(); err != nil {
		return errors.Wrapf(ctx, err, "send-text to pane %s failed", paneID)
	}
	return nil
}

// Text returns the pane's recent output.
//
// The window is large enough to hold the composer and the last exchange: the
// readiness and submission checks both read the tail, and a window that cuts
// the composer reads as "not ready" forever.
//
// `--escapes` is load-bearing: the wake guard distinguishes Claude Code's dim
// next-prompt suggestion from text somebody typed by its SGR attributes, and a
// plain read returns the two identically — which turns every long-idle pane into
// `skip:composer-not-empty` and starves the wake layer of exactly the sessions it
// exists for. Callers that want visible text strip the escapes themselves.
func (t *tabClient) Text(ctx context.Context, paneID string) (string, error) {
	// #nosec G204 -- t.bin is the configured wezterm binary; paneID is an
	// identifier WezTerm assigned, passed as its own argv word with no shell.
	output, err := exec.CommandContext(
		ctx, t.bin, "cli", "get-text", "--escapes", "--pane-id", paneID, "--start-line", "-600",
	).Output()
	if err != nil {
		// exec.Output captures the CLI's stderr in ExitError.Stderr. That stderr
		// is the only place a `no such pane` or a mux failure says what went
		// wrong, so surface it instead of reporting `exit status 1` alone
		// (measured 2026-12-31: the wrapper logged only `exit status 1` for a
		// pane that was already gone from the mux).
		var exitErr *exec.ExitError
		if stderrors.As(err, &exitErr) {
			if stderr := strings.TrimSpace(string(exitErr.Stderr)); stderr != "" {
				return "", errors.Wrapf(ctx, err, "could not read pane %s: %s", paneID, stderr)
			}
		}
		return "", errors.Wrapf(ctx, err, "could not read pane %s", paneID)
	}
	return string(output), nil
}

// Kill closes a pane this path opened and cannot use.
//
// The open path calls it on a pane that can never receive its start command
// (the process ended, or the mux no longer knows the pane), so repeated failed
// ticks do not pile one dead tab per attempt beside the next.
func (t *tabClient) Kill(ctx context.Context, paneID string) error {
	// #nosec G204 -- t.bin is the configured wezterm binary and paneID is an
	// identifier WezTerm assigned to a pane this daemon opened.
	if _, err := exec.CommandContext(
		ctx, t.bin, "cli", "kill-pane", "--pane-id", paneID,
	).Output(); err != nil {
		var exitErr *exec.ExitError
		if stderrors.As(err, &exitErr) {
			if stderr := strings.TrimSpace(string(exitErr.Stderr)); stderr != "" {
				return errors.Wrapf(ctx, err, "could not close pane %s: %s", paneID, stderr)
			}
		}
		return errors.Wrapf(ctx, err, "could not close pane %s", paneID)
	}
	return nil
}

// paneProcessProbe is the optional capability to ask whether a pane still has a
// live process attached, so a screen-text match alone never declares a live
// pane dead (and closes it).
type paneProcessProbe interface {
	PaneHasProcess(ctx context.Context, paneID string) (bool, error)
}

// PaneHasProcess reports whether the pane's tty still has a process attached.
//
// It reads `wezterm cli list --format json` for the pane's tty and `ps -t`. A
// pane absent from the list has no process; a lookup that cannot be performed
// reports alive (fail open) so an unreadable mux never closes a live pane.
func (t *tabClient) PaneHasProcess(ctx context.Context, paneID string) (bool, error) {
	output, err := exec.CommandContext(
		ctx, t.bin, "cli", "list", "--format", "json",
	).Output()
	if err != nil {
		return true, errors.Wrapf(ctx, err, "could not list panes")
	}
	var panes []struct {
		PaneID  int    `json:"pane_id"`
		TTYName string `json:"tty_name"`
	}
	if err := json.Unmarshal(output, &panes); err != nil {
		return true, errors.Wrapf(ctx, err, "could not parse pane list")
	}
	found := false
	tty := ""
	for _, pane := range panes {
		if strconv.Itoa(pane.PaneID) == paneID {
			found = true
			tty = pane.TTYName
			break
		}
	}
	if !found {
		return false, nil
	}
	if tty == "" {
		// Listed but no tty: cannot tell, so fail open (alive).
		return true, nil
	}
	// #nosec G204 -- "ps" is a fixed binary and the tty is WezTerm's own name.
	out, err := exec.CommandContext(
		ctx, "ps", "-t", strings.TrimPrefix(tty, "/dev/"), "-o", "pid=",
	).Output()
	if err != nil {
		return true, nil
	}
	return strings.TrimSpace(string(out)) != "", nil
}

// inheritedSessionVars are the session identity variables a pane must drop when
// ResetSessionEnv is set. The spawn command forwards the caller's environment,
// so a manager spawned from another session would otherwise register under that
// session's name.
var inheritedSessionVars = []string{
	"CLAUDE_CODE_MESSAGING_SOCKET",
	"CLAUDE_CODE_MESSAGING_TOKEN",
	"CLAUDE_CODE_SESSION_ID",
	"CLAUDE_CODE_CHILD_SESSION",
}

// tabEnvStrip unsets every SUPERVISOR_A2A_TOKEN_* key in the pane's shell before
// the launcher runs. The pane can inherit the WezTerm server's environment, so
// the same prefix spawnEnv strips for a headless child is stripped here too.
// `compgen -e` lists exported names only, so no token value is ever read.
const tabEnvStrip = `for _cc_v in $(compgen -e); do case "$_cc_v" in SUPERVISOR_A2A_TOKEN_*) unset "$_cc_v";; esac; done; unset _cc_v; `

// BuildTabInner renders the `bash -lc` command a spawned pane runs.
//
// Three details are load-bearing and each was a measured defect:
//
//   - The exports come BEFORE the `cd`, so they survive the login shell's own
//     profile — a profile that sets the ambient model would otherwise overwrite
//     the launcher's pin.
//   - The whole tail is one brace group. Without it, `cd X && f() {...}; a; b`
//     lets a failed `cd` skip only the function DEFINITION and still launch the
//     worker, in the wrong directory.
//   - There is no `exec`. `exec` replaces the pane's shell, so the EXIT trap
//     never runs and exit 137 can never be recorded.
//
// Two behaviours serve the open endpoint alone:
//
//   - ResetSessionEnv puts an `unset …; export CLAUDE_CODE_ENTRYPOINT='cli'; `
//     ahead of the env exports and the `cd`, so the pane drops its spawner's
//     session identity before anything else runs.
//   - A non-empty Resume renders `--resume <id>` between the launcher and `-n`,
//     and an empty Prompt omits the trailing prompt word.
func BuildTabInner(options TabSpawnOptions) string {
	var builder strings.Builder
	builder.WriteString(tabEnvStrip)
	if options.ResetSessionEnv {
		builder.WriteString("unset ")
		builder.WriteString(strings.Join(inheritedSessionVars, " "))
		builder.WriteString("; export CLAUDE_CODE_ENTRYPOINT='cli'; ")
	}
	// A resume the supervisor drives (restart_session, the open endpoint's resume)
	// marks the pane so the launcher's cc_hold_hand_resume skips the operator
	// hand-resume hold: the wrapper already owns the session, and a hold makes
	// close-worker refuse `held-session` on the session the supervisor just resumed.
	if options.Resume != "" {
		builder.WriteString("export CC_SUPERVISOR_RESUME=1; ")
	}
	for name, value := range options.Env {
		// A caller-supplied A2A token name is never exported: the strip above
		// would otherwise be undone by the export that follows it.
		if strings.HasPrefix(name, strippedEnvPrefix) {
			continue
		}
		builder.WriteString("export ")
		builder.WriteString(name)
		builder.WriteString("=")
		builder.WriteString(shellQuote(value))
		builder.WriteString("; ")
	}
	builder.WriteString("cd ")
	builder.WriteString(shellQuote(options.Cwd))
	builder.WriteString(" && { ")
	if options.ExitRecord != "" {
		builder.WriteString(`_sx() { rc=$?; "$SESSION_EXIT_RECORD" append --pid $$ --rc "$rc" || true; }; `)
		builder.WriteString(`"$SESSION_EXIT_RECORD" append --kind spawn --pid $$ || true; `)
		builder.WriteString(`"$SESSION_EXIT_RECORD" observe --pid $$ || true; `)
		builder.WriteString("trap _sx EXIT; ")
	}
	builder.WriteString(shellQuote(options.Launcher))
	if options.Resume != "" {
		builder.WriteString(" --resume ")
		builder.WriteString(shellQuote(options.Resume))
	}
	builder.WriteString(" -n ")
	builder.WriteString(shellQuote(options.TabName))
	if options.Prompt != "" {
		builder.WriteString(" ")
		builder.WriteString(shellQuote(options.Prompt))
	}
	builder.WriteString("; }")
	return builder.String()
}

// shellQuote wraps a value in single quotes, escaping embedded ones.
func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

// shellEnvName is a legal shell variable name.
//
// The name is written into the `bash -lc` string UNQUOTED — only the value is
// quoted — so anything outside this alphabet is a command-injection surface, and
// a name that cannot be exported has to be refused here rather than dropped
// downstream.
var shellEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// reservedEnvNames are the variables the server owns and a caller may not set.
//
// `CC_PERMISSION_MODE`, `CC_MODEL` and `CC_EFFORT` are the launcher's override
// carriers: since bborbe/scripts v0.23.0 the cc-* launchers read
// `${CC_PERMISSION_MODE:-auto}`, `${CC_MODEL:-…}` and `${CC_EFFORT:-high}` and
// pass them to `--permission-mode`, `--model` and `--effort`, so a caller
// setting `CC_PERMISSION_MODE=bypassPermissions` starts a tab worker with every
// approval gate disabled — and the export outlives the pane for anything
// launched from it. The headless path sets them itself (launcherEnv).
// `PERMISSION_MODE` stays reserved: the launchers no longer read it but still
// scrub it, and an older launcher reads it in the same role.
// The two mode variables decide whether the worker's own attention relay runs,
// so a caller setting them can silence a worker's relay by telling it it is
// headless.
var reservedEnvNames = map[string]string{
	"PERMISSION_MODE": "the server owns a worker's permission mode. A caller setting " +
		"it could widen the worker past the launcher's own default — " +
		"`bypassPermissions` starts it with every approval gate disabled, and the " +
		"export outlives the pane",
	"CC_PERMISSION_MODE": "the server owns a worker's permission mode, and the cc-* " +
		"launchers read it as their --permission-mode. A caller setting it could " +
		"widen the worker past the launcher's own default — `bypassPermissions` " +
		"starts it with every approval gate disabled",
	"CC_MODEL": "the server owns a worker's model choice, and the cc-* launchers " +
		"read it as their --model. A caller setting it would silently move the " +
		"worker off the launcher's model",
	"CC_EFFORT": "the server owns a worker's launch flags, and the cc-* launchers " +
		"read it as their --effort. A caller setting it would silently change " +
		"the worker's effort",
	"SUPERVISOR_WORKER_MODE": "the server owns a worker's spawn mode and hands it to " +
		"the worker itself. A caller setting it would tell a tab worker it is " +
		"headless, which silences its attention-store relay",
	"SUPERVISOR_WORKER_MODE_SOURCE": "the server owns a worker's spawn mode and hands " +
		"it to the worker itself. A caller setting it would misreport where the " +
		"mode came from",
	"CC_SUPERVISOR_RESUME": "the server sets it itself on a resume tab so the launcher's " +
		"cc_hold_hand_resume skips the operator hand-resume hold. A caller setting it " +
		"would suppress that hold on a hand-resume it does not own",
}

// ValidateTabEnv refuses an env map the pane cannot safely export.
//
// Refused, never dropped: a value silently missing from the worker looks exactly
// like a value that was never asked for.
func ValidateTabEnv(ctx context.Context, env map[string]string) error {
	return validateEnvNames(ctx, env, nil)
}

// ValidateHeadlessEnv refuses an env map a headless child cannot safely carry.
//
// The same shell-name and reserved-name rules as ValidateTabEnv, with ONE
// exception: CC_EFFORT. spawn_agent has no `effort` argument and the wrapper
// sets no CC_EFFORT of its own, so the launcher's `--effort "${CC_EFFORT:-high}"`
// is the only way a caller can set a headless worker's effort. CC_MODEL stays
// refused: the `model` argument already sets it and the spawn reply reports
// that model, so an env CC_MODEL would move the worker off the reported model.
// CC_PERMISSION_MODE stays refused: launcherEnv sets it from the resolved mode
// and overrides any caller value.
func ValidateHeadlessEnv(ctx context.Context, env map[string]string) error {
	return validateEnvNames(ctx, env, map[string]bool{"CC_EFFORT": true})
}

// validateEnvNames applies the shared env-name rules; names in allowed bypass
// the reserved-name refusal.
func validateEnvNames(ctx context.Context, env map[string]string, allowed map[string]bool) error {
	for name := range env {
		if !shellEnvName.MatchString(name) {
			return errors.Errorf(
				ctx,
				"env name %q is not a legal shell variable name — it must start with a "+
					"letter or underscore and contain only letters, digits and underscores",
				name,
			)
		}
		if allowed[name] {
			continue
		}
		if strings.HasPrefix(name, strippedEnvPrefix) {
			return errors.Errorf(
				ctx,
				"env cannot set %s: the A2A controller tokens belong to the daemon and a "+
					"session never calls the controllers. Omit it",
				name,
			)
		}
		if why, reserved := reservedEnvNames[name]; reserved {
			return errors.Errorf(ctx, "env cannot set %s: %s. Omit it", name, why)
		}
	}
	return nil
}

// ComposerReady reports whether a pane's composer is empty and accepting input.
//
// Readiness is an EMPTY composer at the prompt glyph — the LAST line that starts
// with the glyph, with everything after it trimming to nothing. A composer that
// is drawn but still holds a placeholder is not ready: a submit into it is
// swallowed, which reads as a delivered message that never ran.
//
// The line is stripped of escapes first, because `Text` reads with `--escapes`:
// an empty composer still carries a trailing SGR reset, and a raw comparison
// would call every empty composer non-empty.
func ComposerReady(text string) bool {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	for _, rawLine := range slices.Backward(lines) {
		line := strings.TrimSpace(StripANSI(rawLine))
		if !strings.HasPrefix(line, promptGlyph) {
			continue
		}
		return strings.TrimSpace(strings.TrimPrefix(line, promptGlyph)) == ""
	}
	return false
}

// submissionHead is the part of a message the pane is matched on.
//
// A pane WRAPS a long line, so requiring the whole message on one rendered line
// reports a landed message as unsubmitted — the caller then retries and the
// worker receives the turn twice. The first line, trimmed and truncated, is what
// survives wrapping and is still specific enough to identify this send.
func submissionHead(message string) string {
	first := message
	if index := strings.IndexAny(first, "\r\n"); index >= 0 {
		first = first[:index]
	}
	first = strings.TrimSpace(first)
	if len(first) > 40 {
		first = first[:40]
	}
	return first
}

// SubmissionConfirmed reports whether the pane shows a fresh prompt below the
// message, which is what separates a submitted message from a typed one.
//
// The empty composer is deliberately NOT the signal: it is also what a pane
// shows before anything was typed, so it cannot distinguish "the Enter landed"
// from "nothing happened yet".
func SubmissionConfirmed(text string, message string) bool {
	head := submissionHead(message)
	if head == "" {
		return false
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	messageSeen := false
	for _, line := range lines {
		if !messageSeen {
			if strings.Contains(line, head) {
				messageSeen = true
			}
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(line), promptGlyph) {
			return true
		}
	}
	return false
}

// SubmissionConfirmedVisible is SubmissionConfirmed with ANSI escapes stripped
// from the screen before the echoed-message and prompt-glyph match.
//
// The slash-command and roster send paths read panes with `--escapes`, where SGR
// sequences interleave the echoed command text (it is syntax-highlighted), so
// SubmissionConfirmed's raw `strings.Contains` misses a submit that DID land and
// reports `never showed the message as submitted` — measured 2026-11-26: after the
// readiness fix let the send through, three long-idle panes returned `unverified`
// with exactly that error while the keystrokes had reached the pty. Stripping the
// escapes first restores the match. Scoped to the long-idle delivery paths; spawn
// keeps SubmissionConfirmed, whose composer is not the one producing the false
// negative.
func SubmissionConfirmedVisible(text string, message string) bool {
	return SubmissionConfirmed(StripANSI(text), message)
}

// WakeConfirmed is the fleet wake path's positive evidence: a spinner over an
// empty composer.
//
// It mirrors `pane-wake.py`'s send() and is the escape-safe alternative to
// SubmissionConfirmed for this path. SubmissionConfirmed looks for the echoed
// message text on the raw escaped screen; with `--escapes` the SGR sequences
// interleave that text, so a send that DID land reads as unconfirmed — measured
// live on 2026-11-14, where three woken sessions carried the message in their
// transcripts while the log reported `failed:`.
func WakeConfirmed(screen, _ string) bool {
	if !PaneIsReady(screen) {
		return false
	}
	return PaneGuardVerdict(&screen, false, "") == VerdictSkipSpinner
}

// composerDeadline bounds the wait for a fresh pane's composer to appear.
//
// The launcher starts a shell, runs the `cc-*` script and boots the TUI, so the
// composer is not drawn when `spawn` returns. Sending before it is up types the
// text into the shell instead.
const (
	composerDeadline = 8 * time.Second
	confirmDeadline  = 8 * time.Second
	panePollInterval = 100 * time.Millisecond
	// startSendAttempts is the send-attempt bound a start command gets before it
	// is reported as not delivered. A start command opens a whole manager turn, so
	// one swallowed Enter must not cost the row its session: three attempts into
	// the same pane recover a swallowed Enter without spawning a second tab or
	// re-typing a message that already landed.
	startSendAttempts = 3
)

// SendWhenReady waits for an empty composer, types text and confirms the submit
// landed.
//
// Every stage is a measured requirement, not caution: a submit into a
// drawn-but-occupied composer is swallowed (2026-09-20, 81 ms and 137 ms after a
// placeholder sample), and the send's exit code reports only that keystrokes
// reached the pty — true whether or not anything submitted. So the verdict is
// the pane's own output, and an unconfirmed submit is retried with a bare Enter
// before being reported as a failure.
func SendWhenReady(
	ctx context.Context,
	tabs TabClient,
	paneID string,
	text string,
	now libtime.CurrentDateTimeGetter,
) error {
	return SendWhenReadyWith(ctx, tabs, paneID, text, now, ComposerReady, SubmissionConfirmed)
}

// SendWhenReadyWith is SendWhenReady with the readiness and confirmation rules
// injected.
//
// The spawn path must refuse a drawn-but-placeholder composer (a submit while the
// TUI is still painting is swallowed), so its readiness rule is ComposerReady and
// its confirmation is the echoed-message check. The fleet wake path is the
// opposite case on both counts: it reaches LONG-IDLE panes, where the dim
// next-prompt suggestion is always present and a send into it lands (PaneIsReady),
// and its positive evidence is a spinner over an empty composer (WakeConfirmed) —
// the echoed-message check reads the raw escaped screen, where SGR sequences
// interleave the text and make the substring match fail on a send that DID land.
//
// The slash-command path (run_slash_command.go) and the roster send path
// (roster_mcp.go sendToTabPane) take the fleet wake's readiness rule with the
// spawn's confirmation: they also reach LONG-IDLE panes where the dim suggestion is
// always present, so they pass PaneIsReady, but their submit is confirmed by the
// echoed message (SubmissionConfirmed) rather than a spinner.
func SendWhenReadyWith(
	ctx context.Context,
	tabs TabClient,
	paneID string,
	text string,
	now libtime.CurrentDateTimeGetter,
	ready func(string) bool,
	confirmed func(screen, message string) bool,
) error {
	return sendWhenReady(ctx, tabs, paneID, text, now, composerDeadline, 2, ready, confirmed)
}

// SendWhenReadyWithin is SendWhenReady with the composer wait given by the
// caller: a manager's start command waits up to five minutes for the
// previous command's planning turn to finish. Readiness stays ComposerReady (the
// pane is freshly spawned and must not be typed into while it paints), but the
// confirmation is SubmissionConfirmedVisible: the pane is read with `--escapes`,
// where SGR interleaves the echoed command, so SubmissionConfirmed false-negatives
// a start command that DID land — measured 2026-11-26, a fresh goal manager
// returned "pane 308 never showed the message as submitted".
func SendWhenReadyWithin(
	ctx context.Context,
	tabs TabClient,
	paneID string,
	text string,
	now libtime.CurrentDateTimeGetter,
	wait time.Duration,
) error {
	return sendWhenReady(
		ctx, tabs, paneID, text, now, wait, startSendAttempts, ComposerReady, SubmissionConfirmedVisible,
	)
}

// sendWhenReady is the shared ready-gated send, with the composer wait and the
// send-attempt bound as parameters so the spawn and open paths can choose their
// own.
//
// The message is typed once; each later attempt re-presses Enter. Re-typing is
// deliberately NOT done: a message that already landed would then run twice, and
// a bare Enter is harmless on an empty composer. So a retry recovers a swallowed
// Enter (the dominant failure) without ever double-submitting; a message whose
// keystrokes were entirely lost is reported as not delivered, not re-typed.
func sendWhenReady(
	ctx context.Context,
	tabs TabClient,
	paneID string,
	text string,
	now libtime.CurrentDateTimeGetter,
	composerTimeout time.Duration,
	attempts int,
	ready func(string) bool,
	confirmed func(screen, message string) bool,
) error {
	if err := waitComposerWith(ctx, tabs, paneID, composerTimeout, now, ready); err != nil {
		return err
	}
	if err := tabs.SendText(ctx, paneID, text); err != nil {
		return err
	}
	sends := 1
	for {
		if confirmSubmissionWith(ctx, tabs, paneID, text, now, confirmed) {
			return nil
		}
		if sends >= attempts {
			break
		}
		// Re-press Enter — harmless on an empty composer, and it submits a message
		// whose first Enter was swallowed.
		if err := tabs.SendText(ctx, paneID, ""); err != nil {
			return err
		}
		sends++
	}
	return &ComposerBusyError{
		Detail: fmt.Sprintf(
			"pane %s never showed the message as submitted after %d send attempts — the keystrokes "+
				"reached the pty but the message did not run, so it must not be reported as delivered",
			paneID,
			sends,
		),
	}
}

// PaneDeadError marks a pane that can never show a composer: its process has
// ended and the terminal is holding the output (WezTerm exit_behavior="Hold"),
// or the CLI reported a fatal error such as a --resume of a session whose
// transcript is gone, or the mux no longer knows the pane.
//
// Distinct from ComposerBusyError: a busy composer is still booting and may
// become ready, so the keep-alive path defers on it; a dead pane never will,
// so the open path closes its tab rather than leaving it behind.
type PaneDeadError struct {
	// Detail names the pane and the screen line (or stderr) that proved it dead.
	Detail string
}

// Error renders the dead pane with the evidence that named it.
func (e *PaneDeadError) Error() string {
	if e.Detail == "" {
		return "pane dead"
	}
	return "pane dead: " + e.Detail
}

// deadPaneLine returns the visible screen line that proves the pane's process
// ended, or "" while the pane may still draw a composer.
//
// The match is ANCHORED to the trimmed line and each pattern is a terminal
// notice the CLI or the terminal itself prints — never a substring anywhere on
// the 600-line screen. A live pane whose scrollback merely QUOTES one of these
// phrases (a worker reading this code, a log line) must not be declared dead:
// sendStartCommands closes a PaneDeadError pane, so a false positive would kill
// a healthy tab. The shapes, measured 2026-12-31 01:50 on panes 248/249/251:
//
//   - "No conversation found with session ID: <id>" — the Claude CLI's fatal
//     error for a --resume of a session whose transcript is gone.
//   - "[EOF - dtach terminating]" — the launcher's dtach session ended.
//   - `This message is shown because exit_behavior="Hold"` — WezTerm's held-pane
//     notice, shown when config.exit_behavior = "Hold" holds a pane whose
//     process exited.
//   - `⚠️ Process "<cmd>" in domain "<d>" didn't exit cleanly` — WezTerm's
//     notice for a non-zero exit.
func deadPaneLine(screen string) string {
	for _, raw := range strings.Split(StripANSI(screen), "\n") {
		line := strings.TrimSpace(raw)
		if line != "" && isDeadPaneNotice(line) {
			return truncateScreenLine(line)
		}
	}
	return ""
}

// isDeadPaneNotice reports whether one trimmed visible screen line is a terminal
// notice that proves the pane's process ended.
func isDeadPaneNotice(line string) bool {
	switch {
	case strings.HasPrefix(line, "No conversation found with session ID"):
		return true
	case strings.HasPrefix(line, "[EOF - dtach terminating]"):
		return true
	case strings.HasPrefix(line, "This message is shown because exit_behavior="):
		return true
	case strings.Contains(line, `" in domain "`) && strings.HasSuffix(line, "didn't exit cleanly"):
		return true
	}
	return false
}

// screenExcerpt is the first non-empty visible line of the screen, so an error
// can name what the pane actually showed.
func screenExcerpt(screen string) string {
	for _, raw := range strings.Split(StripANSI(screen), "\n") {
		line := strings.TrimSpace(raw)
		if line != "" {
			return truncateScreenLine(line)
		}
	}
	return ""
}

// truncateScreenLine bounds one screen line so a whole TUI row cannot flood the
// log line the error becomes.
func truncateScreenLine(line string) string {
	const maxRunes = 200
	runes := []rune(line)
	if len(runes) > maxRunes {
		return string(runes[:maxRunes]) + "…"
	}
	return line
}

// paneIsDeadConfirmed asks the pane's process state when the transport can: a
// screen-text match alone must not declare a live pane dead (and close it) just
// because its scrollback quotes a notice. A TabClient without the probe keeps
// the screen-text verdict.
func paneIsDeadConfirmed(ctx context.Context, tabs TabClient, paneID string) bool {
	probe, ok := tabs.(paneProcessProbe)
	if !ok {
		return true
	}
	alive, err := probe.PaneHasProcess(ctx, paneID)
	if err != nil {
		// Fail open: a lookup error must not declare the pane dead and close it.
		return false
	}
	return !alive
}

// paneGoneMarker is the wezterm CLI's stderr when the mux no longer knows the
// pane: `Error: no such pane 240` (measured 2026-12-31 01:50).
const paneGoneMarker = "no such pane"

// paneGoneReads is the number of consecutive `no such pane` reads before the
// wait gives up: the pane the mux no longer knows stays gone, but one transient
// read failure must not refuse a poll loop (docs/pane-reads.md: retry once
// before refusing).
const paneGoneReads = 2

// waitComposerWith polls a pane until ready reports its composer accepting input.
//
// It fails fast on a pane that can never become ready: a screen whose process
// has ended (deadPaneLine), or a pane the mux no longer knows (`no such pane`
// on two consecutive reads). Waiting the full timeout on either burned a 60 s
// start command on a pane that was already dead (measured 2026-12-31, panes
// 240/245/248/249/251).
func waitComposerWith(
	ctx context.Context,
	tabs TabClient,
	paneID string,
	timeout time.Duration,
	now libtime.CurrentDateTimeGetter,
	ready func(string) bool,
) error {
	deadline := now.Now().Time().Add(timeout)
	var lastErr error
	lastScreen := ""
	goneReads := 0
	for {
		output, err := tabs.Text(ctx, paneID)
		if err == nil {
			goneReads = 0
			lastScreen = output
			// A dead pane is checked BEFORE readiness: a held pane's last TUI frame
			// can retain an empty composer line, and typing into a dead pane (and
			// leaving its tab open) is the defect this fails fast on.
			if line := deadPaneLine(output); line != "" && paneIsDeadConfirmed(ctx, tabs, paneID) {
				return &PaneDeadError{Detail: fmt.Sprintf(
					"pane %s ended before its composer appeared: %s", paneID, line,
				)}
			}
			if ready(output) {
				return nil
			}
		} else if strings.Contains(err.Error(), paneGoneMarker) {
			goneReads++
			if goneReads >= paneGoneReads {
				return &PaneDeadError{Detail: fmt.Sprintf(
					"pane %s is gone from the mux: %v", paneID, err,
				)}
			}
		} else {
			// Only CONSECUTIVE gone reads declare the pane gone: an unrelated
			// transient error between them resets the count.
			goneReads = 0
		}
		lastErr = err
		if now.Now().Time().After(deadline) {
			if lastErr != nil {
				return errors.Wrapf(
					ctx, lastErr, "pane %s could not be read within %s", paneID, timeout,
				)
			}
			detail := fmt.Sprintf(
				"pane %s showed no empty composer within %s, so nothing was typed — a "+
					"message into a composer that is still booting is swallowed",
				paneID,
				timeout,
			)
			if excerpt := screenExcerpt(lastScreen); excerpt != "" {
				detail += " (screen: " + excerpt + ")"
			}
			return &ComposerBusyError{Detail: detail}
		}
		select {
		case <-ctx.Done():
			return errors.Wrapf(ctx, ctx.Err(), "waiting for pane %s failed", paneID)
		case <-time.After(panePollInterval):
		}
	}
}

// confirmSubmissionWith polls a pane until the injected predicate confirms the submit.
func confirmSubmissionWith(
	ctx context.Context,
	tabs TabClient,
	paneID string,
	text string,
	now libtime.CurrentDateTimeGetter,
	confirmed func(screen, message string) bool,
) bool {
	deadline := now.Now().Time().Add(confirmDeadline)
	for {
		if output, err := tabs.Text(ctx, paneID); err == nil && confirmed(output, text) {
			return true
		}
		if now.Now().Time().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(panePollInterval):
		}
	}
}
