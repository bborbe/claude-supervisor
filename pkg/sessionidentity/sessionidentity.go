// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package sessionidentity is the ONE reader of Claude Code's session registry
// (`~/.claude/sessions/<pid>.json`) — the plugin's identity store. It answers
// which sessions exist, what each is called now, every name it has held, the
// cwd to resume it into, and which pid holds its socket.
//
// It is NOT the liveness authority: the verdict "is this session id live?" is
// session-liveness's, which reads the attention store's heartbeat endpoint and
// falls back to this registry. What stays here is identity.
//
// The registry is read from `commands/` and `agents/` by a restated
// `grep -l "<id>" ~/.claude/sessions/*.json`, and on 2026-09-26 a manager
// hand-rolled a SECOND instrument over the same directory. The two disagreed
// about what an id argument means — `grep -l` is substring matching, so a prefix
// is legal; the hand-rolled reader did an exact key lookup, so an 8-char prefix
// read as ABSENT, and it published `registry ABSENT` for two live sessions as
// confirmed verdicts. This package is the one reader.
//
// Ported from `scripts/session-identity.py`. The measured facts the machinery
// rests on are carried on the functions that use them: the per-pid `ps` cost
// curve, the pid-reuse window that bounds the start-time cache TTL, and the
// UTC-vs-local zone split between a record's `procStart` and `ps -o lstart=`.
package sessionidentity

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ctimeLayout is the format both `ps -o lstart=` and the registry's `procStart`
// carry. Go's `2` matches a one- or two-digit day, so the whitespace-collapsed
// form parses either.
const ctimeLayout = "Mon Jan 2 15:04:05 2006"

// Entry is one session registry record, as the dict reader returns it.
//
// Alive is a THREE-state — true, false, or nil — not a bool. `os.kill(pid, 0)`
// proves only that the pid is OCCUPIED, never that the process holding it is this
// session. true means occupied AND the record's procStart matches the live
// holder's start time; false means the pid is gone, or is held by a process that
// is not this record's; nil means the pid IS occupied but the record carries no
// usable procStart, so identity cannot be established. nil is "cannot tell", and
// a caller must read it as UNKNOWN — never as death.
type Entry struct {
	PID         int
	Status      string
	Name        string
	FormerNames []string
	CWD         string
	NameSource  string
	Alive       *bool
}

// Record is one registry file, as the list reader returns it. The list shape
// preserves two files that claim one session id; the dict collapses them. Both
// exist because they answer different questions.
type Record struct {
	Path string
	Data map[string]any
}

// Registry reads one session registry directory. The zero value reads the
// environment's directory; Dir overrides it.
type Registry struct {
	// Dir is the registry directory; empty resolves to the environment's, then
	// `~/.claude/sessions`.
	Dir string
}

// NewRegistry builds a registry over dir, or the environment's directory when
// dir is empty.
func NewRegistry(dir string) *Registry { return &Registry{Dir: dir} }

func (r *Registry) dir() string {
	if r.Dir != "" {
		return r.Dir
	}
	return registryDir()
}

// Read returns every session the registry holds, keyed by session id, and reports
// whether the registry could be read at all.
//
// A false second return and an empty map are different answers and must stay so:
// an empty map is "read it, no session is live"; false is "could not read it".
// Collapsing them is how a permissions error becomes a confident all-clear.
func (r *Registry) Read() (map[string]Entry, bool) {
	return r.read(nil)
}

// ReadContext is Read with cooperative cancellation: a non-nil ctx stops the file
// loop and bounds the process-table probe by the caller's deadline.
func (r *Registry) ReadContext(ctx context.Context) (map[string]Entry, bool) {
	return r.read(ctx)
}

