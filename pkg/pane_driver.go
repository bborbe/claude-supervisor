// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/bborbe/errors"
	"github.com/golang/glog"
)

// PaneRecord is one WezTerm pane reduced to the fields a consumer reads.
//
// ⚠️ PaneID is a lease, not an identifier: WezTerm renumbers and reuses it across
// tab moves and restarts, so a caller resolves it against the LIVE listing rather
// than trusting a value it stored earlier. WindowID is the OS window that owns the
// pane — the hold-window checks read it. TTYName is read for one reason — the
// OSC 1337 escape that activates a pane across OS windows must be written to the
// pane's own tty — and it is a device path, never a credential and never a title.
type PaneRecord struct {
	// WindowID is the OS window that owns the pane.
	WindowID int `json:"window_id"`
	// TabID is the tab inside that window that holds the pane.
	TabID int `json:"tab_id"`
	// IsActive reports whether WezTerm marks the pane as its tab's active pane.
	IsActive bool   `json:"is_active"`
	PaneID   int    `json:"pane_id"`
	Title    string `json:"title"`
	TTYName  string `json:"tty_name"`
}

// PaneDriver lists, activates, reads, types into and kills WezTerm panes.
//
// It is the single owner of the WezTerm CLI in this process. attention-controller
// holds no pane code of its own: it reaches every pane fact and action through the
// routes built over this interface (see handler.Panes / handler.Pane), so exactly
// one daemon moves a pane.
//
// Every failure is an error, never an empty result. "No panes" and "could not
// ask" are different facts, and only the first licenses a claim about a pane: an
// empty listing read successfully proves a recorded pane is gone, while a failed
// read proves nothing.
type PaneDriver interface {
	// List returns the live panes in listing order.
	List(ctx context.Context) ([]PaneRecord, error)
	// Activate brings paneID forward, raising the OS window across windows.
	// It resolves paneID against the live listing first, so a stale id activates
	// nothing and says so.
	Activate(ctx context.Context, paneID int) error
	// ActivateTab brings tabID's pane forward, raising the OS window across
	// windows. It resolves tabID against the live listing first, so a stale id
	// activates nothing and says so.
	ActivateTab(ctx context.Context, tabID int) error
	// TypeText writes text into the pane WITHOUT submitting it. The caller sends
	// Enter separately, once the text is drawn: sent as one burst the TUI swallows
	// the carriage return and leaves the answer unsubmitted.
	TypeText(ctx context.Context, paneID int, text string) error
	// ReadText returns the pane's text, with SGR/OSC escapes when escapes is set.
	// scrollback > 0 starts that many lines above the visible screen
	// (`--start-line -scrollback`); scrollback <= 0 returns the visible screen only.
	// The composer classifier needs the escapes to tell a faint suggestion from a
	// human's draft.
	ReadText(ctx context.Context, paneID int, escapes bool, scrollback int) (string, error)
	// Kill closes the pane. It resolves paneID against the live listing first, so
	// a stale id kills nothing and reports ErrPaneNotFound rather than a wezterm
	// CLI error.
	Kill(ctx context.Context, paneID int) error
	// DtachSend copies text into the dtach session at socket (`dtach -p`). It
	// reaches a session with no WezTerm pane — a detached dtach session has no
	// pane to type into.
	DtachSend(ctx context.Context, socket, text string) error
	// DtachReadText returns the dtach session's text — the transcript tail,
	// because a detached session has no pane to get-text from.
	DtachReadText(ctx context.Context, socket string) (string, error)
}

