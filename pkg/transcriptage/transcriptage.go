// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package transcriptage is the transcript-age reader: seconds since a session's
// transcript was last written.
//
// Ported from `scripts/who-needs-me.py`'s `session_transcript_age()`,
// `_transcript_age_read()`, `_transcript_index()`, `_indexed_age_read()`,
// `_resolve_session_id()` and `ages_row()`.
//
// This is the SECOND signal of the liveness rule. Unlike fleet-sessions'
// `last_message_ts()`, which prefers the last transcript line's embedded timestamp,
// this reads the transcript file's own mtime — so `touch` moves this reading and not
// that one. The two answer different questions on purpose.
//
// ⚠️ An absent transcript returns `inf` so it reads as stale, which is the honest
// answer: nothing has been written for a session with no transcript.
//
// ⚠️ An absent transcript (`inf`) and a FAILED read (`unknown`) are different facts
// and only one of them is a reading. A glob or stat that raised means the read did
// not happen, and reporting that as `quiet` is an unreadable source rendered as a
// verdict.
package transcriptage

import (
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/fleetsessions"
)

// StallSeconds is the age past which a transcript reads as stalled rather than active.
const StallSeconds = 30 * 60

// sessionIDRe matches an id fragment: 1-36 characters of hex and hyphens.
var sessionIDRe = regexp.MustCompile(`^[0-9a-fA-F-]{1,35}$`)

// fullSessionIDRe matches a complete session id.
var fullSessionIDRe = regexp.MustCompile(`^[0-9a-fA-F-]{36}$`)

// Config are the reader's inputs.
type Config struct {
	// ProjectsDir is the transcript root; default PROJECTS_DIR, then
	// `~/.claude/projects`.
	ProjectsDir string
	// Now supplies the clock; the zero value means time.Now.
	Now func() time.Time
}

// ageReading is one memoised answer: the age and whether the read failed.
type ageReading struct {
	age    float64
	failed bool
}

// Reader answers transcript ages, memoising both the directory listing and each id's
// age.
//
// ⚠️ The listing is memoised because the glob path lists every project directory per
// id: measured 2026-12-07, `quiet_session_ids()` asked for 4,549 ids across 111
// project dirs — ~500 k lstat calls, the largest syscall cost of a fleet-board render.
// One listing answers every id. The mtime itself is still read fresh per id.
type Reader struct {
	cfg     Config
	dir     string
	now     func() time.Time
	index   map[string][]string
	indexed bool
	ages    map[string]ageReading
}

// New builds a reader.
func New(cfg Config) *Reader {
	dir := cfg.ProjectsDir
	if dir == "" {
		if env := os.Getenv("PROJECTS_DIR"); env != "" {
			dir = expandHome(env)
		} else {
			dir = defaultProjectsDir()
		}
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &Reader{cfg: cfg, dir: dir, now: now, ages: map[string]ageReading{}}
}

// Age returns seconds since the session's transcript was last written, and whether
// the read failed.
//
// A failed read is memoised as `inf`, exactly as the Python's `session_transcript_age`
// does: every existing caller keeps the `inf`-for-both contract, and only the ages row
// distinguishes the two.
//
// ⚠️ The FAILED flag is memoised with the age, not recomputed. Memoising the age alone
// made the second call answer `(inf, false)` for a read the first call had reported as
// failed — the same id answering "absent" and "unreadable" depending on call order,
// which is the collapsed distinction this package exists to keep.
func (r *Reader) Age(sessionID string) (float64, bool) {
	if cached, ok := r.ages[sessionID]; ok {
		return cached.age, cached.failed
	}
	age, failed := r.indexedAgeRead(sessionID)
	if failed {
		age = posInf()
	}
	r.ages[sessionID] = ageReading{age: age, failed: failed}
	return age, failed
}

// TranscriptPath returns the newest transcript file for a session id.
//
// The board's closer readers need the FILE, not its age: `📌 Task:` and `👤 You:`
// are read from the current turn's tail. The join must be the same one Age uses, or
// the two readers can disagree about which file is the session's.
func (r *Reader) TranscriptPath(sid string) (string, bool) {
	var paths []string
	if index := r.transcriptIndex(); index != nil {
		paths = index[sid]
	} else {
		globbed, err := filepath.Glob(filepath.Join(r.dir, "*", sid+".jsonl"))
		if err != nil {
			return "", false
		}
		paths = globbed
	}
	best := ""
	var newest time.Time
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		if best == "" || info.ModTime().After(newest) {
			best, newest = path, info.ModTime()
		}
	}
	return best, best != ""
}

// FreshIDs returns the session ids whose transcript was written within window.
//
// This is the independently-derived half of the board's coverage assertion, ported
// from `scripts/fleet-board.py`'s `transcript_fresh_ids()`. It reads the transcript
// tree and never the registry, because a control that re-reads the source it is
// checking proves nothing. A walk that fails returns an empty set: "no fresh id" is
// the only answer that cannot make a dropped row look checked.
func (r *Reader) FreshIDs(window time.Duration) map[string]bool {
	out := map[string]bool{}
	projects, err := os.ReadDir(r.dir)
	if err != nil {
		return out
	}
	cutoff := r.now().Add(-window)
	for _, project := range projects {
		if !project.IsDir() {
			continue
		}
		entries, err := os.ReadDir(filepath.Join(r.dir, project.Name()))
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if !strings.HasSuffix(name, ".jsonl") {
				continue
			}
			info, err := entry.Info()
			if err != nil {
				continue
			}
			if info.ModTime().After(cutoff) {
				out[strings.TrimSuffix(name, ".jsonl")] = true
			}
		}
	}
	return out
}