// read is the shared body of Read and ReadContext; a nil ctx means no cancellation.
func (r *Registry) read(ctx context.Context) (map[string]Entry, bool) {
	cancelled := func() bool { return ctx != nil && ctx.Err() != nil }
	if cancelled() {
		return nil, false
	}
	dir := r.dir()
	if !isDir(dir) {
		return nil, false
	}
	paths, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, false
	}
	out := make(map[string]Entry, len(paths))
	// pidKnown records whether a record carried an integer pid, so a record with no
	// pid at all can read "cannot tell" (nil) rather than death.
	pidKnown := make(map[string]bool, len(paths))
	type occupiedEntry struct {
		sid       string
		pid       int
		procStart string
	}
	occupied := make([]occupiedEntry, 0, len(paths))
	occupiedBySid := make(map[string][]occupiedEntry, len(paths))
	for _, path := range paths {
		if cancelled() {
			return nil, false
		}
		rec, ok := readJSON(path)
		if !ok {
			continue
		}
		sid := asString(rec["sessionId"])
		if sid == "" {
			continue
		}
		pid, pidOK := asInt(rec["pid"])
		held := false
		if pidOK {
			// PermissionError means the process exists but is not ours — that is
			// life, not death, so it still counts as occupied.
			if err := syscall.Kill(pid, 0); err == nil || errors.Is(err, syscall.EPERM) {
				held = true
			}
		}
		pidKnown[sid] = pidOK
		out[sid] = Entry{
			PID:         pid,
			Status:      asString(rec["status"]),
			Name:        asString(rec["name"]),
			FormerNames: formerNames(rec["formerNames"]),
			CWD:         asString(rec["cwd"]),
			NameSource:  asString(rec["nameSource"]),
		}
		if held {
			entry := occupiedEntry{sid: sid, pid: pid, procStart: asString(rec["procStart"])}
			occupied = append(occupied, entry)
			occupiedBySid[sid] = append(occupiedBySid[sid], entry)
		}
	}
	if len(occupied) > 0 {
		// Identity pass, after every file is read so the probe sees the whole
		// occupied set at once and can answer each pid from the shared cache.
		deadline := time.Now().Add(secondsDuration(psBudget()))
		if ctx != nil {
			if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
				deadline = ctxDeadline
			}
		}
		pids := make([]int, 0, len(occupied))
		for _, o := range occupied {
			pids = append(pids, o.pid)
		}
		if cancelled() {
			return nil, false
		}
		starts := psStarts(pids, false, deadline)
		// A mismatch is re-proved UNCACHED before it is allowed to become a negative.
		// Inside the TTL a cached entry is the start time of whatever process last
		// held that pid, so a pid the OS recycled within the window hands back the dead
		// holder's start, disagrees with the live holder's record, and would publish
		// ABSENT for a session that is alive. Only the mismatch arm pays for the
		// re-read, and the entry is dropped first so a failed re-read leaves the pid
		// UNKNOWN rather than reinstating the value just declined.
		doubtful := make([]int, 0, len(occupied))
		for _, o := range occupied {
			if id := pidIdentity(o.pid, o.procStart, starts); id != nil && !*id {
				doubtful = append(doubtful, o.pid)
			}
		}
		if len(doubtful) > 0 {
			for _, pid := range doubtful {
				delete(starts, pid)
			}
			for pid, start := range psStarts(doubtful, true, deadline) {
				starts[pid] = start
			}
		}
		// Collapse each session id over EVERY occupied record that claims it, not
		// just the last one read. A proven-live record wins over a dead or unknown
		// one: ABSENT is the one answer that permits a resume onto a live
		// conversation, so a second file claiming the same id must never be able to
		// mask a live claimant. Reading order is not stable, so a last-record-wins
		// collapse would report the same pair differently on different runs.
		aggregate := func(records []occupiedEntry) *bool {
			sawUnknown := false
			for _, o := range records {
				id := pidIdentity(o.pid, o.procStart, starts)
				if id == nil {
					sawUnknown = true
					continue
				}
				if *id {
					live := true
					return &live
				}
			}
			if sawUnknown {
				return nil
			}
			dead := false
			return &dead
		}
		for sid, records := range occupiedBySid {
			entry := out[sid]
			entry.Alive = aggregate(records)
			out[sid] = entry
		}
	}
	// A record with no integer pid is "cannot tell", never death.
	for sid, entry := range out {
		if _, occupiedSid := occupiedBySid[sid]; occupiedSid {
			continue
		}
		if pidKnown[sid] {
			dead := false
			entry.Alive = &dead
		}
		out[sid] = entry
	}
	return out, true
}

