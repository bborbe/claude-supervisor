// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg"
)

const (
	// TokenWindowMin is the gauge's fixed span: two reads of it must be
	// comparable and the dashboard query needs no matching parameter.
	TokenWindowMin = 15
	// tokenTailBytes bounds one transcript read. A window is minutes long and a
	// transcript is append-only, so the newest tail always covers it.
	tokenTailBytes = 4_000_000
)

// tokenStampLayout is the 19-character UTC prefix of a transcript timestamp.
const tokenStampLayout = "2006-01-02T15:04:05"

// transcriptNewline and assistantMarker are the two needles the tail scan looks
// for. Package-level so the scan allocates neither per line.
var (
	transcriptNewline = []byte("\n")
	assistantMarker   = []byte(`"assistant"`)
)

// tokenRecord is the slice of one transcript record the token count reads.
type tokenRecord struct {
	Type      string `json:"type"`
	Timestamp string `json:"timestamp"`
	Message   struct {
		Usage struct {
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	} `json:"message"`
}

// TokenCounter sums per-session output tokens over the window.
//
// ⚠️ The receiver is a POINTER because the counter carries state across ticks:
// the per-directory listing index and the per-transcript decode cache. Both
// exist because the previous form — one `filepath.Glob` per session id plus a
// fresh 4 MB read and `string(tail)` copy per transcript, every 60 s — measured
// 11.8 MB/s of the daemon's 110 MB/s allocation rate on 2026-12-11.
type TokenCounter struct {
	ProjectsDir string
	Now         libtime.CurrentDateTimeGetter
	Window      time.Duration // defaults to TokenWindowMin minutes
	// Lister reads the transcript tree. nil means the filesystem; a test
	// supplies its own so a directory read can be counted or held open.
	Lister pkg.TranscriptLister

	mu          sync.Mutex
	transcripts *transcriptIndex
	decoded     *tokenCache
}

// Counts returns one entry per session id that has a readable transcript.
// A session with no transcript, or with one untouched since the window
// opened, is simply absent from the map.
//
// A cancelled read is a partial count, not a failure: the map built so far is
// returned, so a bound on the token phase costs freshness rather than the whole
// push.
func (t *TokenCounter) Counts(ctx context.Context, sessionIDs []string) map[string]int {
	counts := make(map[string]int, len(sessionIDs))
	now := t.now()
	cutoff := now.Add(-t.window())
	cutoffISO := cutoff.UTC().Format(tokenStampLayout)
	index := t.index()
	// One directory listing per tick, shared by every session id, instead of
	// one whole-tree glob per id.
	index.refresh(ctx, t.projectsDir())
	touched := make(map[string]struct{}, len(sessionIDs))
	var scratch []byte
	for _, sessionID := range sessionIDs {
		if ctx.Err() != nil {
			break
		}
		if sessionID == "" {
			continue
		}
		hit, ok := index.newest(sessionID)
		if !ok {
			continue
		}
		// A transcript untouched since the window opened cannot hold a message
		// inside it, so skip the decode.
		if hit.modTime.Before(cutoff) {
			continue
		}
		value, read, buf := t.count(hit, cutoffISO, scratch)
		scratch = buf
		if !read {
			continue
		}
		counts[sessionID] = value
		touched[hit.path] = struct{}{}
	}
	t.decodedCache().prune(touched)
	return counts
}

// count returns the window's output tokens for one transcript. A cache hit
// costs no file read at all; a miss reads the tail once and keeps the decoded
// per-stamp sums for the next tick.
//
// The returned buffer is the scratch the read may have grown, so one tick reuses
// a single allocation across every transcript it reads.
func (t *TokenCounter) count(hit transcriptHit, cutoffISO string, scratch []byte) (int, bool, []byte) {
	cache := t.decodedCache()
	if byStamp, ok := cache.get(hit); ok {
		return sumStamps(byStamp, cutoffISO), true, scratch
	}
	byStamp, buf, ok := readStamps(hit, scratch)
	if !ok {
		return 0, false, buf
	}
	cache.put(hit, byStamp)
	return sumStamps(byStamp, cutoffISO), true, buf
}

// index is the lazily built directory-listing index.
func (t *TokenCounter) index() *transcriptIndex {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.transcripts == nil {
		t.transcripts = newTranscriptIndex(t.Lister)
	}
	return t.transcripts
}

// decodedCache is the lazily built per-transcript decode cache.
func (t *TokenCounter) decodedCache() *tokenCache {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.decoded == nil {
		t.decoded = newTokenCache()
	}
	return t.decoded
}

// now reads the injected clock, defaulting to the real one.
func (t *TokenCounter) now() time.Time {
	getter := t.Now
	if getter == nil {
		getter = libtime.NewCurrentDateTime()
	}
	return getter.Now().Time()
}

// window is the counting span, defaulting to TokenWindowMin minutes.
func (t *TokenCounter) window() time.Duration {
	if t.Window <= 0 {
		return time.Duration(TokenWindowMin) * time.Minute
	}
	return t.Window
}

// projectsDir is the transcript root, defaulting to ~/.claude/projects.
func (t *TokenCounter) projectsDir() string {
	if t.ProjectsDir != "" {
		return t.ProjectsDir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude", "projects")
}

// readStamps reads one transcript's tail and decodes it into per-stamp output
// token sums.
//
// ⚠️ The tail is scanned as bytes. The previous form built a `string(tail)` and
// then `strings.Split` it, which copies the whole 4 MB window and allocates one
// string per line — 882 MB of the daemon's allocations over 150 s on 2026-12-11.
func readStamps(hit transcriptHit, scratch []byte) (map[string]int, []byte, bool) {
	file, err := os.Open(hit.path)
	if err != nil {
		return nil, scratch, false
	}
	defer func() { _ = file.Close() }()

	offset := hit.size - tokenTailBytes
	if offset < 0 {
		offset = 0
	}
	need := int(hit.size - offset)
	if cap(scratch) < need {
		scratch = make([]byte, need)
	}
	tail := scratch[:need]
	if _, err := file.ReadAt(tail, offset); err != nil {
		return nil, scratch, false
	}
	return stampsOf(tail, offset > 0), scratch, true
}

// stampsOf decodes a transcript tail into per-stamp output-token sums.
//
// When the tail started mid-file its first line is partial and dropped.
func stampsOf(tail []byte, partialFirst bool) map[string]int {
	lines := bytes.Split(tail, transcriptNewline)
	if partialFirst && len(lines) > 0 {
		lines = lines[1:]
	}
	byStamp := make(map[string]int, len(lines)/4+1)
	for _, line := range lines {
		if !bytes.Contains(line, assistantMarker) {
			continue
		}
		var record tokenRecord
		if err := json.Unmarshal(line, &record); err != nil {
			continue
		}
		if record.Type != "assistant" {
			continue
		}
		if len(record.Timestamp) < len(tokenStampLayout) {
			continue
		}
		byStamp[record.Timestamp[:len(tokenStampLayout)]] += record.Message.Usage.OutputTokens
	}
	return byStamp
}

// sumStamps totals the per-stamp sums at or after the cutoff stamp.
func sumStamps(byStamp map[string]int, cutoffISO string) int {
	total := 0
	for stamp, tokens := range byStamp {
		if stamp < cutoffISO {
			continue
		}
		total += tokens
	}
	return total
}