// AgesRow is one `--ages` row.
type AgesRow struct {
	// SessionID is the id's first eight characters.
	SessionID string
	// Seconds is the age as rendered ("?" when unreadable, "inf" when absent).
	Seconds string
	// Human is the human age ("?" when unreadable, "no transcript" when absent).
	Human string
	// Verdict is quiet, active, ambiguous or unknown.
	Verdict string
}

// AgesRow resolves sid and reports its age verdict.
//
// ⚠️ The two failure shapes — an unresolvable id and a failed transcript read — must
// both be asserted as NOT quiet: an unresolvable id read as quiet would render a live
// session as stalled, the very defect this flag exists to remove.
func (r *Reader) AgesRow(sid string) AgesRow {
	full, ambiguous := r.ResolveSessionID(sid)
	short := firstEight(sid)
	if ambiguous {
		return AgesRow{SessionID: short, Seconds: "?", Human: "?", Verdict: "ambiguous"}
	}
	age, failed := r.ageRead(full)
	if failed {
		return AgesRow{SessionID: short, Seconds: "?", Human: "?", Verdict: "unknown"}
	}
	if isFinite(age) {
		verdict := "active"
		if age >= StallSeconds {
			verdict = "quiet"
		}
		return AgesRow{
			SessionID: short,
			Seconds:   strconv.Itoa(int(age)),
			Human:     fleetsessions.HumanAge(age),
			Verdict:   verdict,
		}
	}
	// ⚠️ An absent transcript is `quiet`, not `active`. The reference computes its
	// verdict from the age, and `+Inf >= StallSeconds` holds — so nothing written for a
	// session is the stale direction, which is the whole reason the absent case returns
	// `inf` rather than a failure. Rendering it `active` here inverted that.
	return AgesRow{SessionID: short, Seconds: "inf", Human: "no transcript", Verdict: "quiet"}
}

// ResolveSessionID returns the full session id, and whether a prefix matched more than
// one transcript.
//
// ⚠️ A prefix matching more than one transcript is reported rather than guessed: two
// sessions sharing a prefix would otherwise lend one session's age to the other. An
// argument that is not an id fragment at all is reported too — globbing it would treat
// `*`, `?` and `[` as metacharacters and `/` as a path step, so the read would silently
// widen past the projects dir.
func (r *Reader) ResolveSessionID(sid string) (string, bool) {
	if len(sid) >= 36 {
		if !fullSessionIDRe.MatchString(sid) {
			return sid, true
		}
		return sid, false
	}
	if !sessionIDRe.MatchString(sid) {
		return sid, true
	}
	hits := map[string]bool{}
	paths, err := filepath.Glob(filepath.Join(r.dir, "*", sid+"*.jsonl"))
	if err == nil {
		for _, path := range paths {
			hits[strings.TrimSuffix(filepath.Base(path), ".jsonl")] = true
		}
	}
	if len(hits) == 1 {
		for hit := range hits {
			return hit, false
		}
	}
	return sid, len(hits) > 1
}

// ageRead returns `(age, failed)` — `age` is +Inf when the transcript is absent, and
// the failed flag says the read did not happen.
func (r *Reader) ageRead(sid string) (float64, bool) {
	paths, err := filepath.Glob(filepath.Join(r.dir, "*", sid+".jsonl"))
	if err != nil {
		return 0, true
	}
	if len(paths) == 0 {
		return posInf(), false
	}
	return r.newestAge(paths)
}

// indexedAgeRead is ageRead answered from the cached listing, falling back to the glob
// path when the listing failed.
func (r *Reader) indexedAgeRead(sid string) (float64, bool) {
	index := r.transcriptIndex()
	if index == nil {
		return r.ageRead(sid)
	}
	hits := index[sid]
	if len(hits) == 0 {
		return posInf(), false
	}
	return r.newestAge(hits)
}

// newestAge is now minus the newest of the given files' mtimes.
func (r *Reader) newestAge(paths []string) (float64, bool) {
	var newest time.Time
	found := false
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			return 0, true
		}
		if !found || info.ModTime().After(newest) {
			newest = info.ModTime()
			found = true
		}
	}
	if !found {
		return posInf(), false
	}
	return r.now().Sub(newest).Seconds(), false
}

// transcriptIndex returns session id → transcript paths over the projects dir, listed
// once. A nil map means the listing failed.
func (r *Reader) transcriptIndex() map[string][]string {
	if r.indexed {
		return r.index
	}
	r.indexed = true
	entries, err := os.ReadDir(r.dir)
	if err != nil {
		r.index = nil
		return nil
	}
	index := map[string][]string{}
	for _, project := range entries {
		// `glob`'s `*` skips dot-names on both levels; match it exactly.
		if strings.HasPrefix(project.Name(), ".") || !project.IsDir() {
			continue
		}
		projectDir := filepath.Join(r.dir, project.Name())
		files, err := os.ReadDir(projectDir)
		if err != nil {
			r.index = nil
			return nil
		}
		for _, file := range files {
			name := file.Name()
			if !strings.HasSuffix(name, ".jsonl") || strings.HasPrefix(name, ".") {
				continue
			}
			sid := strings.TrimSuffix(name, ".jsonl")
			index[sid] = append(index[sid], filepath.Join(projectDir, name))
		}
	}
	r.index = index
	return index
}

// posInf is the age of a session with no transcript.
func posInf() float64 {
	return math.Inf(1)
}

// isFinite reports whether value is neither infinite nor NaN.
func isFinite(value float64) bool {
	return !math.IsInf(value, 0) && !math.IsNaN(value)
}

// firstEight is an id's first eight characters.
func firstEight(sid string) string {
	if len(sid) <= 8 {
		return sid
	}
	return sid[:8]
}

// defaultProjectsDir is the transcript root.
func defaultProjectsDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "~/.claude/projects"
	}
	return filepath.Join(home, ".claude", "projects")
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