// ReadEntries returns every registry record as (path, data), sorted by path, and
// reports whether the directory could be read at all.
//
// The list shape, alongside Read's dict — one file, one glob, one unreadable
// rule, two views. The dict collapses two files that claim one session id (right
// for a liveness verdict); this preserves that collision, which restart-worker
// needs to refuse resuming onto the wrong claimant of two.
func (r *Registry) ReadEntries() ([]Record, bool) {
	dir := r.dir()
	if !isDir(dir) {
		return nil, false
	}
	paths, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, false
	}
	sort.Strings(paths)
	out := make([]Record, 0, len(paths))
	for _, path := range paths {
		rec, ok := readJSON(path)
		if !ok {
			continue // a half-written entry is skipped, not fatal
		}
		out = append(out, Record{Path: path, Data: rec})
	}
	return out, true
}

// RecordStartEpoch returns a record's procStart as epoch seconds, and whether it
// was parseable.
//
// procStart is UTC and `ps -o lstart=` is LOCAL, so the two are never
// string-comparable. Measured 2026-10-01 on a CEST host: every sampled live entry
// differed from its own process's `ps -o lstart=` by exactly +02:00. A raw string
// compare would therefore report every LIVE session as a mismatch.
func RecordStartEpoch(procStart string) (int64, bool) {
	trimmed := strings.TrimSpace(procStart)
	if trimmed == "" {
		return 0, false
	}
	parsed, err := time.ParseInLocation(ctimeLayout, collapseSpaces(trimmed), time.UTC)
	if err != nil {
		return 0, false
	}
	return parsed.Unix(), true
}

// pidIdentity reports true or false when the holder's identity can be decided,
// and nil when it cannot.
//
// `kill(pid, 0)` asks only whether SOME process holds the pid — never whether it
// is THIS session's. The record's own procStart is the identity: compare it
// against the live holder's start time, and a mismatch is a different process
// wearing the same number. nil must never be read as death — ABSENT is the one
// answer that permits a caller to resume onto the session, so it needs evidence,
// not an absence of it.
func pidIdentity(pid int, procStart string, liveStarts map[int]int64) *bool {
	recorded, ok := RecordStartEpoch(procStart)
	if !ok {
		return nil
	}
	live, ok := liveStarts[pid]
	if !ok {
		return nil
	}
	match := recorded == live
	return &match
}

// psStarts returns {pid: start-epoch} for the pids `ps` reported. It never raises
// and never guesses.
//
// Cache-first: a pid whose start time is known and younger than the TTL is
// returned from the cache and never re-read. A pid absent from the cache is read
// with ONE `ps` call of its own — measured 2026-10-04, `ps -o pid=,lstart= -p <n>`
// costs 0.026 s at n=1 and 3.7-7.4 s at every n>=2, so batching is the most
// expensive thing this function can do.
//
// refresh bypasses the cache for every pid given; read_registry's identity pass
// needs it because a cached value is whatever process LAST held that pid, so a
// recycled pid would hand back the dead holder's start time and a mismatch is a
// NEGATIVE.
//
// A pid whose read fails is simply absent from the result, and that is
// deliberate: absent is UNKNOWN, never death.
func psStarts(pids []int, refresh bool, deadline time.Time) map[int]int64 {
	out := make(map[int]int64, len(pids))
	if len(pids) == 0 {
		return out
	}
	// The cache is one shared map, mutated in place here and written by
	// saveStartCache. Hold the mutex across the whole read-modify-write so two
	// concurrent callers cannot race on it.
	startCacheMu.Lock()
	defer startCacheMu.Unlock()
	nowSec := nowSeconds()
	unique := uniqueSorted(pids)
	cache := loadStartCache()
	learned := false
	ttl := startCacheTTL()
	budget := psBudget()
	for _, pid := range unique {
		if entry, ok := cache[pid]; ok && !refresh {
			if age := nowSec - entry.ReadAt; age >= 0 && age < ttl {
				out[pid] = entry.Start
				continue
			}
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			// The probe's OWN bound, not the per-call one. Stopping here leaves the
			// remaining pids unanswered, which pidIdentity reads as nil, i.e. UNKNOWN
			// — the safe direction. Said out loud because a silent degraded read is
			// this package's own prohibition.
			unanswered := 0
			for _, p := range unique {
				if _, ok := out[p]; !ok {
					unanswered++
				}
			}
			warnBudgetExhausted(budget, unanswered)
			break
		}
		start, ok := readPIDStart(pid, minDuration(remaining, secondsDuration(psTimeout())))
		if !ok {
			continue
		}
		cache[pid] = cacheEntry{Start: start, ReadAt: nowSec}
		out[pid] = start
		learned = true
	}
	if learned {
		// Pruned on the next write, which any newly-learned pid forces within a TTL
		// window. Pruned by "not currently servable", not by age: a FUTURE-dated
		// read_at is the one input that would otherwise let the map grow without
		// bound.
		for dead, entry := range cache {
			if age := nowSec - entry.ReadAt; !(age >= 0 && age < ttl) {
				delete(cache, dead)
			}
		}
		saveStartCache(cache)
	}
	return out
}

