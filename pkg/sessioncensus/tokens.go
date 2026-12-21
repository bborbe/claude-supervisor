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
	"syscall"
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

// assistantMarker is the needle the tail scan looks for. Package-level so the
// scan allocates it neither per line nor per transcript.
var assistantMarker = []byte(`"assistant"`)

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

// count returns the window's output tokens for one transcript. An unchanged
// transcript costs no file read; a transcript that grew reads only the bytes
// appended since the previous tick; a cold or rewritten one reads the tail once.
//
// The returned buffer is the scratch the read may have grown, so one tick reuses
// a single allocation across every transcript it reads.
func (t *TokenCounter) count(hit transcriptHit, cutoffISO string, scratch []byte) (int, bool, []byte) {
	cache := t.decodedCache()
	entry, cached := cache.entry(hit.path)
	if cached && entry.size == hit.size && entry.modTime.Equal(hit.modTime) {
		return sumStamps(entry.byStamp, cutoffISO), true, scratch
	}
	if cached && entry.offset > 0 && hit.size > entry.offset &&
		hit.size-entry.offset <= tokenTailBytes {
		next, buf, ok := appendStamps(entry, hit, scratch)
		if ok {
			cache.put(hit.path, next)
			return sumStamps(next.byStamp, cutoffISO), true, buf
		}
	}
	next, buf, ok := readStamps(hit, scratch)
	if !ok {
		return 0, false, buf
	}
	cache.put(hit.path, next)
	return sumStamps(next.byStamp, cutoffISO), true, buf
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
// token sums, returning the cache entry for the file as read: the offset just
// past the last folded line, the boundary bytes ending there and the file's
// identity, so a later tick can append from there after checking none of those
// moved.
//
// ⚠️ The tail is scanned as bytes. The previous form built a `string(tail)` and
// then `strings.Split` it, which copies the whole 4 MB window and allocates one
// string per line — 882 MB of the daemon's allocations over 150 s on 2026-12-11.
func readStamps(hit transcriptHit, scratch []byte) (tokenCacheEntry, []byte, bool) {
	file, err := os.Open(hit.path)
	if err != nil {
		return tokenCacheEntry{}, scratch, false
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return tokenCacheEntry{}, scratch, false
	}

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
		return tokenCacheEntry{}, scratch, false
	}
	byStamp, consumed := stampsOf(tail, offset > 0)
	dev, ino := fileIdentity(info)
	return tokenCacheEntry{
		size:     hit.size,
		modTime:  hit.modTime,
		dev:      dev,
		ino:      ino,
		offset:   offset + int64(consumed),
		boundary: copyBoundary(tail[:consumed]),
		byStamp:  byStamp,
	}, scratch, true
}

// boundaryBytes is how many bytes ending at the cached offset are kept to
// detect a rewrite before an incremental append.
const boundaryBytes = 64

// appendStamps folds only the bytes appended since the cached entry's offset
// into a copy of its per-stamp sums, so a transcript that grew between two ticks
// is not re-read from its whole 4 MB tail.
//
// It refuses — leaving the caller to read the tail — when the file is not the
// same object (dev/ino moved: a replace) or the boundary bytes ending at the
// cached offset no longer match (an in-place rewrite that grew): either would
// make the cached prefix describe content the file no longer holds.
func appendStamps(
	entry tokenCacheEntry,
	hit transcriptHit,
	scratch []byte,
) (tokenCacheEntry, []byte, bool) {
	file, err := os.Open(hit.path)
	if err != nil {
		return tokenCacheEntry{}, scratch, false
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return tokenCacheEntry{}, scratch, false
	}
	dev, ino := fileIdentity(info)
	if entry.dev != 0 && (dev != entry.dev || ino != entry.ino) {
		return tokenCacheEntry{}, scratch, false
	}
	if len(entry.boundary) > 0 {
		check := make([]byte, len(entry.boundary))
		if _, err := file.ReadAt(check, entry.offset-int64(len(entry.boundary))); err != nil {
			return tokenCacheEntry{}, scratch, false
		}
		if !bytes.Equal(check, entry.boundary) {
			return tokenCacheEntry{}, scratch, false
		}
	}
	need := int(hit.size - entry.offset)
	if need <= 0 || need > tokenTailBytes {
		return tokenCacheEntry{}, scratch, false
	}
	if cap(scratch) < need {
		scratch = make([]byte, need)
	}
	appended := scratch[:need]
	if _, err := file.ReadAt(appended, entry.offset); err != nil {
		return tokenCacheEntry{}, scratch, false
	}
	added, consumed := stampsOf(appended, false)
	merged := make(map[string]int, len(entry.byStamp)+len(added))
	for stamp, tokens := range entry.byStamp {
		merged[stamp] = tokens
	}
	for stamp, tokens := range added {
		merged[stamp] += tokens
	}
	return tokenCacheEntry{
		size:     hit.size,
		modTime:  hit.modTime,
		dev:      dev,
		ino:      ino,
		offset:   entry.offset + int64(consumed),
		boundary: nextBoundary(entry.boundary, appended[:consumed]),
		byStamp:  merged,
	}, scratch, true
}

