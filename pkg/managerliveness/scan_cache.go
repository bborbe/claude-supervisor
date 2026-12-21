// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/bulkdir"
)

// transcriptScan is one invocation's index of the session transcripts the WORK
// SIGNAL reads.
//
// ⚠️ Built once per Runner, never once per subject. `workAge` runs for EVERY
// subject `check` classifies, and its `filepath.Glob(ProjectsDir/*/<sid>.jsonl)`
// walked every project directory for each of them. Measured 2026-12-12 on a host
// with 201 cadence records and 84 project directories: that glob was 1.94 s of a
// 3.31 s two-tick sample — the largest single step in the tick. The index reads
// each directory once and answers every subject by map lookup, so the verdict
// set is unchanged and only the redundant walking goes away.
type transcriptScan struct {
	// mu guards the maps below: the mtime and unreadable caches are filled on
	// first ask (transcriptAge), which can run from a second goroutine once any
	// caller classifies concurrently.
	mu sync.Mutex
	// pathsByBase is `<sid>.jsonl` -> the paths of every copy across the non-dot
	// project directories. Built from the directory listings alone (ReadDir, no
	// per-file stat), so a tick never stats a transcript no subject asks for.
	//
	// ⚠️ The previous index stat'ed EVERY transcript in every project directory
	// when it was built: measured 2026-12-20 on a host with 55 project directories
	// and 4,835 transcripts, `indexTranscriptDir`→`mtime`→`os.Stat` was 0.84 s of
	// a 1.19 s ManagerLivenessJob.Run in a 120 s sample (two ticks). Only the
	// ~213 subjects' own transcripts are ever asked for, so the stat moved to
	// lookup time.
	pathsByBase map[string][]string
	// mtimeByBase is `<sid>.jsonl` -> the newest mtime across every path in
	// pathsByBase, resolved on first ask. The glob matched one `*` per directory,
	// so a transcript present in two directories resolved to the newest — which is
	// what the per-subject scan kept.
	mtimeByBase map[string]float64
	// unreadable holds a base whose file exists but cannot be stat'ed. workAge
	// answers `cannot tell` for it rather than reporting an age.
	unreadable map[string]bool
}

// transcriptScan returns the invocation's index, building it on first use.
//
// ⚠️ `sync.Once` rather than a plain nil check: the scan is read from the check
// loop, and a bare nil check would be a data race the moment any caller
// classified from a second goroutine. After the first call it is one atomic
// load.
func (r *Runner) transcriptScan() *transcriptScan {
	r.transcriptsOnce.Do(func() {
		if r.TranscriptIndex != nil {
			r.transcripts = r.TranscriptIndex.scan(r.Config.ProjectsDir)
			return
		}
		r.transcripts = buildTranscriptScan(r.Config.ProjectsDir)
	})
	return r.transcripts
}

func buildTranscriptScan(dir string) *transcriptScan {
	pathsByBase, _, _ := buildTranscriptListing(dir)
	return &transcriptScan{
		pathsByBase: pathsByBase,
		mtimeByBase: map[string]float64{},
		unreadable:  map[string]bool{},
	}
}

// TranscriptIndex is the transcript name index shared across liveness ticks.
//
// ⚠️ A Runner is built per invocation (pkg/manager_liveness_inproc.go), so the
// per-invocation transcriptScan is rebuilt every tick. Measured 2026-12-20 on a
// 240 s profile: `buildTranscriptScan` → `os.ReadDir` was 0.37 s over four ticks
// (55 project directories, 4,835 entries, ≈98 ms per tick) — the largest part
// left in ManagerLivenessJob.Run after the per-transcript stat moved to lookup
// time. The daemon passes one TranscriptIndex to every Runner it builds; a tick
// reuses the listing while the projects root and every project directory's mtime
// are unchanged, and re-lists only when one of them changed (a transcript added
// or removed). A transcript's own mtime is still stat'ed lazily by transcriptAge,
// so an appended transcript is seen on the tick that asks about it.
type TranscriptIndex struct {
	mu sync.Mutex
	// dir is the projects root the cached listing was built from.
	dir string
	// rootMtime and dirMtimes are the projects root's and each project
	// directory's mtime at the last listing. Any change triggers a rebuild.
	rootMtime   time.Time
	dirMtimes   map[string]time.Time
	pathsByBase map[string][]string
	// scannedAt is when the cached listing was started. A directory whose
	// recorded mtime is not strictly older than it may have changed inside the
	// filesystem's timestamp granularity while the listing ran, so the next scan
	// re-lists instead of trusting the unchanged value.
	scannedAt time.Time
}

