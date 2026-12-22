// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"
	"github.com/golang/glog"
)

const (
	// sessionTabWait bounds how long an attach waits for its dtach client to
	// appear, and a detach for its client to go.
	sessionTabWait = 5 * time.Second
	// sessionTabPoll is how often the process table is re-read while waiting.
	sessionTabPoll = 200 * time.Millisecond
	// sessionTabCallTimeout bounds one `wezterm cli` call made here.
	sessionTabCallTimeout = 10 * time.Second
)

// SessionTabRefusedError is an attach or detach that was declined on purpose: nothing
// was opened, closed or signalled. Token is stable for callers to branch on,
// Reason is the sentence a person reads.
type SessionTabRefusedError struct {
	Token  string
	Reason string
}

// Error renders `<token>: <reason>`.
func (r *SessionTabRefusedError) Error() string { return r.Token + ": " + r.Reason }

// The refusal tokens.
const (
	// SessionTabGone — no running process carries the session.
	SessionTabGone = "session-gone"
	// SessionTabNotDtach — the session is not held by dtach. Closing its tab
	// would end it, and there is no socket to attach a new tab to.
	SessionTabNotDtach = "not-dtach"
	// SessionTabElsewhere — a terminal that is not WezTerm shows the session.
	SessionTabElsewhere = "attached-elsewhere"
	// SessionTabNoPane — a detach of a session no WezTerm tab shows.
	SessionTabNoPane = "no-pane"
)

// SessionTabAttachResult is a successful attach.
type SessionTabAttachResult struct {
	PaneID int
	// Opened is true when a new tab was opened, false when an existing one was
	// focused.
	Opened bool
}

// SessionTabs opens and closes the WezTerm tab of a running interactive session
// without touching the session itself.
//
// It works because dtach holds the session's pty: a tab only runs a dtach client,
// so closing it leaves claude running, and a new client shows it again.
type SessionTabs interface {
	// Attach focuses the session's tab, or opens one when it has none.
	Attach(ctx context.Context, sessionID string) (*SessionTabAttachResult, error)
	// Detach closes the session's tab and leaves the session running. It returns
	// the ids of the closed panes.
	Detach(ctx context.Context, sessionID string) ([]int, error)
}

// SessionTabPanes is the pane half of PaneDriver SessionTabs needs.
//
// ⚠️ PaneDriver.Kill is left out on purpose: for a dtach pane it ends the dtach
// session first, which is the one thing a detach must never do.
type SessionTabPanes interface {
	List(ctx context.Context) ([]PaneRecord, error)
	Activate(ctx context.Context, paneID int) error
}

// SessionTabTerminal opens and closes the panes that show a dtach session.
type SessionTabTerminal interface {
	// OpenClient opens a tab running a dtach client on socket.
	OpenClient(ctx context.Context, socket string) (int, error)
	// ClosePane closes the pane and signals nothing but what runs inside it.
	ClosePane(ctx context.Context, paneID int) error
}

// NewSessionTabs creates a SessionTabs. readSnapshot is ReadDtachSnapshot in the
// daemon and a fixture in tests.
func NewSessionTabs(
	registry SessionRegistry,
	panes SessionTabPanes,
	terminal SessionTabTerminal,
	readSnapshot func(ctx context.Context) (DtachSnapshot, error),
) SessionTabs {
	return &sessionTabs{
		registry:     registry,
		panes:        panes,
		terminal:     terminal,
		readSnapshot: readSnapshot,
		// Its own locks, not the daemon's turn locks: a session in a long turn must
		// still be attachable.
		locks: NewSessionLocks(),
		wait:  sessionTabWait,
		poll:  sessionTabPoll,
	}
}

type sessionTabs struct {
	registry     SessionRegistry
	panes        SessionTabPanes
	terminal     SessionTabTerminal
	readSnapshot func(ctx context.Context) (DtachSnapshot, error)
	locks        *SessionLocks
	wait         time.Duration
	poll         time.Duration
}

// sessionTabView is where one session shows right now, from fresh reads.
type sessionTabView struct {
	socket string
	// panes are the WezTerm panes showing the session, in listing order.
	panes []int
	// otherTTY is a dtach client's tty that no WezTerm pane owns, "" when none.
	otherTTY string
}

