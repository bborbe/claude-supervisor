// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/errors"
)

// OracleRows converts the heartbeat store's rows into the oracle's input rows.
//
// ⚠️ `HeartbeatRow.Live` is a plain bool, so a row that carried no `live` field
// decodes to false and is indistinguishable from an explicit false. The Python
// oracle treats that case as UNKNOWN. Through THIS client it is unreachable —
// the store computes freshness itself and always sends the field — so the
// conversion maps to an always-non-nil pointer and the UNKNOWN arm stays
// unreachable rather than being widened into a struct the POST path shares.
func OracleRows(rows []HeartbeatRow) []OracleRow {
	out := make([]OracleRow, 0, len(rows))
	for _, row := range rows {
		live := row.Live
		out = append(out, OracleRow{
			SessionID: row.SessionID,
			Live:      &live,
			Source:    row.Source,
		})
	}
	return out
}

// PsReader is one `ps -A -o pid=,command=` read.
//
// A nil table with a nil error is still "could not read it" at the call site —
// an empty table would read as "no process holds anything", the direction that
// licenses a wrong ABSENT.
type PsReader interface {
	Table(ctx context.Context) (PsTable, error)
}

// PsTable is `[(pid, command)]` from one process-table read.
type PsTable [][2]string

// NewPsReader creates a PsReader that shells out to `ps`.
func NewPsReader(timeout time.Duration) PsReader {
	return &execPsReader{timeout: timeout}
}

type execPsReader struct {
	timeout time.Duration
}

func (r *execPsReader) Table(ctx context.Context) (PsTable, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-A", "-o", "pid=,command=").Output()
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "read the process table failed")
	}
	return parsePsTable(string(out)), nil
}

// parsePsTable splits `ps` output into pid/command pairs, dropping a line that
// carries no command.
func parsePsTable(out string) PsTable {
	var table PsTable
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 2 {
			continue
		}
		table = append(table, [2]string{fields[0], strings.Join(fields[1:], " ")})
	}
	return table
}

// OracleHolderSource answers whether a live process holds a session id.
type OracleHolderSource interface {
	// Refresh reads the process table once, so a caller listing N sessions does
	// not shell out N times. It is optional: Holder reads the table itself when
	// Refresh was never called.
	Refresh(ctx context.Context)
	Holder(ctx context.Context, sid string) (OracleHolderState, string)
}

// NewHolderSource creates an OracleHolderSource over a process-table reader.
func NewHolderSource(reader PsReader) OracleHolderSource {
	return &holderSource{reader: reader}
}

type holderSource struct {
	reader PsReader
	// table is the per-call cache Refresh fills. Deliberately NOT per-process:
	// the endpoint serves a request at a time, and a table cached across requests
	// would hide a session that started since the last one.
	table PsTable
}

// Refresh reads the table once for the caller's request.
func (s *holderSource) Refresh(ctx context.Context) {
	table, err := s.reader.Table(ctx)
	if err != nil {
		s.table = nil
		return
	}
	s.table = table
}

// Holder scans the table for a process naming sid via `--resume <id>`,
// `--resume=<id>`, `--session-id <id>` or `--session-id=<id>`.
//
// ⚠️ Both spellings are read on purpose: this fleet's headless workers start
// with `--session-id <uuid>` while resumed tab sessions use `--resume <uuid>`,
// so a parser reading only `--resume` would leave the whole headless population
// invisible to this channel — the population whose registry record is most
// likely to lag. `--continue` names no id and is not guessed at.
//
// ⚠️ sid is a PREFIX as well as a full id, because the caller accepts both. A
// prefix matching two live holders is AMBIGUOUS rather than a guess.
func (s *holderSource) Holder(ctx context.Context, sid string) (OracleHolderState, string) {
	sid = strings.ToLower(strings.TrimSpace(sid))
	if sid == "" {
		return OracleHolderUnreadable, "no session id given"
	}
	table := s.table
	if table == nil {
		read, err := s.reader.Table(ctx)
		if err != nil || read == nil {
			return OracleHolderUnreadable, "the process table could not be read"
		}
		table = read
	}
	hits := map[string]string{}
	for _, row := range table {
		for _, target := range resumeTargets(row[1]) {
			low := strings.ToLower(target)
			if low != sid && !strings.HasPrefix(low, sid) {
				continue
			}
			if _, seen := hits[target]; !seen {
				hits[target] = row[0]
			}
		}
	}
	if len(hits) == 0 {
		return OracleHolderNone, "no live process holds it"
	}
	if len(hits) > 1 {
		return OracleHolderAmbiguous, "several live processes hold ids matching it"
	}
	for target, pid := range hits {
		return OracleHolderHeld, "live process " + pid + " holds " + target
	}
	return OracleHolderNone, "no live process holds it"
}

// resumeTargets returns every session id one command line names.
func resumeTargets(command string) []string {
	tokens := strings.Fields(command)
	var targets []string
	for index, token := range tokens {
		switch {
		case token == "--resume" || token == "--session-id":
			if index+1 < len(tokens) {
				targets = append(targets, tokens[index+1])
			}
		case strings.HasPrefix(token, "--resume=") || strings.HasPrefix(token, "--session-id="):
			if _, value, ok := strings.Cut(token, "="); ok {
				targets = append(targets, value)
			}
		}
	}
	return targets
}

