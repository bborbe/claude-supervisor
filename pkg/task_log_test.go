// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"testing"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

type fakeLogReader struct {
	content map[string]string
	err     error
}

func (f fakeLogReader) PageTextInVault(
	_ context.Context, _, relPath string,
) (string, bool, error) {
	if f.err != nil {
		return "", false, f.err
	}
	content, ok := f.content[relPath]
	if !ok {
		return "", false, nil
	}
	return content, true, nil
}

func TestReadTaskLog(t *testing.T) {
	const logPath = "logs/tasks/Alpha Log.md"
	const logContent = "---\npage_type: log\n---\n\n- 2026-12-29 — entry\n"

	content, hasLog, err := readTaskLog(
		context.Background(),
		fakeLogReader{content: map[string]string{logPath: logContent}},
		"private-personal", "Alpha",
	)
	if err != nil || !hasLog || content != logContent {
		t.Fatalf("readTaskLog = (%q, %v, %v), want the log content", content, hasLog, err)
	}

	_, hasLog, err = readTaskLog(
		context.Background(), fakeLogReader{content: map[string]string{}}, "private-personal", "Alpha",
	)
	if err != nil || hasLog {
		t.Fatalf("readTaskLog with no file = (_, %v, %v), want no log", hasLog, err)
	}

	_, hasLog, err = readTaskLog(
		context.Background(),
		fakeLogReader{content: map[string]string{logPath: "---\npage_type: log\n---\n\n"}},
		"private-personal", "Alpha",
	)
	if err != nil || hasLog {
		t.Fatalf("readTaskLog on a log with no entries = (_, %v, %v), want no log", hasLog, err)
	}

	if _, _, err = readTaskLog(
		context.Background(), fakeLogReader{err: stderrors.New("boom")}, "private-personal", "Alpha",
	); err == nil {
		t.Fatal("readTaskLog swallowed a read error")
	}

	if _, hasLog, err = readTaskLog(
		context.Background(), struct{}{}, "private-personal", "Alpha",
	); err != nil || hasLog {
		t.Fatalf("readTaskLog with a client that cannot read pages = (_, %v, %v), want no log", hasLog, err)
	}
}

func TestWorkerTaskProgressSignatureUsesLogWhenPresent(t *testing.T) {
	const pageText = "---\n---\n\n- [ ] open box\n\n# Progress\n- 2026-12-29 — page entry\n"
	const logOne = "---\npage_type: log\n---\n\n- 2026-12-29 — log entry one\n"
	const logTwo = logOne + "- 2026-12-29 — log entry two\n"

	boxes, hash := workerTaskProgressSignature(pageText, logOne)
	if boxes != 1 {
		t.Fatalf("open boxes = %d, want 1 from the page", boxes)
	}
	if hash != sweepgate.LogProgressHash(logOne) {
		t.Fatalf("progress hash = %q, want the log entry hash", hash)
	}
	_, after := workerTaskProgressSignature(pageText, logTwo)
	if after == hash {
		t.Fatal("a log-only append did not move the progress hash")
	}

	_, pageHash := workerTaskProgressSignature(pageText, "")
	_, wantPageHash := workerProgressSignature(pageText)
	if pageHash != wantPageHash {
		t.Fatalf("no-log hash = %q, want the page hash %q", pageHash, wantPageHash)
	}
}