func (s *sessionTabs) Attach(
	ctx context.Context,
	sessionID string,
) (*SessionTabAttachResult, error) {
	// The lock covers the check and the spawn, so two quick clicks open one tab.
	release, err := s.locks.Acquire(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	defer release()
	view, err := s.view(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if len(view.panes) > 0 {
		if err := s.panes.Activate(ctx, view.panes[0]); err != nil {
			return nil, errors.Wrapf(ctx, err, "focus pane %d", view.panes[0])
		}
		return &SessionTabAttachResult{PaneID: view.panes[0]}, nil
	}
	if view.socket == "" {
		return nil, &SessionTabRefusedError{
			Token:  SessionTabNotDtach,
			Reason: "the session is not held by dtach, so no tab can be attached to it",
		}
	}
	if view.otherTTY != "" {
		return nil, &SessionTabRefusedError{
			Token:  SessionTabElsewhere,
			Reason: "the session is already open in another terminal (" + view.otherTTY + ")",
		}
	}
	paneID, err := s.terminal.OpenClient(ctx, view.socket)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "open a tab for session %s", sessionID)
	}
	attached, err := s.waitFor(ctx, sessionID, func(view *sessionTabView) bool {
		return containsPane(view.panes, paneID)
	})
	if err != nil {
		return nil, err
	}
	if !attached {
		// Never leave a dead tab behind. The pane is this call's own, and closing it
		// can end nothing but the client inside it.
		if closeErr := s.terminal.ClosePane(ctx, paneID); closeErr != nil {
			glog.V(2).Infof("close unattached pane %d failed: %v", paneID, closeErr)
		}
		return nil, errors.Errorf(
			ctx, "pane %d did not attach to session %s within %s", paneID, sessionID, s.wait,
		)
	}
	// The tab is open and attached; a failed raise only leaves it in the background.
	if err := s.panes.Activate(ctx, paneID); err != nil {
		glog.Warningf("focus new pane %d of session %s failed: %v", paneID, sessionID, err)
	}
	return &SessionTabAttachResult{PaneID: paneID, Opened: true}, nil
}

func (s *sessionTabs) Detach(ctx context.Context, sessionID string) ([]int, error) {
	release, err := s.locks.Acquire(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	defer release()
	view, err := s.view(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if view.socket == "" {
		return nil, &SessionTabRefusedError{
			Token:  SessionTabNotDtach,
			Reason: "the session is not held by dtach, so closing its tab would end it",
		}
	}
	if len(view.panes) == 0 {
		return nil, &SessionTabRefusedError{
			Token:  SessionTabNoPane,
			Reason: "no WezTerm tab shows the session",
		}
	}
	for _, paneID := range view.panes {
		if err := s.terminal.ClosePane(ctx, paneID); err != nil {
			return nil, errors.Wrapf(ctx, err, "close pane %d of session %s", paneID, sessionID)
		}
	}
	// view reports a session whose process is gone as a refusal, so a detach that
	// ended the session surfaces here as an error, never as a success.
	gone, err := s.waitFor(ctx, sessionID, func(view *sessionTabView) bool {
		return len(view.panes) == 0
	})
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "check session %s after closing its tab", sessionID)
	}
	if !gone {
		return nil, errors.Errorf(ctx, "the tab of session %s is still open after %s", sessionID, s.wait)
	}
	return view.panes, nil
}

// waitFor re-reads the session's view until done accepts it or the wait elapses.
func (s *sessionTabs) waitFor(
	ctx context.Context,
	sessionID string,
	done func(view *sessionTabView) bool,
) (bool, error) {
	deadline := time.Now().Add(s.wait)
	for {
		view, err := s.view(ctx, sessionID)
		if err != nil {
			return false, err
		}
		if done(view) {
			return true, nil
		}
		if !time.Now().Before(deadline) {
			return false, nil
		}
		select {
		case <-ctx.Done():
			return false, errors.Wrap(ctx, ctx.Err(), "waiting for the session's tab")
		case <-time.After(s.poll):
		}
	}
}