// NewTranscriptIndex creates a shared transcript name index.
func NewTranscriptIndex() *TranscriptIndex {
	return &TranscriptIndex{}
}

// scan returns one invocation's scan view over the shared index, rebuilding the
// listing only when the projects root or any project directory changed since
// the previous listing.
func (c *TranscriptIndex) scan(dir string) *transcriptScan {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stale(dir) {
		c.scannedAt = time.Now()
		c.pathsByBase, c.dirMtimes, c.rootMtime = buildTranscriptListing(dir)
		c.dir = dir
	}
	return &transcriptScan{
		pathsByBase: c.pathsByBase,
		mtimeByBase: map[string]float64{},
		unreadable:  map[string]bool{},
	}
}

// stale reports whether the cached listing no longer matches the disk: a
// different root, an unreadable root, any project directory whose mtime moved (a
// transcript added or removed), or a recorded mtime that is not strictly older
// than the scan — a change in the same timestamp tick as the listing, which a
// coarse-grained filesystem cannot distinguish from no change.
func (c *TranscriptIndex) stale(dir string) bool {
	if c.pathsByBase == nil || c.dir != dir {
		return true
	}
	info, err := os.Stat(dir)
	if err != nil || !info.ModTime().Equal(c.rootMtime) || !info.ModTime().Before(c.scannedAt) {
		return true
	}
	for sub, modified := range c.dirMtimes {
		subInfo, statErr := os.Stat(sub)
		if statErr != nil || !subInfo.ModTime().Equal(modified) || !modified.Before(c.scannedAt) {
			return true
		}
	}
	return false
}

// buildTranscriptListing lists every project directory once and returns the
// paths-by-base index plus the mtimes it was built from.
//
// Each directory's mtime is read BEFORE it is listed: a transcript added while
// the listing is in progress moves the directory's mtime past the recorded value,
// so the next scan sees the difference and rebuilds instead of absorbing the add
// into a snapshot whose recorded mtime already covers it.
func buildTranscriptListing(
	dir string,
) (map[string][]string, map[string]time.Time, time.Time) {
	pathsByBase := map[string][]string{}
	dirMtimes := map[string]time.Time{}
	rootMtime := time.Time{}
	if info, err := os.Stat(dir); err == nil {
		rootMtime = info.ModTime()
	}
	for _, sub := range projectDirs(dir) {
		subMtime := time.Time{}
		if info, err := os.Stat(sub); err == nil {
			subMtime = info.ModTime()
		}
		indexTranscriptDir(sub, &transcriptScan{pathsByBase: pathsByBase})
		dirMtimes[sub] = subMtime
	}
	return pathsByBase, dirMtimes, rootMtime
}

// projectDirs lists the project directories under dir.
//
// ⚠️ An unreadable root yields no directories, which is `cannot tell` for every
// subject — exactly what the per-subject glob answered on its error path.
func projectDirs(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	dirs := make([]string, 0, len(entries))
	for _, entry := range entries {
		// Python's glob `*` never matches a dot-directory.
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		sub := filepath.Join(dir, entry.Name())
		if info, statErr := os.Stat(sub); statErr == nil && info.IsDir() {
			dirs = append(dirs, sub)
		}
	}
	return dirs
}

// indexTranscriptDir records every transcript's path in one project directory.
//
// No file is stat'ed here: the mtime is resolved by transcriptAge for the base
// name a subject asks for, so the listing stays O(entries) ReadDir calls.
func indexTranscriptDir(dir string, scan *transcriptScan) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, file := range files {
		name := file.Name()
		if !strings.HasSuffix(name, ".jsonl") {
			continue
		}
		scan.pathsByBase[name] = append(scan.pathsByBase[name], filepath.Join(dir, name))
	}
}

