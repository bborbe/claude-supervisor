// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"context"
	"net/http"
	"os"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
)

// sessionActivityResponse is the body of GET /api/1.0/sessions/{id}/activity.
type sessionActivityResponse struct {
	SessionID        string     `json:"session_id"`
	TranscriptMtime  *time.Time `json:"transcript_mtime"`
	RegistryLocation string     `json:"registry_location"`
	LastActivity     *time.Time `json:"last_activity"`
}

// handleActivity serves the per-session activity view: the transcript file's
// mtime, the registry file's location, and the later of the two as
// last_activity. It replaces the board's own reads of ~/.claude/projects and
// ~/.claude/sessions for one session.
func handleActivity(
	ctx context.Context,
	resp http.ResponseWriter,
	req *http.Request,
	id string,
	extras SessionExtras,
) {
	if err := clearWriteDeadline(ctx, resp); err != nil {
		writeError(resp, http.StatusInternalServerError, err)
		return
	}
	if req.Method != http.MethodGet {
		writeError(resp, http.StatusMethodNotAllowed,
			errors.Errorf(ctx, "method %q not allowed", req.Method))
		return
	}
	if extras.Registry == nil || extras.Transcripts == nil {
		writeError(resp, http.StatusServiceUnavailable,
			errors.Errorf(ctx, "activity route is not configured"))
		return
	}
	cwd, location, err := resolveRegistry(ctx, extras.Registry, id)
	if err != nil {
		writeError(resp, http.StatusInternalServerError, err)
		return
	}
	if cwd == nil && extras.Supervisor != nil {
		// A headless child this daemon spawned may not be in the harness
		// registry; its cwd comes from the child table, which is enough to
		// resolve the transcript path.
		if child, getErr := extras.Supervisor.Get(ctx, id); getErr == nil && child.Cwd != "" {
			cwd = &child.Cwd
		}
	}
	if cwd == nil && location == "" {
		writeError(resp, http.StatusNotFound,
			errors.Errorf(ctx, "session %q not found", id))
		return
	}
	var mtime *time.Time
	if reader, ok := extras.Transcripts.(pkg.TranscriptMtimeReader); ok {
		mtime, err = reader.Mtime(ctx, id, cwd)
		if err != nil {
			writeError(resp, http.StatusInternalServerError, err)
			return
		}
	}
	writeJSON(resp, http.StatusOK, sessionActivityResponse{
		SessionID:        id,
		TranscriptMtime:  mtime,
		RegistryLocation: location,
		LastActivity:     latestTime(mtime, fileMtime(location)),
	})
}

// resolveRegistry resolves a session's cwd and registry file in one lookup when
// the registry offers Resolve, and falls back to the two single-field calls
// otherwise, so a fake that implements only SessionRegistry keeps working.
func resolveRegistry(
	ctx context.Context,
	registry pkg.SessionRegistry,
	id string,
) (*string, string, error) {
	if resolver, ok := registry.(pkg.RegistryResolver); ok {
		return resolver.Resolve(ctx, id)
	}
	cwd, err := registry.Cwd(ctx, id)
	if err != nil {
		return nil, "", err
	}
	location := ""
	if locator, ok := registry.(pkg.RegistryLocator); ok {
		location, err = locator.Location(ctx, id)
		if err != nil {
			return nil, "", err
		}
	}
	return cwd, location, nil
}

// fileMtime returns the file's mtime, or nil when it cannot be read.
//
// A missing or unreadable registry file is an absence, not an error: the
// location is already reported, and last_activity falls back to the transcript.
func fileMtime(path string) *time.Time {
	if path == "" {
		return nil
	}
	// #nosec G703 -- path is the registry file this process read the entry from,
	// not caller-supplied input; the registry directory is fixed by the daemon.
	info, err := os.Stat(path)
	if err != nil {
		return nil
	}
	mtime := info.ModTime()
	return &mtime
}

// latestTime returns the later of two optional times.
func latestTime(a, b *time.Time) *time.Time {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	if b.After(*a) {
		return b
	}
	return a
}

// findRegistryEntry returns the registry entry for a session, or nil when the
// registry does not list it.
func findRegistryEntry(
	ctx context.Context,
	registry pkg.SessionRegistry,
	id string,
) (*pkg.RegistryEntry, error) {
	entries, err := registry.Entries(ctx)
	if err != nil {
		return nil, err
	}
	for i := range entries {
		if entries[i].SessionID == id {
			return &entries[i], nil
		}
	}
	return nil, nil
}

// paneForEntry resolves the WezTerm pane id for a registry entry's pid.
func paneForEntry(
	ctx context.Context,
	joiner pkg.PaneJoiner,
	entry *pkg.RegistryEntry,
) (string, error) {
	panes, err := joiner.PanesForPIDs(ctx, []int{entry.PID})
	if err != nil {
		return "", err
	}
	return panes[entry.PID], nil
}
