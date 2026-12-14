// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"
)

const (
	// DefaultDailyAttempts is how many times the compare-and-swap retries a
	// page that moved under it. Three is the Python's own bound: a page whose
	// signature changes three times in a row is not converging, and a fourth
	// attempt only lengthens a run that is already wrong.
	DefaultDailyAttempts = 3
	// DefaultPageTimeout bounds one read of the goal page. It is the same
	// 45 s the 60 s census allows a vault read: the page is ~450 KB and the
	// daemon reads it on a machine that is by definition busy at 23:55.
	DefaultPageTimeout = 45 * time.Second
)

// PageSignature is the cheap identity of the page's contents, used only to
// detect that someone else changed it. It is deliberately not a hash: the
// check must be cheaper than the read it guards.
type PageSignature struct {
	ModTimeNanos int64
	Size         int64
	Inode        uint64
}

// DailyVerdict is what one insert did.
type DailyVerdict string

const (
	// DailyWritten means the entry was inserted.
	DailyWritten DailyVerdict = "ok"
	// DailySkipped means the date already carried an entry; the page was not
	// touched.
	DailySkipped DailyVerdict = "skip"
)

// DailyWriter inserts day-end entries into the goal page.
type DailyWriter struct {
	// Path is the goal page.
	Path string
	// TempDir is where the new page is staged, outside the vault so no
	// `.tmp` sibling ever appears for obsidian-git. Default
	// ~/.claude/state/idle-census.
	TempDir string
	// Attempts bounds the compare-and-swap; zero uses DefaultDailyAttempts.
	Attempts int
	// ReadTimeout bounds one read; zero uses DefaultPageTimeout.
	ReadTimeout time.Duration
	// Stat reads the page's signature. nil uses the package function
	// signature(path). It is a field, not a bare call, because the
	// concurrent-writer spec must move the signature between the read and
	// the replace.
	Stat func(path string) (PageSignature, error)
	Now  libtime.CurrentDateTimeGetter
}

// signature returns the page's (ModTimeNanos, Size, Inode).
//
// Inode comes from a checked syscall.Stat_t assertion, so an unexpected Sys()
// yields an error rather than a silent 0. The function takes no context by
// contract — it is the injected Stat seam's default — so the error carries a
// background context; a stat that fails cannot be cancelled into a success.
func signature(path string) (PageSignature, error) {
	info, err := os.Stat(path)
	if err != nil {
		return PageSignature{}, errors.Wrapf(context.Background(), err, "stat %s", path)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return PageSignature{}, errors.Errorf(
			context.Background(), "stat %s: unexpected Sys() type %T", path, info.Sys(),
		)
	}
	return PageSignature{
		ModTimeNanos: info.ModTime().UnixNano(),
		Size:         info.Size(),
		Inode:        uint64(st.Ino),
	}, nil
}

// HasEntry reports whether the page already carries a day-end entry for the
// local date `day` ("YYYY-MM-DD"). It is the scheduler's fast path and the
// one-shot's guard; Insert re-checks under the swap.
func (w DailyWriter) HasEntry(ctx context.Context, day string) (bool, error) {
	text, err := w.readPage(ctx)
	if err != nil {
		return false, err
	}
	return hasDailyEntry(text, day), nil
}

// Insert inserts one rendered entry for `day`, newest-first under
// "# Results", under an optimistic compare-and-swap.
func (w DailyWriter) Insert(ctx context.Context, day string, entry string) (DailyVerdict, error) {
	attempts := w.attempts()
	for attempt := 0; attempt < attempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return "", errors.Wrap(ctx, err, "insert daily entry")
		}
		verdict, done, err := w.attempt(ctx, day, entry)
		if err != nil {
			return "", err
		}
		if done {
			return verdict, nil
		}
	}
	return "", errors.Errorf(
		ctx, "goal page kept changing under the write (%d attempts); nothing written", attempts,
	)
}

// attempt runs one compare-and-swap pass. done=false means the page moved under
// the write and the caller should retry.
func (w DailyWriter) attempt(
	ctx context.Context,
	day string,
	entry string,
) (DailyVerdict, bool, error) {
	before, err := w.stat(w.Path)
	if err != nil {
		return "", false, err
	}
	text, err := w.readPage(ctx)
	if err != nil {
		return "", false, err
	}
	lines := strings.SplitAfter(text, "\n")
	heading, err := resultsHeading(ctx, lines, w.Path)
	if err != nil {
		return "", false, err
	}
	if hasDailyEntry(text, day) {
		return DailySkipped, true, nil
	}
	at := insertIndex(lines, heading)
	if at < 0 {
		return "", false, errors.Errorf(ctx, "%s carries no dated entry to insert before", w.Path)
	}
	next := strings.Join(lines[:at], "") + blockOf(entry) + strings.Join(lines[at:], "")
	staged, err := w.stage(ctx, next)
	if err != nil {
		return "", false, err
	}
	// Re-stat AFTER staging: staging a ~450 KB page takes long enough for a
	// concurrent append to land, and a re-stat taken before the stage would
	// not see it.
	after, err := w.stat(w.Path)
	if err != nil {
		_ = os.Remove(staged)
		return "", false, err
	}
	if after != before {
		_ = os.Remove(staged)
		return "", false, nil
	}
	if err := os.Rename(staged, w.Path); err != nil {
		_ = os.Remove(staged)
		return "", false, errors.Wrapf(ctx, err, "rename %s into %s", staged, w.Path)
	}
	return DailyWritten, true, nil
}