// readPIDStart runs one `ps -o pid=,lstart= -p <pid>` and returns the start epoch
// it reported.
//
// The timeout kills the child AND waits for it, so a `ps` is reaped rather than
// reparented to launchd still running — which is exactly how the ~134 orphans the
// per-pid form exists to remove were produced.
// psRunner runs `ps -o pid=,lstart= -p <pid>` and returns its raw stdout.
//
// It is a package-level var rather than a direct call so a test can feed captured `ps`
// output without spawning a process — the four refresh re-prove rows need a live pid whose
// start time the test controls, and there is no other seam that keeps `exec.Command` at
// ONE site (`transport-read-check.py` derives transport sites from `subprocess` calls and
// fails on a site outside its SITE_LIST, so a second `exec.Command` would break it).
//
// The signature returns RAW TEXT rather than a parsed epoch deliberately: a seam returning
// `(int64, bool)` would let a test fake an epoch but not `ps` text, leaving the parse
// untested and making a mismatching start impossible to construct.
var psRunner = func(pid int, timeout time.Duration) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ps", "-o", "pid=,lstart=", "-p", strconv.Itoa(pid))
	stdout, err := cmd.Output()
	if err != nil {
		return "", false
	}
	return string(stdout), true
}

func readPIDStart(pid int, timeout time.Duration) (int64, bool) {
	stdout, ok := psRunner(pid, timeout)
	if !ok {
		return 0, false
	}
	return parsePSStart(stdout)
}

// parsePSStart reads `ps -o pid=,lstart=` output and returns the first usable start time.
//
// Split out of readPIDStart so it can be parity-asserted against the Python's own parse
// without spawning `ps`: the fixture is captured `ps` output, which is the only input this
// function has.
//
// Two refusals carry the weight. A line whose first field is not all digits is skipped
// rather than parsed, because `ps` prints a header and an error message on some paths and
// neither is a pid. A line whose remainder is not a ctime is skipped too — and a skipped
// line is the safe direction here, because the caller reads "no answer" as UNKNOWN, while
// inventing a start time would let a caller resume onto a live session.
//
// ⚠️ **`time.Local`, not `time.UTC`.** `ps` prints in the host's zone, so this side of the
// comparison must read it the same way. The other side — a registry record's `procStart` —
// is UTC, and `RecordStartEpoch` tags it as such; the two are never string-comparable, and
// that asymmetry is the whole reason both functions exist.
func parsePSStart(stdout string) (int64, bool) {
	for _, line := range strings.Split(stdout, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if !allDigits(fields[0]) {
			continue
		}
		startStr := strings.Join(fields[1:], " ")
		parsed, parseErr := time.ParseInLocation(ctimeLayout, startStr, time.Local)
		if parseErr != nil {
			continue
		}
		return parsed.Unix(), true
	}
	return 0, false
}

// cacheEntry is one start-time cache row: the start epoch and when it was read.
type cacheEntry struct {
	Start  int64
	ReadAt float64
}

var (
	startCacheOnce sync.Once
	startCacheMu   sync.Mutex
	startCache     map[int]cacheEntry
)

