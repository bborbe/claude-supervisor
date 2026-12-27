// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"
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

// OracleRecords converts the session-record store's rows into the oracle's input rows.
func OracleRecords(rows []SessionRecordLiveness) []OracleRecord {
	out := make([]OracleRecord, 0, len(rows))
	for _, row := range rows {
		out = append(out, OracleRecord(row))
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

// HolderFromTable answers whether a live process holds sid, from a process
// table the CALLER already read.
//
// ⚠️ The table is an argument, never a field on a shared struct. An earlier
// revision cached it on the source and had the handler Refresh-then-Holder per
// request; net/http serves requests concurrently, so that was an unsynchronised
// data race on a slice header — two writers can tear it and panic — and a failed
// read that left it nil made Holder re-run `ps` once per session, N × the ps
// timeout for one request. Passing the table makes the sharing impossible to
// express: the caller reads once and closes over an immutable value.
//
// It scans for a process naming sid via `--resume <id>`, `--resume=<id>`,
// `--session-id <id>` or `--session-id=<id>`.
//
// ⚠️ Both spellings are read on purpose: this fleet's headless workers start
// with `--session-id <uuid>` while resumed tab sessions use `--resume <uuid>`,
// so a parser reading only `--resume` would leave the whole headless population
// invisible to this channel — the population whose registry record is most
// likely to lag. `--continue` names no id and is not guessed at.
//
// ⚠️ sid is a PREFIX as well as a full id, because the caller accepts both. A
// prefix matching two live holders is AMBIGUOUS rather than a guess.
// HolderIndex answers "does a live process hold this id" from ONE parse of the
// process table.
//
// ⚠️ It exists because HolderFromTable is O(ids × processes) with an allocation
// per row: the oracle answers every id the store carries (1 478 on 2026-12-11),
// and calling HolderFromTable per id re-parsed every command line 1 478 times —
// 7.96 s of an 8 s profile (14.45 %) plus most of the 42.7 % GC it fed.
type HolderIndex struct {
	// byTarget maps a lower-cased resume target to the FIRST pid that held it,
	// in table order, together with the target's original spelling (which the
	// holder message prints).
	//
	// ⚠️ ONE pid per target, never a slice. A cc-* launcher script is the parent
	// of the claude process it starts and BOTH carry the identical `--resume <id>`
	// — the shape every resumed tab session has. Counting pids read one session as
	// two holders and answered AMBIGUOUS, which is the one verdict that withholds a
	// takeover: five of six goal managers read `cannot-tell` and the topic round
	// dispatched nothing. HolderFromTable keys by target for this same reason, and
	// this index must agree with it.
	byTarget map[string]holderTarget
}

// holderTarget is one resume target and the first pid that held it.
type holderTarget struct {
	target string
	pid    string
}

// NewHolderIndex parses the table once. A nil table yields an index that
// reports every id as unreadable, matching HolderFromTable.
func NewHolderIndex(table PsTable) *HolderIndex {
	index := &HolderIndex{byTarget: make(map[string]holderTarget, len(table))}
	for _, row := range table {
		for _, target := range resumeTargets(row[1]) {
			low := strings.ToLower(target)
			if _, seen := index.byTarget[low]; !seen {
				index.byTarget[low] = holderTarget{target: target, pid: row[0]}
			}
		}
	}
	return index
}

// Lookup answers one id with HolderFromTable's semantics: exact match first,
// then a prefix match, ambiguous when more than one DISTINCT TARGET matches.
//
// ⚠️ Ambiguity counts targets, never pids. Several pids on one target are one
// holder of one session; several targets under one prefix are a genuine guess
// the caller has not licensed, and stay AMBIGUOUS.
func (h *HolderIndex) Lookup(table PsTable, sid string) (OracleHolderState, string) {
	sid = strings.ToLower(strings.TrimSpace(sid))
	if sid == "" {
		return OracleHolderUnreadable, "no session id given"
	}
	if table == nil {
		return OracleHolderUnreadable, "the process table could not be read"
	}
	hits := map[string]string{}
	for low, entry := range h.byTarget {
		if low != sid && !strings.HasPrefix(low, sid) {
			continue
		}
		hits[entry.target] = entry.pid
	}
	return holderVerdictFromHits(hits)
}

func HolderFromTable(table PsTable, sid string) (OracleHolderState, string) {
	sid = strings.ToLower(strings.TrimSpace(sid))
	if sid == "" {
		return OracleHolderUnreadable, "no session id given"
	}
	if table == nil {
		return OracleHolderUnreadable, "the process table could not be read"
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
	return holderVerdictFromHits(hits)
}

// holderVerdictFromHits renders the holder scan's detail text byte-for-byte as
// the Python `_live_holder` does: the held shape names pid and target, the
// ambiguous shape names the count and the first three sorted targets.
func holderVerdictFromHits(hits map[string]string) (OracleHolderState, string) {
	if len(hits) == 0 {
		return OracleHolderNone, "no live process holds it"
	}
	if len(hits) > 1 {
		targets := make([]string, 0, len(hits))
		for target := range hits {
			targets = append(targets, target)
		}
		sort.Strings(targets)
		if len(targets) > 3 {
			targets = targets[:3]
		}
		return OracleHolderAmbiguous, strconv.Itoa(len(hits)) +
			" live processes hold ids matching it (" + strings.Join(targets, ", ") + ")"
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
//
// ⚠️ It hands out a SNAPSHOT, read once per request, rather than answering per
// session id. The per-id form ran one `filepath.Glob(<projects>/*/<sid>*.jsonl)`
// for every id the oracle was asked about, and `Glob` reads and sorts every
// project directory on every call — N full walks of a 66 665-file tree per
// request, which held 194 oracle handlers in `readdir` at once and kept the
// endpoint from answering at all (measured 2026-12-11).
type OracleTranscriptSource interface {
	Snapshot(ctx context.Context) OracleTranscriptSnapshot
}

// OracleTranscriptSnapshot answers idle durations from one listing of the
// transcript tree, so every id in a request is resolved without touching the
// directory tree again.
type OracleTranscriptSnapshot interface {
	Idle(sid string) *time.Duration
}

// TranscriptFile is one `<projects>/<dir>/<name>.jsonl` entry.
type TranscriptFile struct {
	Name string
	Path string
}

// TranscriptDir is one project directory and its modification time. A
// directory's mtime moves when a file inside it is created or deleted — which
// is exactly when a transcript appears — so it is what lets the source re-read
// only the directories that changed.
type TranscriptDir struct {
	Name    string
	Path    string
	ModTime time.Time
}

// TranscriptLister lists the transcript tree one directory at a time.
//
// It is a seam so a test can count per-directory reads and hold one open until
// the request is cancelled. ⚠️ It is deliberately NOT a whole-tree `List`: the
// projects dir holds one directory with ~7 600 entries that takes 4-8 s to read
// on this machine (measured 2026-12-11), so the tree cannot be walked per
// request, and a cache can only skip the walks it can name individually.
type TranscriptLister interface {
	// Dirs lists the project directories under projectsDir, with their mtimes.
	Dirs(ctx context.Context, projectsDir string) ([]TranscriptDir, error)
	// Files lists the `.jsonl` files in one project directory.
	Files(ctx context.Context, dir string) ([]TranscriptFile, error)
}

// NewTranscriptSource creates an OracleTranscriptSource over `<projects>/*`.
func NewTranscriptSource(
	projectsDir string,
	now libtime.CurrentDateTimeGetter,
) OracleTranscriptSource {
	return NewTranscriptSourceWithLister(projectsDir, NewTranscriptLister(), now)
}

// NewTranscriptSourceWithLister creates an OracleTranscriptSource that lists
// the transcript tree through lister.
func NewTranscriptSourceWithLister(
	projectsDir string,
	lister TranscriptLister,
	now libtime.CurrentDateTimeGetter,
) OracleTranscriptSource {
	return &transcriptSource{projectsDir: projectsDir, lister: lister, now: now}
}

type transcriptSource struct {
	projectsDir string
	lister      TranscriptLister
	now         libtime.CurrentDateTimeGetter

	// byDir holds each project directory's last listing, keyed by path, with
	// the directory mtime it was read at. It is the whole reason a request is
	// cheap: a directory that has not changed is not read again.
	mu    sync.Mutex
	byDir map[string]dirListing

	// idleCache memoises a resolved Idle duration per session id for a short
	// TTL. Several tick scripts poll the oracle every few seconds and every
	// request re-stat'ed every matching transcript; the TTL collapses that
	// storm to one stat per id per window. ⚠️ The TTL is far shorter than
	// TranscriptRecentThreshold (120 s), so a cached answer can never turn a
	// recent write into a stale one — the direction that would authorise a
	// resume of a live session.
	idleMu    sync.Mutex
	idleCache map[string]idleEntry
}

// transcriptIdleCacheTTL bounds how long a resolved idle duration is reused.
const transcriptIdleCacheTTL = 5 * time.Second

// transcriptIdleCacheMaxEntries bounds the map so a long-lived daemon does not
// accumulate a row per session id it has ever been asked about.
const transcriptIdleCacheMaxEntries = 512

type idleEntry struct {
	value *time.Duration
	at    time.Time
}

type dirListing struct {
	modTime time.Time
	files   []TranscriptFile
}

// Snapshot answers from the cached listing, reading only the directories whose
// mtime moved since they were last read.
//
// ⚠️ A failed or cancelled read yields no files for that directory, so the
// affected ids answer nil — the oracle reports a missing transcript as
// `unknown`, never as not-live, so an unreadable tree cannot authorise a resume.
// A directory that was readable before keeps its previous listing rather than
// losing it to one bad read.
func (s *transcriptSource) Snapshot(ctx context.Context) OracleTranscriptSnapshot {
	files := s.listChanged(ctx)
	sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })
	return &transcriptSnapshot{files: files, now: s.now, src: s}
}

// listChanged reads the project directory list (one cheap read plus a stat per
// directory) and then reads only the directories whose mtime differs from the
// cached one.
//
// ⚠️ The mutex is held across the reads on purpose. A concurrent request that
// arrives during a slow first read waits and then finds the cache warm, so the
// tree is read once rather than once per in-flight request — the stampede the
// 2026-12-11 outage was made of.
func (s *transcriptSource) listChanged(ctx context.Context) []TranscriptFile {
	dirs, err := s.lister.Dirs(ctx, s.projectsDir)
	if err != nil {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.byDir == nil {
		s.byDir = make(map[string]dirListing, len(dirs))
	}

	seen := make(map[string]struct{}, len(dirs))
	var out []TranscriptFile
	for _, dir := range dirs {
		seen[dir.Path] = struct{}{}
		if cached, ok := s.byDir[dir.Path]; ok && cached.modTime.Equal(dir.ModTime) {
			out = append(out, cached.files...)
			continue
		}
		files, readErr := s.lister.Files(ctx, dir.Path)
		if readErr != nil {
			if cached, ok := s.byDir[dir.Path]; ok {
				out = append(out, cached.files...)
			}
			continue
		}
		s.byDir[dir.Path] = dirListing{modTime: dir.ModTime, files: files}
		out = append(out, files...)
	}
	for path := range s.byDir {
		if _, ok := seen[path]; !ok {
			delete(s.byDir, path)
		}
	}
	return out
}

type transcriptSnapshot struct {
	files []TranscriptFile // sorted by Name
	now   libtime.CurrentDateTimeGetter
	src   *transcriptSource
}

// Idle returns the time since the newest `<projects>/*/<sid>*.jsonl` was
// written, or nil when none exists.
//
// ⚠️ sid may be a PREFIX, so it is matched as a file-name prefix — and glob
// metacharacters and path separators in it are refused, so a hostile id cannot
// widen the match into another session's transcript. The refusal is kept
// although the match is no longer a glob: the accepted id shape is part of the
// oracle's contract, not an artefact of how it was implemented.
//
// ⚠️ Several matches (one id resumed from two cwds, or a prefix shared by two
// sessions) use the NEWEST mtime: any recent write is a live writer, so the
// ambiguity can only keep the answer non-licensing.
//
// ⚠️ Only a RECENT answer is cached (idle <= TranscriptRecentThreshold), for at
// most transcriptIdleCacheTTL. A stale "recent" can only fail to disprove a
// death (the conservative direction); an "old" answer is never cached, because
// a stale "old" would mask a transcript write that happened inside the TTL and
// could license ABSENT for a live session. The cache collapses the per-request
// stat storm on the common recent case without weakening the transcript guard.
func (s *transcriptSnapshot) Idle(sid string) *time.Duration {
	if sid == "" || strings.ContainsAny(sid, `*?[]/\`) {
		return nil
	}
	if value, ok := s.src.cachedIdle(sid); ok {
		return value
	}
	value := s.idleUncached(sid)
	if value != nil && *value <= TranscriptRecentThreshold {
		s.src.storeIdle(sid, value)
	}
	return value
}

// idleUncached resolves the idle duration from this snapshot's listing.
func (s *transcriptSnapshot) idleUncached(sid string) *time.Duration {
	start := sort.Search(len(s.files), func(i int) bool { return s.files[i].Name >= sid })
	var newest time.Time
	found := false
	for i := start; i < len(s.files) && strings.HasPrefix(s.files[i].Name, sid); i++ {
		info, statErr := os.Stat(s.files[i].Path)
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

// cachedIdle returns a resolved duration still inside the cache window.
func (s *transcriptSource) cachedIdle(sid string) (*time.Duration, bool) {
	now := time.Time(s.now.Now())
	s.idleMu.Lock()
	defer s.idleMu.Unlock()
	entry, ok := s.idleCache[sid]
	if !ok || now.Sub(entry.at) >= transcriptIdleCacheTTL {
		return nil, false
	}
	return entry.value, true
}

// storeIdle records a resolved duration, pruning expired rows first once the
// map has grown to its cap.
func (s *transcriptSource) storeIdle(sid string, value *time.Duration) {
	now := time.Time(s.now.Now())
	s.idleMu.Lock()
	defer s.idleMu.Unlock()
	if s.idleCache == nil {
		s.idleCache = make(map[string]idleEntry, 64)
	}
	if len(s.idleCache) >= transcriptIdleCacheMaxEntries {
		for key, entry := range s.idleCache {
			if now.Sub(entry.at) >= transcriptIdleCacheTTL {
				delete(s.idleCache, key)
			}
		}
		// Still full of fresh entries: evict arbitrary rows so the map is
		// bounded by size, not only by expiry.
		for len(s.idleCache) >= transcriptIdleCacheMaxEntries {
			for key := range s.idleCache {
				delete(s.idleCache, key)
				break
			}
		}
	}
	s.idleCache[sid] = idleEntry{value: value, at: now}
}

// NewTranscriptLister lists the transcript tree from the filesystem.
func NewTranscriptLister() TranscriptLister {
	return &dirTranscriptLister{}
}

type dirTranscriptLister struct{}

// Dirs lists projectsDir and stats each entry, keeping the directories.
//
// ⚠️ The context is checked per entry, so a request whose client has gone stops
// here instead of carrying on. An entry that is not a readable directory is
// skipped, as `filepath.Glob` skipped it.
func (l *dirTranscriptLister) Dirs(
	ctx context.Context,
	projectsDir string,
) ([]TranscriptDir, error) {
	projects, err := os.ReadDir(projectsDir)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "read projects dir %s", projectsDir)
	}
	out := make([]TranscriptDir, 0, len(projects))
	for _, project := range projects {
		if err := ctx.Err(); err != nil {
			return nil, errors.Wrapf(ctx, err, "list transcripts under %s", projectsDir)
		}
		path := filepath.Join(projectsDir, project.Name())
		info, statErr := os.Stat(path)
		if statErr != nil || !info.IsDir() {
			continue
		}
		out = append(out, TranscriptDir{Name: project.Name(), Path: path, ModTime: info.ModTime()})
	}
	return out, nil
}

// Files reads one project directory, keeping `.jsonl` names. Only names are
// read — a file is stat'ed only when an id matches it.
//
// ⚠️ The context is checked per entry: this one directory can hold thousands of
// transcripts, and a client that has gone should stop the read where it stands.
func (l *dirTranscriptLister) Files(
	ctx context.Context,
	dir string,
) ([]TranscriptFile, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "read transcripts in %s", dir)
	}
	var out []TranscriptFile
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, errors.Wrapf(ctx, err, "list transcripts in %s", dir)
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".jsonl") {
			continue
		}
		out = append(out, TranscriptFile{Name: name, Path: filepath.Join(dir, name)})
	}
	return out, nil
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
