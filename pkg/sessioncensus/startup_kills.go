// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"sync"
	"time"
)

const (
	// startupKillMarker is the wrapper's own wording for a spawn terminated at
	// the startup deadline.
	startupKillMarker = `rested in "starting"`
	// wrapperStampLayout is the wrapper's log stamp; only the first 19 chars
	// are read.
	wrapperStampLayout = "2006/01/02 15:04:05"
	// startupKillsBufferSize is the read chunk. A line longer than this is
	// reassembled by readLongLine, never dropped and never truncated.
	startupKillsBufferSize = 64 << 10
)

// startupKillMarkerBytes is startupKillMarker as bytes, so the per-line scan
// does not convert the constant on every line of a log this function reads in
// full on every census tick.
var startupKillMarkerBytes = []byte(startupKillMarker)

// StartupKills counts spawns killed at the startup deadline since local
// midnight. nil means the log could not be read, which is NOT zero: publishing
// 0 for a missing log would claim a clean day the census cannot see.
//
// The file is streamed, never held. The log is unbounded and grows without a
// cap, so reading it whole cost three copies of it on every tick — measured at
// 42.47 % of the wrapper's allocation before this change.
func StartupKills(path string, now time.Time) *int {
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()

	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	reader := bufio.NewReaderSize(file, startupKillsBufferSize)
	count := 0
	for {
		line, readErr := reader.ReadSlice('\n')
		if readErr == bufio.ErrBufferFull {
			line, readErr = readLongLine(reader, line)
		}
		if countsAsStartupKill(line, midnight, now.Location()) {
			count++
		}
		switch readErr {
		case nil:
			continue
		case io.EOF:
			return &count
		default:
			return nil
		}
	}
}

// StartupKillReader counts spawns killed at the startup deadline since local
// midnight, reading only the bytes appended to the log since the previous call.
//
// The wrapper log is append-only and unbounded — 2.3 GB on 2026-12-15 — so
// re-scanning it in full on every 60 s tick cost 19.53 % of a 60 s CPU profile
// (profile 003, 2026-12-14). The reader remembers the file identity and the
// byte offset of the last complete line, and resumes there. It re-reads from
// byte 0 when the file is replaced or truncated, and restarts the count when
// the local day rolls over (the offset stays: the timestamp check already
// excludes the previous day's lines).
//
// Only complete lines are counted. A trailing line with no newline yet stays
// unread at the offset, so a line still being written is never counted twice
// and a marker split across the read boundary is never missed.
type StartupKillReader struct {
	Path string

	mu       sync.Mutex
	file     os.FileInfo
	offset   int64
	midnight time.Time
	count    int
	// readBytes is the number of bytes consumed since the reader was created.
	// It lets a test prove a tick reads only the appended bytes.
	readBytes int64
}

// Count returns the startup-kill count since the local midnight of now, or nil
// when the log cannot be read (never zero — a missing log is not a clean day).
func (r *StartupKillReader) Count(now time.Time) *int {
	r.mu.Lock()
	defer r.mu.Unlock()

	file, err := os.Open(r.Path)
	if err != nil {
		r.reset()
		return nil
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		r.reset()
		return nil
	}

	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	if r.file == nil || !os.SameFile(r.file, info) || info.Size() < r.offset {
		// A replaced or truncated log restarts the count from the beginning.
		r.offset = 0
		r.count = 0
	}
	if !r.midnight.Equal(midnight) {
		// A new local day restarts the count; the offset stays.
		r.count = 0
	}
	r.file = info
	r.midnight = midnight

	if _, err := file.Seek(r.offset, io.SeekStart); err != nil {
		r.reset()
		return nil
	}

	reader := bufio.NewReaderSize(file, startupKillsBufferSize)
	for {
		line, readErr := reader.ReadSlice('\n')
		if readErr == bufio.ErrBufferFull {
			line, readErr = readLongLine(reader, line)
		}
		if readErr == nil {
			if countsAsStartupKill(line, midnight, now.Location()) {
				r.count++
			}
			r.offset += int64(len(line))
			r.readBytes += int64(len(line))
			continue
		}
		if readErr == io.EOF {
			// A trailing partial line is left at the offset for the next call.
			count := r.count
			return &count
		}
		r.reset()
		return nil
	}
}

// reset forgets the file identity, offset and count after a read failure, so
// the next successful call starts a fresh scan instead of resuming a partial
// state.
func (r *StartupKillReader) reset() {
	r.file = nil
	r.offset = 0
	r.count = 0
	r.midnight = time.Time{}
}

// readLongLine reassembles a line that overflowed the reader's buffer. The
// returned slice is the whole line and the error is the terminal read result,
// so a final over-long line with no trailing newline is still returned with
// io.EOF and counted rather than dropped.
func readLongLine(reader *bufio.Reader, first []byte) ([]byte, error) {
	line := append([]byte(nil), first...)
	for {
		chunk, err := reader.ReadSlice('\n')
		line = append(line, chunk...)
		if err != bufio.ErrBufferFull {
			return line, err
		}
	}
}

// countsAsStartupKill reports whether one log line is a spawn killed at the
// startup deadline on or after the local midnight in midnight.
func countsAsStartupKill(line []byte, midnight time.Time, location *time.Location) bool {
	if !bytes.Contains(line, startupKillMarkerBytes) {
		return false
	}
	if len(line) < len(wrapperStampLayout) {
		return false
	}
	stamp, err := time.ParseInLocation(
		wrapperStampLayout,
		string(line[:len(wrapperStampLayout)]),
		location,
	)
	if err != nil {
		return false
	}
	return !stamp.Before(midnight)
}
