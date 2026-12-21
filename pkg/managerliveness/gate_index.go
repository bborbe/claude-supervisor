// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// gateDirNames is one vault directory's heartbeat filename list plus the
// directory mtime it was listed under.
type gateDirNames struct {
	modTime  time.Time
	listedAt time.Time
	names    []string
}

// GateIndex caches each gate vault directory's `.heartbeat` filename list
// across liveness invocations, keyed by the directory's mtime.
//
// ⚠️ A Runner is built per invocation, so the gate scan re-listed every vault
// directory on every tick: measured 2026-12-21 on the 300 s profile of
// v0.574.1, `gateScan` → `os.ReadDir` was 0.22 s over five ticks over 3,900
// entries of which only 255 are heartbeats (pkg/bulkdir was no cheaper — 0.23 s).
// The filename list changes only when a file is added or removed, which moves
// the directory's mtime; the per-file mtime, which is the signal the scan
// reads, is still stat'ed on every tick. A directory whose mtime is unchanged
// (and strictly older than the listing that cached it) reuses its names.
type GateIndex struct {
	mu   sync.Mutex
	dirs map[string]gateDirNames
}

// NewGateIndex creates a shared gate heartbeat-name index.
func NewGateIndex() *GateIndex {
	return &GateIndex{dirs: map[string]gateDirNames{}}
}

// heartbeatNames returns dir's `.heartbeat` names, listing it only when its
// mtime moved or the cached mtime is not strictly older than the listing.
// ok is false when dir cannot be listed.
func (g *GateIndex) heartbeatNames(dir string, dirMod time.Time) ([]string, bool) {
	if g != nil {
		g.mu.Lock()
		cached, seen := g.dirs[dir]
		if seen && cached.modTime.Equal(dirMod) && cached.modTime.Before(cached.listedAt) {
			names := cached.names
			g.mu.Unlock()
			return names, true
		}
		g.mu.Unlock()
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, false
	}
	names := make([]string, 0, len(files))
	for _, file := range files {
		name := file.Name()
		if strings.HasSuffix(name, ".heartbeat") {
			names = append(names, name)
		}
	}
	if g != nil {
		g.mu.Lock()
		if g.dirs == nil {
			g.dirs = map[string]gateDirNames{}
		}
		g.dirs[dir] = gateDirNames{modTime: dirMod, listedAt: wallNow(), names: names}
		g.mu.Unlock()
	}
	return names, true
}

// prune drops cached directories no longer under the gate root.
func (g *GateIndex) prune(live map[string]bool) {
	if g == nil {
		return
	}
	g.mu.Lock()
	for dir := range g.dirs {
		if !live[dir] {
			delete(g.dirs, dir)
		}
	}
	g.mu.Unlock()
}

// buildGateScanWith is buildGateScan reusing g's cached heartbeat filename
// lists across invocations. A nil g lists every directory as buildGateScan did.
func buildGateScanWith(g *GateIndex, dir string) *gateScan {
	scan := &gateScan{newestByBase: map[string]float64{}}
	vaults, err := os.ReadDir(dir)
	if err != nil {
		scan.failed = true
		return scan
	}
	live := make(map[string]bool, len(vaults))
	for _, vault := range vaults {
		sub := filepath.Join(dir, vault.Name())
		info, statErr := os.Stat(sub)
		if statErr != nil || !info.IsDir() {
			continue
		}
		live[sub] = true
		if !indexGateDirWith(g, sub, info.ModTime(), scan) {
			scan.failed = true
			return scan
		}
	}
	g.prune(live)
	return scan
}

// indexGateDirWith records every heartbeat in one vault directory from the
// cached filename list (or a fresh listing) and reports whether the directory
// could be listed.
func indexGateDirWith(g *GateIndex, dir string, dirMod time.Time, scan *gateScan) bool {
	names, ok := g.heartbeatNames(dir, dirMod)
	if !ok {
		return false
	}
	for _, name := range names {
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