const (
	// paneListTimeout bounds one `wezterm cli list` subprocess. Without it the
	// call inherits a caller context that is routinely deadline-free, and a wedged
	// mux parks the request indefinitely. 120 s clears the measured slow-mux tail
	// (up to 88.78 s) that the pane-list callers' own budgets were sized against.
	paneListTimeout = 120 * time.Second
	// paneCallTimeout bounds one `get-text` / `send-text` call — the same 30 s
	// retry budget the pane-text callers document.
	paneCallTimeout = 30 * time.Second
	// paneActivateTimeout bounds a whole activation, so no single jump outlives the
	// request that asked for it.
	paneActivateTimeout = 5 * time.Second
	// paneKillTimeout bounds one kill-pane call.
	paneKillTimeout = 5 * time.Second
	// raiseVarName is the WezTerm user-var whose change fires the hook in
	// ~/.config/wezterm/wezterm.lua, which runs pane:activate() + window:focus()
	// with the real window object in hand.
	raiseVarName = "raise"
)

// weztermBinaryCandidates are where the WezTerm CLI is looked for, in order. PATH
// first (portable); the macOS app bundle as the fallback, because it is not on the
// launchd job's PATH and a PATH-only lookup fails in the deployed configuration
// while succeeding in an interactive shell.
var weztermBinaryCandidates = []string{
	"wezterm",
	"/Applications/WezTerm.app/Contents/MacOS/wezterm",
}

// NewWeztermPaneDriver creates the driver over the wezterm binary. bin defaults to
// "wezterm" when empty.
func NewWeztermPaneDriver(bin string) PaneDriver {
	if bin == "" {
		bin = "wezterm"
	}
	return &weztermPaneDriver{bin: bin}
}

type weztermPaneDriver struct {
	bin string
}

// resolveBinary returns the first candidate that resolves to an executable.
func resolveBinary(ctx context.Context, bin string) (string, error) {
	candidates := []string{bin}
	if bin == "wezterm" {
		candidates = weztermBinaryCandidates
	}
	for _, candidate := range candidates {
		if path, err := exec.LookPath(candidate); err == nil {
			return path, nil
		}
	}
	return "", errors.New(ctx, "wezterm not found on PATH or in the macOS app bundle")
}

// List runs `wezterm cli --no-auto-start list --format json`.
//
// ⚠️ --no-auto-start: without it, a GUI whose socket file vanished makes every
// listing spawn a stray wezterm-mux-server, which then answers as the pane source
// and marks every recorded pane unroutable. Failing the listing instead renders
// panes absent, which is true.
func (d *weztermPaneDriver) List(ctx context.Context) ([]PaneRecord, error) {
	binary, err := resolveBinary(ctx, d.bin)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, paneListTimeout)
	defer cancel()
	// #nosec G204 -- binary is resolved from the fixed, compile-time candidate list
	// via exec.LookPath, so neither a caller nor request input can reach it.
	output, err := exec.CommandContext(
		ctx, binary, "cli", "--no-auto-start", "list", "--format", "json",
	).Output()
	if err != nil {
		return nil, errors.Wrap(ctx, err, "list wezterm panes failed")
	}
	var panes []PaneRecord
	if err := json.Unmarshal(output, &panes); err != nil {
		return nil, errors.Wrap(ctx, err, "parse wezterm pane listing failed")
	}
	return panes, nil
}

// Activate brings paneID forward.
//
// The raise happens INSIDE WezTerm rather than through `wezterm cli`: that CLI
// cannot cross OS windows, and macOS Accessibility cannot focus WezTerm's windows
// at all. Writing the OSC 1337 SetUserVar escape to the pane's own tty fires the
// user-var hook in wezterm.lua, which has the real window object and can call
// window:focus(). WezTerm's own `activate-pane` is the same-window fallback.
func (d *weztermPaneDriver) Activate(ctx context.Context, paneID int) error {
	ctx, cancel := context.WithTimeout(ctx, paneActivateTimeout)
	defer cancel()
	panes, err := d.List(ctx)
	if err != nil {
		return errors.Wrap(ctx, err, "list panes failed")
	}
	var target *PaneRecord
	for i := range panes {
		if panes[i].PaneID == paneID {
			target = &panes[i]
			break
		}
	}
	if target == nil {
		return errors.Wrapf(ctx, ErrPaneNotFound, "pane %d is not a live pane", paneID)
	}
	if !d.raise(ctx, *target) {
		if err := d.activatePane(ctx, paneID); err != nil {
			return err
		}
	}
	// The app activation is best-effort and must NOT turn a written escape into a
	// reported failure: the pane is already active inside WezTerm, and a failure
	// here degrades to "focused inside WezTerm", never to "the jump failed".
	d.raiseApp(ctx)
	return nil
}

