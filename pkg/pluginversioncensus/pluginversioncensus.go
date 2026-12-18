// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pluginversioncensus

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/livenessoracle"
)

// DefaultMarketplace and DefaultPlugin are the plugin identity the census
// compares against when no flag overrides them.
const (
	DefaultMarketplace = "claude-supervisor"
	DefaultPlugin      = "supervisor"
)

// Marker is one `.in_use/<pid>` marker: the version directory it sits under
// and its mtime in seconds.
type Marker struct {
	Version string
	Mtime   float64
}

// Session is one live-session record from `liveness-oracle --list --json`.
type Session struct {
	SessionID string `json:"sessionId"`
	Name      string `json:"name"`
	PID       *int   `json:"pid"`
}

// Row is one census row: what a live session serves and whether that is the
// installed version.
type Row struct {
	SessionID     string
	SID8          string
	Name          string
	PID           *int
	Loaded        *string
	MarkerMtime   *PythonFloat
	State         string
	Pane          *string
	Jump          *string
	PanesResolved bool
}

// PythonFloat marshals like Python's `json.dumps` of a float: an integral
// value keeps its trailing `.0`, which `encoding/json` would drop.
type PythonFloat float64

// MarshalJSON writes the float the way Python's `repr(float)` does: fixed
// notation between 1e-4 and 1e16 (with a trailing `.0` for whole numbers),
// scientific outside that range.
func (f PythonFloat) MarshalJSON() ([]byte, error) {
	value := float64(f)
	abs := math.Abs(value)
	var text string
	if abs != 0 && (abs < 1e-4 || abs >= 1e16) {
		text = strconv.FormatFloat(value, 'e', -1, 64)
	} else {
		text = strconv.FormatFloat(value, 'f', -1, 64)
		if !strings.Contains(text, ".") {
			text += ".0"
		}
	}
	return []byte(text), nil
}

// MarshalJSON preserves the Python dict's key order: session_id, sid8, name,
// pid, loaded, marker_mtime, state, then pane and jump when pane resolution
// ran.
func (r Row) MarshalJSON() ([]byte, error) {
	if !r.PanesResolved {
		return marshalNoEscape(struct {
			SessionID   string       `json:"session_id"`
			SID8        string       `json:"sid8"`
			Name        string       `json:"name"`
			PID         *int         `json:"pid"`
			Loaded      *string      `json:"loaded"`
			MarkerMtime *PythonFloat `json:"marker_mtime"`
			State       string       `json:"state"`
		}{
			SessionID: r.SessionID, SID8: r.SID8, Name: r.Name, PID: r.PID,
			Loaded: r.Loaded, MarkerMtime: r.MarkerMtime, State: r.State,
		})
	}
	return marshalNoEscape(struct {
		SessionID   string       `json:"session_id"`
		SID8        string       `json:"sid8"`
		Name        string       `json:"name"`
		PID         *int         `json:"pid"`
		Loaded      *string      `json:"loaded"`
		MarkerMtime *PythonFloat `json:"marker_mtime"`
		State       string       `json:"state"`
		Pane        *string      `json:"pane"`
		Jump        *string      `json:"jump"`
	}{
		SessionID: r.SessionID, SID8: r.SID8, Name: r.Name, PID: r.PID,
		Loaded: r.Loaded, MarkerMtime: r.MarkerMtime, State: r.State,
		Pane: r.Pane, Jump: r.Jump,
	})
}

