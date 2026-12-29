// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os/exec"
	"time"

	"github.com/bborbe/errors"
)

// TabPanes is the part of PaneDriver a tab's terminal needs.
type TabPanes interface {
	List(ctx context.Context) ([]PaneRecord, error)
	ReadText(ctx context.Context, paneID int, escapes bool, scrollback int) (string, error)
	TypeText(ctx context.Context, paneID int, text string) error
}

// TabSocket reads and types through a dtach socket.
type TabSocket interface {
	// Screen returns the session's screen. tty is the session's own terminal, whose
	// size the reading must not change.
	Screen(ctx context.Context, socket string, tty string) (string, error)
	Type(ctx context.Context, socket string, text string) error
}

// NewTabTerminals creates a TabTerminals. readSnapshot is ReadDtachSnapshot in the
// daemon and a fixture in tests.
func NewTabTerminals(
	registry SessionRegistry,
	panes TabPanes,
	socket TabSocket,
	readSnapshot func(ctx context.Context) (DtachSnapshot, error),
	transcripts TabTranscripts,
) TabTerminals {
	return &tabTerminals{
		registry:     registry,
		panes:        panes,
		socket:       socket,
		readSnapshot: readSnapshot,
		transcripts:  transcripts,
	}
}

type tabTerminals struct {
	registry     SessionRegistry
	panes        TabPanes
	socket       TabSocket
	readSnapshot func(ctx context.Context) (DtachSnapshot, error)
	transcripts  TabTranscripts
}

// Resolve finds the session's process and its terminal, from fresh readings: a
// pane id is reused after a tab closed, and a pid after a process ended.
//
// The process table is read last, for the reason given at sessionTabs.view.
func (t *tabTerminals) Resolve(ctx context.Context, sessionID string) (TabTerminal, error) {
	ctx, cancel := context.WithTimeout(ctx, sessionTabReadTimeout)
	defer cancel()
	entries, err := freshEntries(ctx, t.registry)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "read session registry failed")
	}
	// Not fatal yet: a dtach session is reached without WezTerm.
	panes, panesErr := t.panes.List(ctx)
	snapshot, err := t.readSnapshot(ctx)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "read process table failed")
	}
	located := locateSession(entries, snapshot.byPID(), sessionID)
	if located == nil {
		return nil, errors.Errorf(ctx, "session %s has no running process", sessionID)
	}
	if located.entry.ParkedJobID != "" {
		return nil, errors.Errorf(ctx, "session %s shows background job %s in its terminal, not itself",
			sessionID, located.entry.ParkedJobID)
	}
	if located.entry.JobID != "" {
		if located, err = t.front(ctx, entries, snapshot.byPID(), located.entry); err != nil {
			return nil, err
		}
	}
	shown := located.view(snapshot, panes).panes
	if located.socket != "" {
		if panesErr != nil && len(snapshot.ClientTTYs(located.socket)) > 0 {
			// Somebody is looking at it, perhaps in a pane that could not be listed.
			// Reading the socket may resize the terminal, so wait for the list.
			return nil, errors.Wrap(ctx, panesErr, "list panes failed")
		}
		terminal := &socketTerminal{socket: t.socket, path: located.socket, tty: located.claude.TTY}
		if len(shown) > 0 {
			// A pane is read rather than the socket: reading the socket attaches a
			// client and makes the session redraw.
			return &shownSocketTerminal{socketTerminal: terminal, pane: paneTerminal{panes: t.panes, id: shown[0]}}, nil
		}
		return terminal, nil
	}
	if panesErr != nil {
		return nil, errors.Wrap(ctx, panesErr, "list panes failed")
	}
	if len(shown) != 1 {
		return nil, errors.Errorf(ctx, "session %s is shown by %d panes, not by one", sessionID, len(shown))
	}
	return &paneTerminal{panes: t.panes, id: shown[0]}, nil
}