// view reads the registry, the process table and the pane list, uncached: a
// decision to open or close a tab must not rest on a reading seconds old.
//
// dtach is read from the process tree, never from CC_DETACHED: that variable is
// inherited, and named sessions that had no dtach above them.
func (s *sessionTabs) view(ctx context.Context, sessionID string) (*sessionTabView, error) {
	entries, err := s.registry.Entries(ctx)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "read session registry")
	}
	snapshot, err := s.readSnapshot(ctx)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "read process table")
	}
	running := snapshot.byPID()
	pid := 0
	for _, entry := range entries {
		if entry.SessionID != sessionID {
			continue
		}
		if _, ok := running[entry.PID]; ok {
			pid = entry.PID
			break
		}
	}
	if pid == 0 {
		return nil, &SessionTabRefusedError{
			Token:  SessionTabGone,
			Reason: "the session is not running any more",
		}
	}
	panes, err := s.panes.List(ctx)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "list panes")
	}
	view := &sessionTabView{socket: snapshot.SocketForPID(pid)}
	ttys := []string{strings.TrimPrefix(running[pid].TTY, "/dev/")}
	if view.socket != "" {
		ttys = snapshot.clientTTYs(view.socket)
	}
	view.panes, view.otherTTY = matchPanes(panes, ttys)
	return view, nil
}

// matchPanes returns the panes on any of ttys, and one tty no pane owns.
func matchPanes(panes []PaneRecord, ttys []string) ([]int, string) {
	var ids []int
	other := ""
	for _, tty := range ttys {
		if tty == "" || tty == "??" {
			continue
		}
		found := false
		for _, pane := range panes {
			if strings.TrimPrefix(pane.TTYName, "/dev/") == tty {
				ids = append(ids, pane.PaneID)
				found = true
			}
		}
		if !found {
			other = tty
		}
	}
	return ids, other
}

func containsPane(panes []int, paneID int) bool {
	for _, candidate := range panes {
		if candidate == paneID {
			return true
		}
	}
	return false
}

// NewWeztermSessionTabTerminal creates the terminal half over the wezterm binary.
// bin defaults to "wezterm" when empty.
func NewWeztermSessionTabTerminal(bin string) SessionTabTerminal {
	if bin == "" {
		bin = "wezterm"
	}
	return &weztermSessionTabTerminal{bin: bin}
}

type weztermSessionTabTerminal struct {
	bin string
}

// OpenClient runs `wezterm cli spawn -- dtach -a <socket> -r ctrl_l`.
//
// `-a` attaches only: on a socket nobody serves it exits, it never starts a
// session. `-r ctrl_l` redraws, because Claude Code repaints on SIGWINCH only
// when the size changed and a same-sized tab would stay blank.
func (t *weztermSessionTabTerminal) OpenClient(ctx context.Context, socket string) (int, error) {
	dtach, err := resolveDtachBinary()
	if err != nil {
		return 0, err
	}
	out, err := t.run(ctx, "spawn", "--", dtach, "-a", socket, "-r", "ctrl_l")
	if err != nil {
		return 0, err
	}
	paneID, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		return 0, errors.Wrapf(ctx, err, "wezterm spawn answered no pane id: %q", out)
	}
	return paneID, nil
}

// ClosePane runs a bare `wezterm cli kill-pane`.
func (t *weztermSessionTabTerminal) ClosePane(ctx context.Context, paneID int) error {
	_, err := t.run(ctx, "kill-pane", "--pane-id", strconv.Itoa(paneID))
	return err
}

func (t *weztermSessionTabTerminal) run(ctx context.Context, args ...string) (string, error) {
	binary, err := resolveBinary(ctx, t.bin)
	if err != nil {
		return "", err
	}
	callCtx, cancel := context.WithTimeout(ctx, sessionTabCallTimeout)
	defer cancel()
	// #nosec G204 -- binary is the resolved wezterm CLI; the arguments are literals,
	// a pane id, and a dtach socket path read from the session's own argv.
	out, err := exec.CommandContext(
		callCtx, binary, append([]string{"cli", "--no-auto-start"}, args...)...,
	).Output()
	if err != nil {
		return "", errors.Wrapf(ctx, err, "wezterm cli %s failed", args[0])
	}
	return string(out), nil
}
