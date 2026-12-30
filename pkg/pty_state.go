// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ptyStatePollInterval is how often a PTY child's transcript is scanned for its
// last turn marker. 3 s is the interval the decision record sampled at
// (2026-12-15) and the interval the SC probe samples at. A var so a test can
// shorten it.
var ptyStatePollInterval = 3 * time.Second

// ptyStateLocateEvery is how many poll ticks a watcher waits between attempts
// to locate a transcript that is not there yet. The direct cwd-derived path is
// stat'ed on every locate and costs nothing when it hits; the glob fallback
// lists every project directory, so it is throttled rather than run every tick.
const ptyStateLocateEvery = 5

// ptyTranscriptState follows one PTY child's transcript and derives its state
// from the last turn marker.
type ptyTranscriptState struct {
	sessionID string
	cwd       string
	path      string
	offset    int64
	state     State
	ticks     int
	registry  SessionRegistry
}

// poll scans the transcript from its last offset and returns the derived state
// and whether it changed since the previous poll.
//
// The scan is offset-aware, not a 256 KB tail read: the turn-start `user` entry
// can sit at offset 945 while the turn's attachment entries push it out of the
// tail window (decision record 2026-12-15). A missing transcript or a read
// error is not evidence of a state change — the previous state is kept and the
// next tick retries.
func (w *ptyTranscriptState) poll(ctx context.Context) (State, bool) {
	if w.path == "" {
		w.ticks++
		w.path = w.locate(ctx)
		if w.path == "" {
			return w.state, false
		}
	}
	next, state, err := scanTranscriptTurnMarker(ctx, w.path, w.offset, w.state)
	if err != nil {
		if os.IsNotExist(err) {
			// The transcript was removed or replaced; look it up again.
			w.path = ""
			w.offset = 0
		}
		return w.state, false
	}
	w.offset = next
	changed := state != "" && state != w.state
	w.state = state
	return w.state, changed
}

// locate finds the session's transcript.
//
// The spawn cwd is only a hint: on macOS `/tmp` is a symlink to `/private/tmp`,
// so the projects slug is built from the resolved path, and a launcher `cd`s
// into its own vault after spawn — the session registry records the directory
// the child actually runs in. Both direct stats are cheap and run every tick;
// the glob over the whole projects tree is the throttled fallback for a
// transcript neither names.
func (w *ptyTranscriptState) locate(ctx context.Context) string {
	dir := tabProjectsDir()
	if dir == "" {
		return ""
	}
	if path := ptyTranscriptAt(dir, w.cwd, w.sessionID); path != "" {
		return path
	}
	if resolved, err := filepath.EvalSymlinks(w.cwd); err == nil && resolved != w.cwd {
		if path := ptyTranscriptAt(dir, resolved, w.sessionID); path != "" {
			return path
		}
	}
	if w.registry == nil {
		w.registry = NewSessionRegistry("")
	}
	if cwd, err := w.registry.Cwd(ctx, w.sessionID); err == nil && cwd != nil && *cwd != "" {
		if path := ptyTranscriptAt(dir, *cwd, w.sessionID); path != "" {
			return path
		}
	}
	if w.ticks%ptyStateLocateEvery != 1 {
		return ""
	}
	return tabTranscriptPathForCwd(w.cwd, w.sessionID)
}

// ptyTranscriptAt returns the transcript path under the projects directory for
// cwd's slug, or "" when it does not exist.
func ptyTranscriptAt(projectsDir, cwd, sessionID string) string {
	if projectsDir == "" || cwd == "" || !tabSafeSessionID(sessionID) {
		return ""
	}
	slug := strings.NewReplacer("/", "-", ".", "-").Replace(cwd)
	path := filepath.Join(projectsDir, slug, sessionID+".jsonl")
	if info, err := os.Stat(path); err == nil && !info.IsDir() {
		return path
	}
	return ""
}

// scanTranscriptTurnMarker reads the complete JSONL lines of path from offset on
// and folds every turn marker into state: a `user` or `assistant` entry means
// generating, a `system` `turn_duration` entry means idle. It returns the offset
// of the next unread line and the state the entries imply (empty when none of
// them is a marker).
//
// A file that shrank below offset was replaced, so the scan starts over from
// zero. A trailing line without its newline is still being written and is read
// on a later poll once complete.
func scanTranscriptTurnMarker(
	ctx context.Context,
	path string,
	offset int64,
	state State,
) (int64, State, error) {
	info, err := os.Stat(path)
	if err != nil {
		return offset, state, err
	}
	size := info.Size()
	if size < offset {
		offset = 0
		state = ""
	}
	if size == offset {
		return offset, state, nil
	}
	// #nosec G304 G703 -- path is a session transcript found in the projects
	// directory under a session id.
	file, err := os.Open(path)
	if err != nil {
		return offset, state, err
	}
	defer func() { _ = file.Close() }()
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return offset, state, err
	}
	reader := bufio.NewReaderSize(file, 64*1024)
	for {
		if ctx != nil {
			select {
			case <-ctx.Done():
				return offset, state, ctx.Err()
			default:
			}
		}
		line, readErr := reader.ReadBytes('\n')
		if readErr == io.EOF {
			// A last line without its newline is still being written.
			return offset, state, nil
		}
		if readErr != nil {
			return offset, state, readErr
		}
		offset += int64(len(line))
		var entry struct {
			Type    string `json:"type"`
			Subtype string `json:"subtype"`
		}
		if json.Unmarshal(line, &entry) != nil {
			continue
		}
		switch {
		case entry.Type == "user" || entry.Type == "assistant":
			state = StateGenerating
		case entry.Type == "system" && entry.Subtype == "turn_duration":
			state = StateIdle
		}
	}
}

// watchPTYState derives a PTY child's generating/idle state from its session
// transcript and folds it into the child's session row.
//
// A TUI child emits no stream-json event stream, so the state its headless
// sibling gets from applyInit/applyStreamEvent/applyResult has no source here.
// The transcript carries the same information: the last entry among `user`,
// `assistant` and `system/turn_duration` says generating or idle (decision
// record 2026-12-15). The watcher stops when the child exits or the daemon
// context ends.
func (s *supervisor) watchPTYState(id string, cwd string) {
	w := &ptyTranscriptState{sessionID: id, cwd: cwd}
	for {
		if s.ctx != nil {
			select {
			case <-s.ctx.Done():
				return
			case <-time.After(ptyStatePollInterval):
			}
		} else {
			time.Sleep(ptyStatePollInterval)
		}
		s.mutex.RLock()
		c := s.sessions[id]
		s.mutex.RUnlock()
		if c == nil {
			return
		}
		if c.snapshot().State == StateExited {
			return
		}
		state, changed := w.poll(s.ctx)
		if !changed {
			continue
		}
		c.applyTranscriptState(state)
	}
}

// applyTranscriptState folds a transcript-derived state into the child.
//
// It never overwrites an exited child — an exit is the multiplexer watcher's
// own verdict, and a stale transcript marker must not resurrect a dead session
// — and ignores a state that is not one of the two the transcript derives.
func (c *child) applyTranscriptState(state State) {
	if state != StateGenerating && state != StateIdle {
		return
	}
	c.mutex.Lock()
	if c.session.State == StateExited || c.session.State == state {
		c.mutex.Unlock()
		return
	}
	c.session.State = state
	c.mutex.Unlock()
	c.publishRecord()
}
