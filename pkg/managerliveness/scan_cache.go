// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness

import (
	"os"
	"path/filepath"
	"strings"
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
	// mtimeByBase is `<sid>.jsonl` -> the newest mtime across every non-dot
	// project directory. The glob matched one `*` per directory, so a transcript
	// present in two directories resolved to the newest — which is what the
	// per-subject scan kept.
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
		r.transcripts = buildTranscriptScan(r.Config.ProjectsDir)
	})
	return r.transcripts
}

func buildTranscriptScan(dir string) *transcriptScan {
	scan := &transcriptScan{
		mtimeByBase: map[string]float64{},
		unreadable:  map[string]bool{},
	}
	for _, sub := range projectDirs(dir) {
		indexTranscriptDir(sub, scan)
	}
	return scan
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

// indexTranscriptDir records every transcript in one project directory, keeping
// the newest mtime per base name.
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
		modified, readable := mtime(filepath.Join(dir, name))
		if !readable {
			scan.unreadable[name] = true
			continue
		}
		if newest, seen := scan.mtimeByBase[name]; !seen || modified > newest {
			scan.mtimeByBase[name] = modified
		}
	}
}

// transcriptAge is the WORK SIGNAL read against the per-invocation index.
func (r *Runner) transcriptAge(sid string, now float64) (int, bool) {
	scan := r.transcriptScan()
	base := sid + ".jsonl"
	if scan.unreadable[base] {
		return 0, false
	}
	modified, found := scan.mtimeByBase[base]
	if !found {
		return 0, false
	}
	return int(now - modified), true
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
		r.gates = buildGateScan(r.Config.GateLoopStateDir)
	})
	return r.gates
}

func buildGateScan(dir string) *gateScan {
	scan := &gateScan{newestByBase: map[string]float64{}}
	vaults, err := os.ReadDir(dir)
	if err != nil {
		scan.failed = true
		return scan
	}
	for _, vault := range vaults {
		sub := filepath.Join(dir, vault.Name())
		info, statErr := os.Stat(sub)
		if statErr != nil || !info.IsDir() {
			continue
		}
		if !indexGateDir(sub, scan) {
			scan.failed = true
			return scan
		}
	}
	return scan
}

// indexGateDir records every heartbeat in one vault directory and reports
// whether the directory could be listed.
func indexGateDir(dir string, scan *gateScan) bool {
	files, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, file := range files {
		name := file.Name()
		if !strings.HasSuffix(name, ".heartbeat") {
			continue
		}
		modified, readable := mtime(filepath.Join(dir, name))
		if !readable {
			continue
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