// transcriptAge is the WORK SIGNAL read against the per-invocation index.
//
// The transcript's mtime is stat'ed on first ask and cached for the rest of the
// invocation: a base with no path in the index was never seen, and any copy that
// cannot be stat'ed answers `cannot tell` — both as the eager index did.
func (r *Runner) transcriptAge(sid string, now float64) (int, bool) {
	scan := r.transcriptScan()
	scan.mu.Lock()
	defer scan.mu.Unlock()
	base := sid + ".jsonl"
	if scan.unreadable[base] {
		return 0, false
	}
	if modified, found := scan.mtimeByBase[base]; found {
		return int(now - modified), true
	}
	paths := scan.pathsByBase[base]
	if len(paths) == 0 {
		return 0, false
	}
	var newest float64
	for _, path := range paths {
		modified, readable := mtime(path)
		if !readable {
			scan.unreadable[base] = true
			return 0, false
		}
		if modified > newest {
			newest = modified
		}
	}
	scan.mtimeByBase[base] = newest
	return int(now - newest), true
}

// gateScan is one invocation's index of the detached gate's per-subject
// heartbeats.
//
// ⚠️ `gateWatched` re-read the whole gate tree for every `goal--` subject it
// classified — a root ReadDir, a Stat and a ReadDir per vault directory, and a
// Stat per heartbeat. Measured 2026-12-12: 1.01 s of the same 3.31 s two-tick
// sample, second only to the transcript glob above. One pass answers every
// subject, with the verdict unchanged.
type gateScan struct {
	// failed is set when the root or any vault directory could not be listed.
	// The scan this replaces aborted on that error, so every subject then read
	// `cannot tell`; the index keeps that rather than answering from a partial
	// tree.
	failed bool
	// newestByBase is `<subject>.heartbeat` -> the newest mtime across every
	// vault directory. The match is by bare filename across every vault, which
	// is the documented (bounded) behaviour of the scan this replaces.
	newestByBase map[string]float64
	// newest is the newest heartbeat across ALL subjects, for loopAlive.
	newest     float64
	haveNewest bool
}

// gateScan returns the invocation's index, building it on first use.
func (r *Runner) gateScan() *gateScan {
	r.gatesOnce.Do(func() {
		if r.runCtx == nil {
			// No Run context (a direct helper call in a test): no gate reading.
			r.gates = &gateScan{newestByBase: map[string]float64{}, failed: true}
			return
		}
		r.gates = buildGateScan(r.runCtx, r.Config.GateLoopStateDir)
	})
	return r.gates
}

// buildGateScan indexes the gate's heartbeats with one bulk listing per vault
// directory (pkg/bulkdir, getattrlistbulk) instead of one stat per heartbeat:
// measured 2026-12-21 on the 240 s profile of v0.571.3, the per-heartbeat stat
// was 0.11 s of the 0.63 s ManagerLivenessJob.Run over four ticks.
func buildGateScan(ctx context.Context, dir string) *gateScan {
	scan := &gateScan{newestByBase: map[string]float64{}}
	vaults, err := bulkdir.ScanDir(ctx, dir)
	if err != nil {
		scan.failed = true
		return scan
	}
	if len(vaults) == 0 && dirUnreadable(dir) {
		scan.failed = true
		return scan
	}
	for _, vault := range vaults {
		sub := filepath.Join(dir, vault.Name)
		if !vault.IsDir {
			// A symlinked vault directory is still a directory to os.Stat, as it
			// was to the per-entry walk this replaces.
			if info, statErr := os.Stat(sub); statErr != nil || !info.IsDir() {
				continue
			}
		}
		if !indexGateDir(ctx, sub, scan) {
			scan.failed = true
			return scan
		}
	}
	return scan
}

// indexGateDir records every heartbeat in one vault directory and reports
// whether the directory could be listed.
func indexGateDir(ctx context.Context, dir string, scan *gateScan) bool {
	files, err := bulkdir.ScanDir(ctx, dir)
	if err != nil {
		return false
	}
	if len(files) == 0 && dirUnreadable(dir) {
		return false
	}
	for _, file := range files {
		name := file.Name
		if file.IsDir || !strings.HasSuffix(name, ".heartbeat") {
			continue
		}
		modified := epochOf(file.ModTime)
		if !file.IsRegular {
			// A symlinked heartbeat: the direct stat follows the link, as the
			// per-entry walk this replaces did.
			var readable bool
			modified, readable = mtime(filepath.Join(dir, name))
			if !readable {
				continue
			}
		}
		if !scan.haveNewest || modified > scan.newest {
			scan.newest, scan.haveNewest = modified, true
		}
		if newest, seen := scan.newestByBase[name]; !seen || modified > newest {
			scan.newestByBase[name] = modified
		}
	}
	return true
}