// ActivateTab brings tabID's pane forward.
//
// It resolves tabID against the live listing first (a stale id activates nothing
// and reports ErrPaneNotFound), then raises the tab's pane the same way Activate
// raises a pane — the OSC 1337 escape fires the user-var hook in wezterm.lua,
// which can cross OS windows. WezTerm's own `activate-tab` is the same-window
// fallback.
func (d *weztermPaneDriver) ActivateTab(ctx context.Context, tabID int) error {
	ctx, cancel := context.WithTimeout(ctx, paneActivateTimeout)
	defer cancel()
	panes, err := d.List(ctx)
	if err != nil {
		return errors.Wrap(ctx, err, "list panes failed")
	}
	var target *PaneRecord
	for i := range panes {
		if panes[i].TabID != tabID {
			continue
		}
		// A split-pane tab has several panes: raise the tab's ACTIVE pane, never
		// just the first match in listing order.
		if target == nil || (panes[i].IsActive && !target.IsActive) {
			target = &panes[i]
		}
	}
	if target == nil {
		return errors.Wrapf(ctx, ErrPaneNotFound, "tab %d is not a live tab", tabID)
	}
	if !d.raise(ctx, *target) {
		if err := d.activateTab(ctx, tabID); err != nil {
			return err
		}
	}
	// Same best-effort app raise as Activate: the tab is already active inside
	// WezTerm, so a failure here degrades to "focused inside WezTerm".
	d.raiseApp(ctx)
	return nil
}