// InstalledVersion returns the version the next session to start will load, or
// nil when the file is unreadable or names no install path.
//
// Read from `installPath`'s basename rather than the sibling `version` key:
// the path is what the cache actually holds.
func InstalledVersion(path, plugin, marketplace string) *string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var data struct {
		Plugins map[string][]struct {
			InstallPath string `json:"installPath"`
		} `json:"plugins"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil
	}
	entries := data.Plugins[plugin+"@"+marketplace]
	if len(entries) == 0 {
		return nil
	}
	trimmed := strings.TrimRight(entries[0].InstallPath, "/")
	if trimmed == "" {
		return nil
	}
	base := filepath.Base(trimmed)
	if base == "." || base == "/" {
		return nil
	}
	return &base
}

// NewestMarker returns the newest `.in_use/<pid>` marker under the plugin's
// cache, or nil when no marker carries the pid.
//
// Newest by mtime alone: sorting `(mtime, version)` tuples would break an mtime
// tie lexicographically on the version string, so two markers written in the
// same tick would resolve `0.9.0` over `0.114.1`.
func NewestMarker(cacheDir, marketplace, plugin string, pid int) *Marker {
	pattern := filepath.Join(
		cacheDir, marketplace, plugin, "*", ".in_use", strconv.Itoa(pid),
	)
	paths, err := filepath.Glob(pattern)
	if err != nil {
		return nil
	}
	var best *Marker
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		version := filepath.Base(filepath.Dir(filepath.Dir(path)))
		modTime := info.ModTime()
		mtime := float64(modTime.Unix()) + float64(modTime.Nanosecond())/1e9
		if best == nil || mtime > best.Mtime {
			best = &Marker{Version: version, Mtime: mtime}
		}
	}
	return best
}

// LiveSessions returns the live-session records from the Go liveness oracle's
// `--list --json`, the in-process replacement for the script's subprocess.
//
// An unreadable probe is an error, never an empty list: the census would then
// report `live: 0 · stale: 0`, which reads as a healthy fleet.
func LiveSessions(ctx context.Context) ([]Session, error) {
	var stdout, stderr bytes.Buffer
	code := livenessoracle.Run(ctx, []string{"--list", "--json"}, &stdout, &stderr)
	if code != 0 {
		return nil, errors.Errorf(
			ctx, "liveness-oracle exited %d: %s", code, strings.TrimSpace(stderr.String()),
		)
	}
	var sessions []Session
	if err := json.Unmarshal(stdout.Bytes(), &sessions); err != nil {
		return nil, errors.Wrapf(ctx, err, "liveness-oracle emitted unparseable JSON")
	}
	return sessions, nil
}

// Census builds one row per live session, sorted stale first, then by loaded
// version and name.
func Census(
	sessions []Session,
	installed *string,
	cacheDir, marketplace, plugin string,
) []Row {
	rows := make([]Row, 0, len(sessions))
	for _, session := range sessions {
		rows = append(rows, rowForSession(session, installed, cacheDir, marketplace, plugin))
	}
	sort.SliceStable(rows, func(i, j int) bool {
		return rowLess(rows[i], rows[j])
	})
	return rows
}

// rowForSession builds the census row for one live session.
func rowForSession(
	session Session,
	installed *string,
	cacheDir, marketplace, plugin string,
) Row {
	var marker *Marker
	if session.PID != nil && *session.PID != 0 {
		marker = NewestMarker(cacheDir, marketplace, plugin, *session.PID)
	}
	var loaded *string
	var mtime *PythonFloat
	if marker != nil {
		version := marker.Version
		loaded = &version
		value := PythonFloat(marker.Mtime)
		mtime = &value
	}
	sid8 := session.SessionID
	if len(sid8) > 8 {
		sid8 = sid8[:8]
	}
	return Row{
		SessionID:   session.SessionID,
		SID8:        sid8,
		Name:        session.Name,
		PID:         session.PID,
		Loaded:      loaded,
		MarkerMtime: mtime,
		State:       stateFor(loaded, installed),
	}
}

// stateFor classifies a session against the installed version. `unknown`
// covers both a session with no marker and an unreadable installed version —
// never folded into `current` or `stale`.
func stateFor(loaded, installed *string) string {
	if loaded == nil || installed == nil {
		return "unknown"
	}
	if *loaded != *installed {
		return "stale"
	}
	return "current"
}

// rowLess is the census sort key: stale first, then loaded version, then name.
func rowLess(a, b Row) bool {
	aStale, bStale := a.State == "stale", b.State == "stale"
	if aStale != bStale {
		return aStale
	}
	aLoaded, bLoaded := "", ""
	if a.Loaded != nil {
		aLoaded = *a.Loaded
	}
	if b.Loaded != nil {
		bLoaded = *b.Loaded
	}
	if aLoaded != bLoaded {
		return aLoaded < bLoaded
	}
	return a.Name < b.Name
}

// Render draws the human report: a header line plus one line per stale row.
func Render(rows []Row, installed *string) string {
	stale := filterState(rows, "stale")
	unknown := filterState(rows, "unknown")
	installedText := "unknown"
	if installed != nil && *installed != "" {
		installedText = *installed
	}
	head := "installed: " + installedText + " · live: " + strconv.Itoa(len(rows)) +
		" · stale: " + strconv.Itoa(len(stale))
	if len(unknown) > 0 {
		head += " · unknown: " + strconv.Itoa(len(unknown))
	}
	lines := make([]string, 0, 1+len(stale))
	lines = append(lines, head)
	for _, row := range stale {
		jump := "—"
		if row.Jump != nil && *row.Jump != "" {
			jump = *row.Jump
		}
		loaded := "None"
		if row.Loaded != nil {
			loaded = *row.Loaded
		}
		lines = append(lines, "  "+row.SID8+"  loaded "+loaded+"  "+row.Name+"  "+jump)
	}
	return strings.Join(lines, "\n")
}

// filterState returns the rows in the given state.
func filterState(rows []Row, state string) []Row {
	out := make([]Row, 0, len(rows))
	for _, row := range rows {
		if row.State == state {
			out = append(out, row)
		}
	}
	return out
}
