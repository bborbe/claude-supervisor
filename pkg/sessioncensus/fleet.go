// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"
)

// DefaultFleetRowsTimeout bounds the fleet rows read. It is a whole-fleet probe
// (a vault-api list plus a liveness probe per row) and the census runs every
// 60 s, so a slow run degrades to census_ok 0 instead of starving the session
// mix.
const DefaultFleetRowsTimeout = 45 * time.Second

// The fleet family's closed vocabularies. FleetStates' order IS the emission
// order of claude_fleet_rows, and FleetQuantiles' order is the emission order
// of the two absent-age lines — one home each, so a later prompt cannot
// reorder them by accident.
var (
	FleetKinds     = []string{"task", "goal", "topic"}
	FleetStates    = []string{"live", "absent", "unknown", "parked", "held"}
	FleetQuantiles = []float64{0.5, 0.9}
)

// fleetRow is one eligible flagged row. Only the fields the coverage family
// reads are carried.
type fleetRow struct {
	Kind      string
	Role      string
	SessionID string
	Branch    string
	Refused   []string
}

// FleetRowsSource answers the fleet's eligible flagged rows — the Go
// replacement for the `flagged-rows.py --json --no-pane` subprocess the census
// used to run.
//
// The fake in fleet_test.go is hand-written, matching the repo's convention
// (no counterfeiter tooling in go.mod or the Makefile); there is deliberately no
// //counterfeiter:generate directive.
type FleetRowsSource interface {
	Rows(ctx context.Context) ([]pkg.FlaggedRow, error)
}

// FleetReader produces the coverage family from the fleet's own classifier.
type FleetReader struct {
	// Rows answers the fleet's eligible flagged rows. nil yields a named error.
	Rows FleetRowsSource
	// ProjectsDir is the transcript root the absent-row ages are read from,
	// default ~/.claude/projects.
	ProjectsDir string
	// Timeout bounds one rows read, default DefaultFleetRowsTimeout.
	Timeout time.Duration
	Now     libtime.CurrentDateTimeGetter
	// Lister reads the transcript tree. nil means the filesystem.
	Lister pkg.TranscriptLister

	mu          sync.Mutex
	transcripts *transcriptIndex
}

// index is the lazily built directory-listing index, shared with the token
// counter's shape: the absent-row ages resolve from a cached listing rather
// than one whole-tree glob per row.
func (r *FleetReader) index() *transcriptIndex {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.transcripts == nil {
		r.transcripts = newTranscriptIndex(r.Lister)
	}
	return r.transcripts
}

// Read reads the fleet rows once and returns the family, the count of absent
// rows with no transcript, and an error when the family cannot be published.
//
// ⚠️ The receiver is a POINTER so the transcript index survives between ticks.
// On a value receiver `r.classify` would take the address of the copy and the
// cache would be rebuilt cold on every call — correct, and silently useless.
func (r *FleetReader) Read(ctx context.Context) (*Fleet, int, error) {
	if r.Rows == nil {
		return nil, 0, errors.Errorf(ctx, "no fleet rows source wired")
	}
	timeout := r.Timeout
	if timeout == 0 {
		timeout = DefaultFleetRowsTimeout
	}
	readCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	rows, err := r.Rows.Rows(readCtx)
	if err != nil {
		return nil, 0, errors.Wrap(ctx, err, "read fleet rows")
	}
	return r.classify(ctx, fleetRows(rows))
}

// fleetRows maps the source's rows onto the fields the coverage family reads.
func fleetRows(rows []pkg.FlaggedRow) []fleetRow {
	out := make([]fleetRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, fleetRow{
			Kind:      row.Kind,
			Role:      row.Role,
			SessionID: row.SessionID,
			Branch:    row.Branch,
			Refused:   row.Refused,
		})
	}
	return out
}

// classify folds the rows into the coverage family.
func (r *FleetReader) classify(ctx context.Context, rows []fleetRow) (*Fleet, int, error) {
	counts := map[string]map[string]map[string]int{}
	ages := map[string][]float64{}
	untimed := 0
	now := r.now()
	projectsDir := r.projectsDir()
	index := r.index()
	index.refresh(ctx, projectsDir)
	for _, row := range rows {
		if !InEnum(row.Kind, FleetKinds) {
			return nil, 0, errors.Errorf(ctx, "kind outside the fleet vocabulary: %q", row.Kind)
		}
		role := fleetRole(row)
		state, err := rowState(ctx, row)
		if err != nil {
			return nil, 0, err
		}
		ensureFleetCounts(counts, row.Kind, role)
		counts[row.Kind][role][state]++
		if state != "absent" {
			continue
		}
		hit, ok := index.newest(row.SessionID)
		if !ok {
			untimed++
			continue
		}
		ages[role] = append(ages[role], ageSeconds(now, hit.modTime))
	}
	return &Fleet{Counts: counts, Ages: ages}, untimed, nil
}

// fleetWorkerRole is the coverage family's non-manager role.
const fleetWorkerRole = "worker"

// fleetRole maps a row onto the coverage family's two roles. A goal or topic
// row is a manager's; a task row is a manager's only when it says so.
func fleetRole(row fleetRow) string {
	if row.Kind == "goal" || row.Kind == "topic" || row.Role == RoleManager {
		return RoleManager
	}
	return fleetWorkerRole
}

// ensureFleetCounts makes the kind/role pair present with all five states at
// zero, so the renderer emits a zero state rather than dropping it.
func ensureFleetCounts(counts map[string]map[string]map[string]int, kind, role string) {
	if counts[kind] == nil {
		counts[kind] = map[string]map[string]int{}
	}
	if counts[kind][role] == nil {
		counts[kind][role] = map[string]int{}
	}
}

// ageSeconds is now minus mtime in seconds, never negative.
func ageSeconds(now, mtime time.Time) float64 {
	seconds := now.Sub(mtime).Seconds()
	if seconds < 0 {
		return 0
	}
	return seconds
}

// projectsDir is the transcript root, defaulting to ~/.claude/projects.
func (r *FleetReader) projectsDir() string {
	if r.ProjectsDir != "" {
		return r.ProjectsDir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude", "projects")
}

// now reads the injected clock, defaulting to the real one.
func (r *FleetReader) now() time.Time {
	getter := r.Now
	if getter == nil {
		getter = libtime.NewCurrentDateTime()
	}
	return getter.Now().Time()
}