// loadStartCache returns the persisted {pid: (start, read_at)} map, empty when
// absent or unreadable.
//
// Unreadable is NOT an error here, and the contrast with the registry is the
// point: this cache only shortens the path to the answer, so a missing or corrupt
// file costs latency and never correctness.
func loadStartCache() map[int]cacheEntry {
	startCacheOnce.Do(func() {
		startCache = make(map[int]cacheEntry)
		data, err := os.ReadFile(startCachePath())
		if err != nil {
			return
		}
		startCache = parseStartCache(data)
	})
	return startCache
}

// parseStartCache decodes the persisted store, skipping bad entries ONE AT A TIME.
//
// ⚠️ **Per entry, never all-or-nothing.** The obvious decode — straight into
// map[string][]json.Number — lets one malformed entry discard every good one with it,
// because encoding/json fails the whole unmarshal on the first value it cannot fit. The
// Python loader this replaces skipped per entry, and the difference is not cosmetic: a
// single stray entry would blank the cache, so every pid re-probes through `ps` on every
// call, which is the concurrent-children load spike the cache exists to prevent.
// Decoding through json.RawMessage keeps the decision per entry, as the Python did.
//
// ⚠️ **A non-finite value is REFUSED, and that is a deliberate divergence from the Python,
// which keeps it.** `read_at` is compared as `now - read_at > ttl`; with +Inf that
// difference is -Inf and with NaN it is NaN, and both compare false against any ttl, so
// such an entry never goes stale. A cached start time that never expires is exactly the
// recycled-pid-reads-LIVE failure this module exists to prevent, so keeping the Python's
// behaviour here would port a defect rather than a feature.
//
// No explicit non-finite check is needed anywhere: a literal `Infinity`/`NaN` is a Python
// json extension and not valid JSON, so Go rejects the whole document before an entry is
// reached, and an out-of-range number like `1e400` is valid JSON whose ParseFloat returns
// an ErrRange, which parseCacheNumber already refuses. A guard in this loop was tried and
// deleted — it was unreachable, and every golden row still passed without it.
func parseStartCache(data []byte) map[int]cacheEntry {
	out := make(map[int]cacheEntry)
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return out
	}
	for key, value := range raw {
		var pair []json.RawMessage
		if err := json.Unmarshal(value, &pair); err != nil || len(pair) != 2 {
			continue
		}
		pid, ok := parseCachePID(key)
		if !ok {
			continue
		}
		start, ok := parseCacheNumber(pair[0])
		if !ok {
			continue
		}
		readAt, ok := parseCacheNumber(pair[1])
		if !ok {
			continue
		}
		out[pid] = cacheEntry{Start: int64(start), ReadAt: readAt}
	}
	return out
}

// parseCachePID reads a store key as a pid. Surrounding space is trimmed because the
// Python loader's int() tolerates it, so a store written with a padded key must still
// resolve here.
func parseCachePID(key string) (int, bool) {
	pid, err := strconv.Atoi(strings.TrimSpace(key))
	if err != nil {
		return 0, false
	}
	return pid, true
}

// parseCacheNumber reads one element of a store entry as a finite float.
//
// A quoted number is accepted (`"1.5"`) because the Python loader's float()/int() accept
// it, so an entry written that way must not be dropped here.
//
// A non-finite result is refused. ⚠️ **This guard is load-bearing, and the first version of
// this slice deleted it after a falsification attempt wrongly concluded it was unreachable.**
// The attempt tested only the bare tokens (`Infinity`, `1e400`): the bare token is not valid
// JSON so the document is rejected before an entry is reached, and `1e400` overflows in
// ParseFloat and comes back with an ErrRange. Neither reaches the guard — but a **quoted**
// `"NaN"`, `"Inf"` or `"Infinity"` takes the string fallback below, where ParseFloat returns
// `(NaN, nil)` / `(+Inf, nil)` with no error at all. Such an entry makes `now - read_at`
// NaN or -Inf, which compares false against any TTL, so it never expires and a recycled pid
// reads LIVE forever — the failure this module exists to prevent. The reviewer caught it;
// the lesson is that a falsification control has to cover every input shape the code admits,
// not the one that was easiest to construct.
func parseCacheNumber(raw json.RawMessage) (float64, bool) {
	var number json.Number
	if err := json.Unmarshal(raw, &number); err != nil {
		var quoted string
		if err := json.Unmarshal(raw, &quoted); err != nil {
			return 0, false
		}
		number = json.Number(quoted)
	}
	value, err := number.Float64()
	if err != nil {
		return 0, false
	}
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, false
	}
	return value, true
}

