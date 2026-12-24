// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// inFlightCache memoises the filesystem facts one pass reads for
// SessionInFlight and EnrichLiveness.
//
// A task is tracked by more than one subject (its goal and its topic), so the
// same session id is checked once per subject: SessionInFlight was 0.17 s of a
// 300 s v0.588.0 profile and HeartbeatLive 0.06 s, mostly repeated os.Stat and
// os.ReadFile calls for the same ids. The cache keeps the raw facts — a marker's
// state and timestamp, a transcript's newest mtime, a heartbeat's mtime — and
// evaluates each age threshold against the caller's now, so a cached fact ages
// exactly as an uncached one would. It is one pass's cache and is not safe for
// concurrent use.
type inFlightCache struct {
	markers     map[string]markerFact
	transcripts map[string]transcriptFact
	heartbeats  map[string]heartbeatFact
}

func newInFlightCache() *inFlightCache {
	return &inFlightCache{
		markers:     map[string]markerFact{},
		transcripts: map[string]transcriptFact{},
		heartbeats:  map[string]heartbeatFact{},
	}
}

// marker returns the session's tool marker fact, reading the file once per pass.
func (c *inFlightCache) marker(cfg Config, sid string) markerFact {
	if fact, ok := c.markers[sid]; ok {
		return fact
	}
	fact := readMarkerFact(filepath.Join(cfg.ToolMarkerDir, sid+".tool.json"))
	c.markers[sid] = fact
	return fact
}

// transcript returns the session's newest transcript mtime, statting its
// candidate paths once per pass.
func (c *inFlightCache) transcript(cfg Config, sid string) transcriptFact {
	if fact, ok := c.transcripts[sid]; ok {
		return fact
	}
	fact := readTranscriptFact(cfg, sid)
	c.transcripts[sid] = fact
	return fact
}

// heartbeat returns the session's heartbeat file mtime, statting it once per pass.
func (c *inFlightCache) heartbeat(cfg Config, sid string) heartbeatFact {
	if fact, ok := c.heartbeats[sid]; ok {
		return fact
	}
	fact := readHeartbeatFact(cfg.HeartbeatDir, sid)
	c.heartbeats[sid] = fact
	return fact
}

// markerFact is one `<sid>.tool.json` marker's state and timestamp.
type markerFact struct {
	open bool
	ts   float64
}

func readMarkerFact(path string) markerFact {
	raw, err := os.ReadFile(path)
	if err != nil {
		return markerFact{}
	}
	var marker struct {
		State string  `json:"state"`
		TS    float64 `json:"ts"`
	}
	if err := json.Unmarshal(raw, &marker); err != nil {
		return markerFact{}
	}
	return markerFact{open: marker.State == "open", ts: marker.TS}
}

// inFlight reports whether the marker is open and younger than the stuck cap.
func (f markerFact) inFlight(now time.Time) bool {
	if !f.open {
		return false
	}
	age := now.Sub(time.Unix(int64(f.ts), 0))
	return age < stuckMarkerSeconds*time.Second
}

// transcriptFact is the newest mtime across a session's transcript candidates.
type transcriptFact struct {
	modTime time.Time
	found   bool
}

func readTranscriptFact(cfg Config, sid string) transcriptFact {
	projectsDir := cfg.TranscriptDir
	candidates := []string{filepath.Join(projectsDir, sid+".jsonl")}
	if cfg.transcripts != nil {
		candidates = append(candidates, cfg.transcripts[sid]...)
	} else if nested, err := filepath.Glob(filepath.Join(projectsDir, "*", sid+".jsonl")); err == nil {
		candidates = append(candidates, nested...)
	}
	fact := transcriptFact{}
	for _, path := range candidates {
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		if !fact.found || info.ModTime().After(fact.modTime) {
			fact.modTime, fact.found = info.ModTime(), true
		}
	}
	return fact
}

// inFlight reports whether the newest transcript is inside the live window.
func (f transcriptFact) inFlight(now time.Time) bool {
	if !f.found {
		return false
	}
	return now.Sub(f.modTime) < liveWindow*time.Second
}

// heartbeatFact is one heartbeat file's mtime and whether the path was readable.
type heartbeatFact struct {
	modTime  time.Time
	found    bool
	readable bool
}

func readHeartbeatFact(dir, sid string) heartbeatFact {
	info, err := os.Stat(filepath.Join(dir, sid+".json"))
	if err != nil {
		return heartbeatFact{readable: os.IsNotExist(err)}
	}
	return heartbeatFact{modTime: info.ModTime(), found: true, readable: true}
}

// live reports whether the heartbeat is inside the TTL, and whether the file
// could be read (a missing file is readable and not live).
func (f heartbeatFact) live(now time.Time) (bool, bool) {
	if !f.found {
		return false, f.readable
	}
	return now.Sub(f.modTime) < heartbeatTTLSeconds*time.Second, true
}