// Kill closes the pane: `wezterm cli --no-auto-start kill-pane --pane-id <id>`.
//
// It resolves paneID against the live listing first, mirroring Activate: a stale
// id kills nothing and surfaces as ErrPaneNotFound (404), never as a wezterm CLI
// failure (500).
//
// A dtach-wrapped session's pane runs the `dtach -A <socket>` attach client: the
// dtach server and its claude process survive a bare kill-pane, so the session is
// closed FIRST through its dtach socket (SIGTERM claude under the server, wait for
// the socket to disappear) and only then is the pane closed. Killing the pane
// alone would leave an orphaned claude behind.
func (d *weztermPaneDriver) Kill(ctx context.Context, paneID int) error {
	panes, err := d.List(ctx)
	if err != nil {
		return errors.Wrap(ctx, err, "list panes failed")
	}
	var target *PaneRecord
	for i := range panes {
		if panes[i].PaneID == paneID {
			target = &panes[i]
			break
		}
	}
	if target == nil {
		return errors.Wrapf(ctx, ErrPaneNotFound, "pane %d is not a live pane", paneID)
	}
	if target.TTYName != "" {
		socket, sockErr := DtachSocketForTTY(ctx, target.TTYName)
		if sockErr != nil {
			return errors.Wrapf(ctx, sockErr, "resolve dtach socket for pane %d failed", paneID)
		}
		if socket != "" {
			if err := DtachKill(ctx, socket); err != nil {
				return errors.Wrapf(ctx, err, "close dtach session for pane %d failed", paneID)
			}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, paneKillTimeout)
	defer cancel()
	binary, err := resolveBinary(ctx, d.bin)
	if err != nil {
		return err
	}
	// #nosec G204 -- binary is the resolved wezterm CLI; paneID is an integer.
	if err := exec.CommandContext(
		ctx, binary, "cli", "--no-auto-start", "kill-pane", "--pane-id", strconv.Itoa(paneID),
	).Run(); err != nil {
		return errors.Wrapf(ctx, err, "kill pane %d failed", paneID)
	}
	return nil
}

// dtachSocketForPane resolves the dtach socket the pane's tty hosts, "" when
// the pane is not a dtach attach client. A pane id absent from the listing
// returns "" so the caller's own wezterm call surfaces the CLI's error (the
// existing contract for a stale pane id on the text route).
func (d *weztermPaneDriver) dtachSocketForPane(ctx context.Context, paneID int) (string, error) {
	panes, err := d.List(ctx)
	if err != nil {
		return "", errors.Wrap(ctx, err, "list panes failed")
	}
	for _, pane := range panes {
		if pane.PaneID != paneID {
			continue
		}
		if pane.TTYName == "" {
			return "", nil
		}
		socket, sockErr := DtachSocketForTTY(ctx, pane.TTYName)
		if sockErr != nil {
			return "", errors.Wrapf(ctx, sockErr, "resolve dtach socket for pane %d failed", paneID)
		}
		return socket, nil
	}
	return "", nil
}

// raise writes the OSC 1337 SetUserVar escape to the pane's tty. Returns false
// when the escape was not written; the caller falls back.
func (d *weztermPaneDriver) raise(ctx context.Context, target PaneRecord) bool {
	if target.TTYName == "" {
		return false
	}
	payload := base64.StdEncoding.EncodeToString([]byte("1"))
	escape := "\033]1337;SetUserVar=" + raiseVarName + "=" + payload + "\007"

	done := make(chan error, 1)
	var cancelled atomic.Bool
	go func() {
		// #nosec G304 -- the path is the tty_name of a pane returned by the LIVE
		// wezterm pane list, not request input: the pane id is resolved against that
		// list before this runs.
		fh, err := os.OpenFile(target.TTYName, os.O_WRONLY, 0)
		if err != nil {
			done <- err
			return
		}
		defer fh.Close()
		// ⚠️ Do NOT write once the caller has given up. On a timeout Activate falls
		// back to `wezterm cli activate-pane`, and a write landing after that fallback
		// would raise the pane a second time, out of order, from an abandoned
		// goroutine. The flag is checked immediately before the write, so the
		// abandoned goroutine exits without touching the tty.
		if cancelled.Load() {
			done <- nil
			return
		}
		_, err = fh.WriteString(escape)
		done <- err
	}()

	select {
	case err := <-done:
		if err != nil {
			glog.V(2).Infof("raise pane %d failed: tty write error: %v", target.PaneID, err)
			return false
		}
		glog.V(2).Infof("raise pane %d: escape written", target.PaneID)
		return true
	case <-ctx.Done():
		cancelled.Store(true)
		glog.V(2).Infof("raise pane %d failed: tty write timed out", target.PaneID)
		return false
	}
}

// activatePane is the same-window fallback through WezTerm's own activation.
func (d *weztermPaneDriver) activatePane(ctx context.Context, paneID int) error {
	binary, err := resolveBinary(ctx, d.bin)
	if err != nil {
		return err
	}
	// #nosec G204 -- binary is the resolved wezterm CLI; paneID is an integer.
	if err := exec.CommandContext(
		ctx, binary, "cli", "--no-auto-start", "activate-pane", "--pane-id", strconv.Itoa(paneID),
	).Run(); err != nil {
		return errors.Wrapf(ctx, err, "activate pane %d failed", paneID)
	}
	return nil
}

// activateTab is the same-window fallback through WezTerm's own tab activation.
func (d *weztermPaneDriver) activateTab(ctx context.Context, tabID int) error {
	binary, err := resolveBinary(ctx, d.bin)
	if err != nil {
		return err
	}
	// #nosec G204 -- binary is the resolved wezterm CLI; tabID is an integer.
	if err := exec.CommandContext(
		ctx, binary, "cli", "--no-auto-start", "activate-tab", "--tab-id", strconv.Itoa(tabID),
	).Run(); err != nil {
		return errors.Wrapf(ctx, err, "activate tab %d failed", tabID)
	}
	return nil
}

// raiseApp makes WezTerm the frontmost macOS app. Bounded and best-effort.
func (d *weztermPaneDriver) raiseApp(ctx context.Context) {
	// #nosec G204 -- the command and every argument are compile-time literals.
	if err := exec.CommandContext(ctx, "open", "-a", "WezTerm").Run(); err != nil {
		glog.V(2).Infof("open -a WezTerm failed (best-effort): %v", err)
	}
}

// TypeText writes text into the pane without submitting it.
//
// ⚠️ --no-paste is load-bearing: without it WezTerm routes the text through the
// paste path, which the TUI renders differently and which a bracketed-paste guard
// can swallow.
//
// ⚠️ It acts on paneID directly and does NOT resolve it against the live listing
// first — unlike Activate. The composer classifier reads the pane on every
// keystroke of a delivery, so a listing call before each read would double the
// subprocess cost on that hot path; a stale id therefore surfaces as the wezterm
// CLI's own error (a 500), not the 404 ErrPaneNotFound maps for Activate.
func (d *weztermPaneDriver) TypeText(ctx context.Context, paneID int, text string) error {
	// A dtach-wrapped session's pane runs the `dtach -A <socket>` attach client:
	// write through the dtach socket (`dtach -p`) so the delivery does not depend
	// on the pane's terminal state. A plain pane keeps `wezterm cli send-text`.
	socket, sockErr := d.dtachSocketForPane(ctx, paneID)
	if sockErr != nil {
		return sockErr
	}
	if socket != "" {
		return DtachSend(ctx, socket, text)
	}
	binary, err := resolveBinary(ctx, d.bin)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, paneCallTimeout)
	defer cancel()
	// #nosec G204 -- binary is the resolved wezterm CLI; paneID is an integer and
	// text is passed as one argv word with --no-paste, so it is typed into the pty
	// rather than interpreted by a shell.
	cmd := exec.CommandContext(
		ctx, binary, "cli", "--no-auto-start", "send-text", "--pane-id", strconv.Itoa(paneID),
		"--no-paste", text,
	)
	cmd.WaitDelay = 500 * time.Millisecond
	if err := cmd.Run(); err != nil {
		return errors.Wrapf(ctx, err, "send-text into pane %d failed", paneID)
	}
	return nil
}