// fileIdentity returns the file's device and inode numbers, or 0, 0 when the
// platform does not expose them.
func fileIdentity(info os.FileInfo) (uint64, uint64) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0
	}
	return uint64(stat.Dev), uint64(stat.Ino)
}

// copyBoundary copies the last boundaryBytes of prefix.
func copyBoundary(prefix []byte) []byte {
	if len(prefix) == 0 {
		return nil
	}
	if len(prefix) > boundaryBytes {
		prefix = prefix[len(prefix)-boundaryBytes:]
	}
	out := make([]byte, len(prefix))
	copy(out, prefix)
	return out
}

// nextBoundary extends previous with the bytes just folded, keeping the last
// boundaryBytes.
func nextBoundary(previous, appended []byte) []byte {
	combined := make([]byte, 0, len(previous)+len(appended))
	combined = append(combined, previous...)
	combined = append(combined, appended...)
	return copyBoundary(combined)
}

// stampsOf decodes a transcript tail into per-stamp output-token sums and
// reports how many bytes of tail are complete (folded) lines.
//
// When the tail started mid-file its first line is partial and dropped. A
// trailing line without a newline is folded only when it already parses as a
// record — a torn write is left for the next read rather than advanced past.
func stampsOf(tail []byte, partialFirst bool) (map[string]int, int) {
	byStamp := make(map[string]int, len(tail)/256+1)
	start := 0
	if partialFirst {
		newline := bytes.IndexByte(tail, '\n')
		if newline < 0 {
			return byStamp, 0
		}
		start = newline + 1
	}
	pos := start
	for pos < len(tail) {
		newline := bytes.IndexByte(tail[pos:], '\n')
		if newline < 0 {
			break
		}
		foldStampLine(byStamp, tail[pos:pos+newline])
		pos += newline + 1
	}
	if pos < len(tail) {
		rest := tail[pos:]
		if bytes.Contains(rest, assistantMarker) {
			var record tokenRecord
			if err := json.Unmarshal(rest, &record); err == nil {
				applyTokenRecord(byStamp, &record)
				pos = len(tail)
			}
		}
	}
	return byStamp, pos
}

// foldStampLine folds one complete transcript line into byStamp.
func foldStampLine(byStamp map[string]int, line []byte) {
	if !bytes.Contains(line, assistantMarker) {
		return
	}
	var record tokenRecord
	if err := json.Unmarshal(line, &record); err != nil {
		return
	}
	applyTokenRecord(byStamp, &record)
}

// applyTokenRecord adds one decoded record's output tokens when it is an
// assistant record carrying a stamp.
func applyTokenRecord(byStamp map[string]int, record *tokenRecord) {
	if record.Type != "assistant" {
		return
	}
	if len(record.Timestamp) < len(tokenStampLayout) {
		return
	}
	byStamp[record.Timestamp[:len(tokenStampLayout)]] += record.Message.Usage.OutputTokens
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