// saveStartCache persists the cache atomically, swallowing a failed write.
//
// No lock, deliberately: os.Rename on a temp file in the same directory means no
// reader ever sees a partial write, and the entries are immutable per pid, so the
// worst a concurrent writer can do is drop an entry another process just learned.
// That costs one re-read; it cannot produce a wrong start time.
//
// The temp file is opened O_EXCL with 0600 because the name is pid-derived and
// therefore predictable: without O_EXCL a pre-created path or symlink in a
// writable parent is followed and truncated, and this file is read as an identity
// assertion.
func saveStartCache(cache map[int]cacheEntry) {
	path := startCachePath()
	tmp := path + ".tmp." + strconv.Itoa(os.Getpid())
	owned := false
	defer func() {
		if owned {
			_ = os.Remove(tmp)
		}
	}()
	if parent := filepath.Dir(path); parent != "" {
		_ = os.MkdirAll(parent, 0o700)
	}
	fd, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		// The name is predictable, so a crashed predecessor's leftovers would
		// otherwise wedge every later write permanently.
		_ = os.Remove(tmp)
		fd, err = os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	}
	if err != nil {
		return
	}
	owned = true
	payload := make(map[string][2]float64, len(cache))
	for pid, entry := range cache {
		payload[strconv.Itoa(pid)] = [2]float64{float64(entry.Start), entry.ReadAt}
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		_ = fd.Close()
		return
	}
	if _, err := fd.Write(encoded); err != nil {
		_ = fd.Close()
		return
	}
	if err := fd.Close(); err != nil {
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		return
	}
	owned = false
}

// registryDir is the registry directory: SUPERVISOR_SESSIONS_DIR, then
// SESSIONS_DIR, then ~/.claude/sessions.
func registryDir() string {
	if dir := os.Getenv("SUPERVISOR_SESSIONS_DIR"); dir != "" {
		return dir
	}
	if dir := os.Getenv("SESSIONS_DIR"); dir != "" {
		return dir
	}
	return expandHome("~/.claude/sessions")
}

// stateRoot is this service's own state root, outside `~/.claude/state` (which belongs
// to the claude-wrapper daemon) and honouring `XDG_STATE_HOME` as the Python side does,
// so the daemon and `scripts/session-identity.py` never read different files.
func stateRoot() string {
	base := os.Getenv("XDG_STATE_HOME")
	if base == "~" || strings.HasPrefix(base, "~/") {
		if home, err := sessionIdentityHomeDir(); err == nil && home != "" {
			if base == "~" {
				base = home
			} else {
				base = filepath.Join(home, base[2:])
			}
		}
	}
	if base != "" {
		return filepath.Join(base, "claude-supervisor")
	}
	home, err := sessionIdentityHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".local", "state", "claude-supervisor")
}

// sessionIdentityHomeDir resolves the user's home the way Python's `os.path.expanduser`
// does: $HOME first, then the password database (os.UserHomeDir reads only HOME on
// Unix, so with HOME unset it would fail where Python still resolves).
func sessionIdentityHomeDir() (string, error) {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return home, nil
	}
	u, err := user.Current()
	if err != nil {
		return "", err
	}
	if u.HomeDir == "" {
		return "", os.ErrNotExist
	}
	return u.HomeDir, nil
}

// startCachePath resolves the cache path per call rather than at import, so a
// test can redirect the store with one environment variable.
func startCachePath() string {
	if path := os.Getenv("SUPERVISOR_START_CACHE"); path != "" {
		return path
	}
	return filepath.Join(stateRoot(), "session-liveness-starts.json")
}