// readPage reads the page under the read bound. os.ReadFile ignores a context,
// so the bound is enforced by a check before and after the read.
func (w DailyWriter) readPage(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", errors.Wrapf(ctx, err, "read %s exceeded %s", w.Path, w.readTimeout())
	}
	readCtx, cancel := context.WithTimeout(ctx, w.readTimeout())
	defer cancel()
	data, err := os.ReadFile(w.Path)
	if err != nil {
		return "", errors.Wrapf(ctx, err, "read %s", w.Path)
	}
	if err := readCtx.Err(); err != nil {
		return "", errors.Wrapf(ctx, err, "read %s exceeded %s", w.Path, w.readTimeout())
	}
	return string(data), nil
}

// hasDailyEntry reports whether any line is a day-end entry for `day`.
func hasDailyEntry(text string, day string) bool {
	for _, line := range strings.SplitAfter(text, "\n") {
		if strings.HasPrefix(line, "## "+day) && strings.Contains(line, DailyEntryMarker) {
			return true
		}
	}
	return false
}

// resultsHeading returns the index of the "# Results" line, or an error when it
// is absent. Only the trailing newline is stripped, so a "## Results" line is
// not mistaken for the heading.
func resultsHeading(ctx context.Context, lines []string, path string) (int, error) {
	for index, line := range lines {
		if strings.TrimSuffix(line, "\n") == "# Results" {
			return index, nil
		}
	}
	return 0, errors.Errorf(ctx, "no # Results heading in %s", path)
}

// insertIndex returns the index of the first dated entry after the heading, or
// -1 when nothing dated follows it. The entry is inserted there, above the
// newest existing entry, so the page stays newest-first.
func insertIndex(lines []string, heading int) int {
	for index := heading + 1; index < len(lines); index++ {
		if strings.HasPrefix(lines[index], "## ") {
			return index
		}
	}
	return -1
}

// blockOf renders the entry plus exactly one blank separator line.
func blockOf(entry string) string {
	trimmed := strings.TrimSuffix(entry, "\n")
	var builder strings.Builder
	for _, line := range strings.Split(trimmed, "\n") {
		builder.WriteString(line)
		builder.WriteString("\n")
	}
	builder.WriteString("\n")
	return builder.String()
}

// stage writes the new page outside the vault and returns its path.
//
// The temp file is never created beside the target: a `.tmp` inside the vault
// is picked up by the vault's git sync.
func (w DailyWriter) stage(ctx context.Context, content string) (string, error) {
	if err := os.MkdirAll(w.TempDir, 0o750); err != nil {
		return "", errors.Wrapf(ctx, err, "create stage dir %s", w.TempDir)
	}
	staged := filepath.Join(
		w.TempDir,
		fmt.Sprintf("goal-%d-%d.tmp", os.Getpid(), w.now().UnixNano()),
	)
	//nolint:gosec // the staged page is a copy of a world-readable vault page
	if err := os.WriteFile(staged, []byte(content), 0o644); err != nil {
		return "", errors.Wrapf(ctx, err, "write staged page %s", staged)
	}
	return staged, nil
}

// stat reads the page's signature through the injected seam.
func (w DailyWriter) stat(path string) (PageSignature, error) {
	if w.Stat != nil {
		return w.Stat(path)
	}
	return signature(path)
}

// attempts is the swap bound, defaulting to DefaultDailyAttempts.
func (w DailyWriter) attempts() int {
	if w.Attempts <= 0 {
		return DefaultDailyAttempts
	}
	return w.Attempts
}

// readTimeout is the read bound, defaulting to DefaultPageTimeout.
func (w DailyWriter) readTimeout() time.Duration {
	if w.ReadTimeout <= 0 {
		return DefaultPageTimeout
	}
	return w.ReadTimeout
}

// now reads the injected clock, defaulting to the real one.
func (w DailyWriter) now() time.Time {
	getter := w.Now
	if getter == nil {
		getter = libtime.NewCurrentDateTime()
	}
	return getter.Now().Time()
}