// ReadText returns the pane's text.
//
// scrollback > 0 adds `--start-line -scrollback`, so the read starts that many
// lines above the visible screen; scrollback <= 0 returns the visible screen
// only. ⚠️ Like TypeText it acts on paneID directly without resolving it against
// the live listing: it is called on the composer hot path (every keystroke), so
// an extra listing per read is a cost the delivery loop cannot pay.
func (d *weztermPaneDriver) ReadText(
	ctx context.Context,
	paneID int,
	escapes bool,
	scrollback int,
) (string, error) {
	binary, err := resolveBinary(ctx, d.bin)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, paneCallTimeout)
	defer cancel()
	args := []string{"cli", "--no-auto-start", "get-text", "--pane-id", strconv.Itoa(paneID)}
	if escapes {
		args = append(args, "--escapes")
	}
	if scrollback > 0 {
		args = append(args, "--start-line", strconv.Itoa(-scrollback))
	}
	// #nosec G204 -- binary is the resolved wezterm CLI; paneID and scrollback are integers.
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.WaitDelay = 500 * time.Millisecond
	raw, err := cmd.Output()
	if err != nil {
		return "", errors.Wrapf(ctx, err, "read pane %d failed", paneID)
	}
	return string(raw), nil
}

// DtachSend copies text into the dtach session at socket (`dtach -p`).
func (d *weztermPaneDriver) DtachSend(ctx context.Context, socket, text string) error {
	return DtachSend(ctx, socket, text)
}

// DtachReadText returns the dtach session's text — the transcript tail, since a
// detached session has no pane to get-text from.
func (d *weztermPaneDriver) DtachReadText(ctx context.Context, socket string) (string, error) {
	return DtachTranscriptText(ctx, socket)
}

// Compile-time guard: the driver satisfies its own interface.
var _ PaneDriver = (*weztermPaneDriver)(nil)