// startCacheTTL is seconds a cached start time is trusted. Bounded by the
// pid-reuse window: pids allocate at ~420/s on this host and the space is 99999
// wide, so a number cannot come round again for ~238 s; 60 s leaves ~4x margin.
func startCacheTTL() float64 { return envFloat("SUPERVISOR_START_CACHE_TTL", 60) }

// psTimeout is seconds any single `ps` may run before it is killed. A single-pid
// `ps` measured 0.026 s, so this is a backstop against a wedged process.
func psTimeout() float64 { return envFloat("SUPERVISOR_PS_TIMEOUT", 5) }

// psBudget is seconds the WHOLE probe may run. A per-call bound is not a bound on
// the call: the loop is serial, so the timeout alone leaves a worst case of
// n x 5 s for n uncached pids. The steady state is 0-3 uncached pids at 0.026 s
// each, so this is never reached on the hot path.
func psBudget() float64 { return envFloat("SUPERVISOR_PS_BUDGET", 20) }

// envFloat reads a tunable from the environment, parsed tolerantly.
//
// Tolerant because this module is imported by seven other scripts: a ValueError at
// import does not disable the probe, it disables every one of them. And float()
// accepts nan and inf, which for the timeout is not a bound at all, so a value
// that is not finite or not above minimum falls back to the default.
func envFloat(name string, def float64) float64 {
	raw, ok := os.LookupEnv(name)
	if !ok {
		return def
	}
	value, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil {
		return def
	}
	if math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 {
		return def
	}
	return value
}

// warnBudgetExhausted prints the probe-budget warning to stderr.
func warnBudgetExhausted(budget float64, unanswered int) {
	_, _ = os.Stderr.WriteString(
		"UNKNOWN — probe budget (" + strconv.FormatFloat(budget, 'f', 0, 64) +
			"s) exhausted; " + strconv.Itoa(unanswered) + " pid(s) unanswered\n")
}

// readJSON reads and decodes one registry file, reporting whether it was usable.
func readJSON(path string) (map[string]any, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var rec map[string]any
	if err := json.Unmarshal(data, &rec); err != nil {
		return nil, false
	}
	return rec, true
}

// formerNames normalises the formerNames field: each item is its own name when it
// is a mapping, else the item itself, else "".
func formerNames(value any) []string {
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if mapping, ok := item.(map[string]any); ok {
			out = append(out, asString(mapping["name"]))
			continue
		}
		out = append(out, asString(item))
	}
	return out
}

// asString returns v as a string, or "" when it is not one.
func asString(value any) string {
	if s, ok := value.(string); ok {
		return s
	}
	return ""
}

// asInt returns v as an int, and whether it was a JSON number.
func asInt(value any) (int, bool) {
	switch typed := value.(type) {
	case float64:
		return int(typed), true
	case json.Number:
		parsed, err := typed.Int64()
		if err != nil {
			return 0, false
		}
		return int(parsed), true
	}
	return 0, false
}

// isDir reports whether path is an existing directory.
func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// expandHome replaces a leading ~ with the user's home directory.
func expandHome(path string) string {
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

// uniqueSorted returns the distinct pids in ascending order.
func uniqueSorted(pids []int) []int {
	seen := make(map[int]bool, len(pids))
	out := make([]int, 0, len(pids))
	for _, pid := range pids {
		if seen[pid] {
			continue
		}
		seen[pid] = true
		out = append(out, pid)
	}
	sort.Ints(out)
	return out
}

// nowSeconds is the wall clock in seconds, the clock a cache epoch genuinely is.
func nowSeconds() float64 { return float64(time.Now().UnixNano()) / 1e9 }

// secondsDuration converts a float seconds count to a Duration.
func secondsDuration(seconds float64) time.Duration {
	return time.Duration(seconds * float64(time.Second))
}

// minDuration returns the smaller of two durations.
func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

// collapseSpaces collapses every whitespace run to one space and trims.
func collapseSpaces(value string) string {
	return strings.Join(strings.Fields(value), " ")
}

// allDigits reports whether s is non-empty and all ASCII digits.
func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for index := 0; index < len(s); index++ {
		if s[index] < '0' || s[index] > '9' {
			return false
		}
	}
	return true
}