// OracleClusterSource answers whether the mirror refreshed the cluster
// reachability marker inside its TTL.
type OracleClusterSource interface {
	Reachable(ctx context.Context) *bool
}

// NewClusterSource creates an OracleClusterSource over the heartbeat store dir.
//
// now is injected rather than read from the clock: the marker's age is a
// measurement, and a package-level time.Now() makes it untestable and puts a
// second clock in a process that already has one.
func NewClusterSource(
	directory string,
	ttl time.Duration,
	now libtime.CurrentDateTimeGetter,
) OracleClusterSource {
	return &clusterSource{directory: directory, ttl: ttl, now: now}
}

type clusterSource struct {
	directory string
	ttl       time.Duration
	now       libtime.CurrentDateTimeGetter
}

// Reachable reports whether the marker is fresh.
//
// ⚠️ A missing marker is FALSE, not nil: no mirror has ever run, so no cluster
// stamp in the store can be trusted as fresh. That errs toward UNKNOWN for
// cluster rows, which is the safe direction.
//
// ⚠️ The Python has a third value — None, "the marker's meaning could not be
// resolved" — because it resolves the marker through another script that may be
// unavailable. This implementation reads the file directly, so that failure mode
// does not exist here and the answer is always non-nil. The oracle still accepts
// nil, so a future source that can fail to resolve has somewhere to say so.
func (s *clusterSource) Reachable(_ context.Context) *bool {
	fresh := false
	if info, err := os.Stat(filepath.Join(s.directory, clusterReachabilityFile)); err == nil {
		fresh = time.Time(s.now.Now()).Sub(info.ModTime()) < s.ttl
	}
	return &fresh
}

// OracleTranscriptSource answers how long a session's transcript has been idle.
type OracleTranscriptSource interface {
	Idle(ctx context.Context, sid string) *time.Duration
}

// NewTranscriptSource creates an OracleTranscriptSource over `<projects>/*`.
func NewTranscriptSource(
	projectsDir string,
	now libtime.CurrentDateTimeGetter,
) OracleTranscriptSource {
	return &transcriptSource{projectsDir: projectsDir, now: now}
}

type transcriptSource struct {
	projectsDir string
	now         libtime.CurrentDateTimeGetter
}

// Idle returns the time since the newest `<projects>/*/<sid>*.jsonl` was
// written, or nil when none exists.
//
// ⚠️ sid may be a PREFIX, so it is matched as a file-name prefix — and glob
// metacharacters and path separators in it are refused, so a hostile id cannot
// widen the match into another session's transcript.
//
// ⚠️ Several matches (one id resumed from two cwds, or a prefix shared by two
// sessions) use the NEWEST mtime: any recent write is a live writer, so the
// ambiguity can only keep the answer non-licensing.
func (s *transcriptSource) Idle(_ context.Context, sid string) *time.Duration {
	if sid == "" || strings.ContainsAny(sid, `*?[]/\`) {
		return nil
	}
	matches, err := filepath.Glob(filepath.Join(s.projectsDir, "*", sid+"*.jsonl"))
	if err != nil {
		return nil
	}
	var newest time.Time
	found := false
	for _, path := range matches {
		info, statErr := os.Stat(path)
		if statErr != nil {
			continue
		}
		if !found || info.ModTime().After(newest) {
			newest = info.ModTime()
			found = true
		}
	}
	if !found {
		return nil
	}
	idle := time.Time(s.now.Now()).Sub(newest)
	if idle < 0 {
		idle = 0
	}
	return &idle
}

// OraclePsTimeout bounds one process-table read. It is the Python's
// `_PS_TIMEOUT_SECONDS`: 5 s sits far above the measured ~30 ms a `ps -A` takes,
// and a wedged `ps` must not turn a verdict into a hang.
const OraclePsTimeout = 5 * time.Second

// clusterReachabilityFile is the marker `live-workers.py` writes and reads.
const clusterReachabilityFile = "_cluster-reachability.json"

// ClusterReachabilityTTL is how old the marker may be before a cluster row's
// staleness stops proving anything. It is `live-workers.py`'s `TTL_SECONDS`,
// kept equal so the reader and the writer cannot disagree about freshness.
const ClusterReachabilityTTL = 60 * time.Second

// ClusterHeartbeatDir resolves the heartbeat store's directory the way
// `live-workers.py`'s `heartbeat_dir()` does: `SUPERVISOR_HEARTBEAT_DIR`, then
// `XDG_STATE_HOME`, then the per-user local state directory, each under
// `claude-supervisor/live`.
//
// ⚠️ A reader that resolved a different path than the writer would report a
// healthy fleet as unreachable, and the unreachable answer is the direction that
// hides a live worker behind a network fault.
func ClusterHeartbeatDir() string {
	if override := os.Getenv("SUPERVISOR_HEARTBEAT_DIR"); override != "" {
		return override
	}
	state := os.Getenv("XDG_STATE_HOME")
	if state == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			home = "."
		}
		state = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(state, "claude-supervisor", "live")
}

// DefaultProjectsDir resolves where transcripts live: `<config>/projects`, with
// config = `$CLAUDE_CONFIG_DIR` or the per-user Claude config directory. It is
// the Python's `_projects_dir`.
func DefaultProjectsDir() string {
	config := os.Getenv("CLAUDE_CONFIG_DIR")
	if config == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			home = "."
		}
		config = filepath.Join(home, ".claude")
	}
	return filepath.Join(config, "projects")
}