// front finds the interactive session that shows a background job in its terminal.
// The job's own terminal belongs to Claude Code's background daemon, and nobody
// sees it.
//
// The registry alone is not enough: an entry left over from an earlier view would
// send the message into another conversation. So the front session's transcript has
// to end with its continuation in exactly this session.
func (t *tabTerminals) front(
	ctx context.Context,
	entries []RegistryEntry,
	running map[int]DtachProc,
	job RegistryEntry,
) (*locatedSession, error) {
	var found *locatedSession
	for _, entry := range entries {
		if entry.ParkedJobID != job.JobID {
			continue
		}
		located := locateSession(entries, running, entry.SessionID)
		if located == nil || located.entry.PID != entry.PID {
			continue
		}
		if found != nil {
			return nil, errors.Errorf(ctx, "background session %s is shown by more than one session", job.SessionID)
		}
		found = located
	}
	if found == nil {
		return nil, errors.Errorf(ctx, "background session %s is not shown in any terminal", job.SessionID)
	}
	next, err := t.transcripts.ContinuedAs(ctx, found.entry.SessionID)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "read the end of session %s failed", found.entry.SessionID)
	}
	if next != job.SessionID {
		return nil, errors.Errorf(ctx, "session %s does not continue as background session %s",
			found.entry.SessionID, job.SessionID)
	}
	return found, nil
}

// paneTerminal is a session that runs directly in a WezTerm pane.
type paneTerminal struct {
	panes TabPanes
	id    int
}

func (p *paneTerminal) Screen(ctx context.Context) (string, error) {
	return p.panes.ReadText(ctx, p.id, true, 0)
}

func (p *paneTerminal) Type(ctx context.Context, text string) error {
	return p.panes.TypeText(ctx, p.id, text)
}

// socketTerminal is a session held by dtach.
type socketTerminal struct {
	socket TabSocket
	path   string
	tty    string
}

func (s *socketTerminal) Screen(ctx context.Context) (string, error) {
	return s.socket.Screen(ctx, s.path, s.tty)
}

func (s *socketTerminal) Type(ctx context.Context, text string) error {
	return s.socket.Type(ctx, s.path, text)
}

// shownSocketTerminal is a session held by dtach that a WezTerm pane shows.
type shownSocketTerminal struct {
	*socketTerminal
	pane paneTerminal
}

func (s *shownSocketTerminal) Screen(ctx context.Context) (string, error) {
	return s.pane.Screen(ctx)
}

const (
	// dtachScreenTimeout bounds one capture. A busy session redraws its spinner all
	// the time and never goes quiet, so for it this is the length of the capture.
	dtachScreenTimeout = 3 * time.Second
	// dtachScreenQuiet is the silence that ends a capture early.
	dtachScreenQuiet = 200 * time.Millisecond
	// The size given to a session that never had one.
	dtachDefaultRows = 50
	dtachDefaultCols = 200
)

// NewDtachTabSocket creates the TabSocket over the dtach binary.
func NewDtachTabSocket() TabSocket {
	return dtachTabSocket{}
}

type dtachTabSocket struct{}

// Screen attaches a second, short-lived dtach client that asks for a redraw, and
// captures that. dtach allows several clients, so a person's own stays attached.
// The client's terminal gets the size of the session's, or attaching would resize
// the session.
//
// DtachReadText is no substitute: it returns the conversation, not the screen, so
// it shows neither a draft nor a menu.
func (dtachTabSocket) Screen(ctx context.Context, socket string, tty string) (string, error) {
	binary, err := resolveDtachBinary()
	if err != nil {
		return "", errors.Wrap(ctx, err, "find dtach failed")
	}
	rows, cols, ok := terminalSize(tty)
	if !ok {
		// Attaching with a guessed size would resize the session for good.
		return "", errors.Errorf(ctx, "size of terminal %s is unknown", tty)
	}
	if rows == 0 || cols == 0 {
		rows, cols = dtachDefaultRows, dtachDefaultCols
	}
	// #nosec G204 G702 -- binary is the resolved dtach; socket comes from the session's own argv.
	cmd := exec.Command(binary, "-a", socket, "-r", "ctrl_l", "-E")
	return captureScreen(ctx, cmd, rows, cols, dtachScreenTimeout, dtachScreenQuiet, func(screen string) bool {
		box := observeComposer(screen)
		return box.State == composerDialog || box.State != composerUnknown && box.Live
	}, func() bool {
		// A session that has ended has no size to restore.
		now, _, ok := terminalSize(tty)
		return !ok || now == rows
	})
}

func (dtachTabSocket) Type(ctx context.Context, socket string, text string) error {
	return DtachSend(ctx, socket, text)
}
