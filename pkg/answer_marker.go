// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"
)

// AnswerMarkerDirEnv mirrors `ATTENTION_STATE_DIR` in claude-supervisor's
// `scripts/attention-answer.py` and the deployed `~/.claude/hooks/attention-log.py`.
// A writer pointed at a different directory than the reader is a silent no-op on
// both sides: the answer lands, and the close that follows attributes nobody.
const AnswerMarkerDirEnv = "ATTENTION_STATE_DIR"

// AnswererKindManager is the answerer kind a manager's own answer records.
const AnswererKindManager = "manager"

// answerMarker is the file the hook reads to attribute a close to its answerer.
//
// The key names are the reader's, not this package's: `attention-log.py`
// (`answer_marker`) reads `answerer_session` / `answerer_kind` / `ts`, and
// `answerer_kind` must be one of `manager` / `operator` / `other` or the whole
// record is discarded.
type answerMarker struct {
	AnswererSession string  `json:"answerer_session"`
	AnswererKind    string  `json:"answerer_kind"`
	TS              float64 `json:"ts"`
}

// answerMarkerDir resolves the attention state dir: the env override, else the
// same default the hook and `attention-answer.py` use.
func answerMarkerDir() string {
	if dir := os.Getenv(AnswerMarkerDirEnv); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude", "state", "attention")
}

// WriteAnswerMarker records who answered producerID's item, so its own hook can
// stamp the answerer on the close it writes.
//
// ⚠️ **Without this, a manager's answer is unattributable.** The close line's
// `answerer_kind` has exactly one source — this marker — because by the time the
// hook writes the close the answering keystroke is gone from the payload. The
// Python answer path writes it (`attention-answer.py:write_answer_marker`); the
// Go `answer_permission` path did not, so every manager answer through the
// roster tool closed as `no_answerer`.
//
// ⚠️ **`ts` is epoch SECONDS, not milliseconds.** The hook parses it with
// `float()` and rejects anything more than 60 s ahead of now as future-dated,
// which a millisecond value always is — silently, so the marker reads as absent.
//
// Best-effort: a state-write failure must never turn an answer into an error the
// manager reads as a denied permission. The caller logs and drops it.
func WriteAnswerMarker(
	ctx context.Context,
	producerID string,
	answererSession string,
	answererKind string,
	now libtime.DateTime,
) error {
	if producerID == "" {
		return nil
	}
	// The id is joined into a path, so it must be a bare filename. The Python
	// writer validates the same shape; a writer that accepted `../x` would write
	// outside the directory the hook reads.
	if !isBareAnswerReachID(producerID) {
		return errors.Errorf(
			ctx, "producer id %q is not a bare filename — refusing to join it into a path", producerID,
		)
	}
	dir := answerMarkerDir()
	if dir == "" {
		return errors.Errorf(ctx, "cannot resolve a state directory for answer markers")
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return errors.Wrapf(ctx, err, "create answer marker dir %s failed", dir)
	}
	body, err := json.Marshal(answerMarker{
		AnswererSession: answererSession,
		AnswererKind:    answererKind,
		TS:              float64(now.Time().UnixNano()) / 1e9,
	})
	if err != nil {
		return errors.Wrapf(ctx, err, "marshal answer marker failed")
	}
	path := filepath.Join(dir, producerID+".answer.json")
	// pid-suffixed temp + rename: a fixed `.tmp` lets two concurrent writers
	// interleave, and a crash between write and replace orphans it.
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	//nolint:gosec // G703: producerID passed isBareAnswerReachID above — no separator, no traversal, no control characters.
	if err := os.WriteFile(tmp, append(body, '\n'), 0o600); err != nil {
		return errors.Wrapf(ctx, err, "write answer marker %s failed", tmp)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return errors.Wrapf(ctx, err, "rename answer marker %s failed", path)
	}
	return nil
}
