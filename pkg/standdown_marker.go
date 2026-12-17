// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/bborbe/errors"
)

// StanddownMarkerWriter records a manager's deliberate end.
//
// It exists so the close path can run the stop path IN PROCESS. `close-worker.py`
// shelled to `claude-wrapper manager-liveness --stop`; the Go close path calls the
// same runner directly, which is the whole point of the port. The stop records the
// `.reset` epoch the next arm consumes and writes no `.stopped` marker.
type StanddownMarkerWriter interface {
	// WriteStanddown runs the stop path for one subject and returns its slug. A
	// refused or failed write is an error — the caller reports it and never undoes a
	// close that already happened.
	WriteStanddown(ctx context.Context, subject, branch string) (string, error)

	// ClearStanddown removes any legacy `.stopped` marker for one subject — the
	// `--clear-standdown` verb that `task-standdown.py --clear` ran.
	//
	// ⚠️ It calls the runner rather than removing a path it composes itself: the
	// runner resolves the prefixed record AND its legacy twin, and a local
	// `<branch>--<slug>` guess would miss the twin, leaving a stand-down standing
	// that the operator believes they released.
	ClearStanddown(ctx context.Context, subject, branch string) error
}

// NewStanddownMarkerWriter builds the writer over the in-process manager-liveness
// runner.
func NewStanddownMarkerWriter() StanddownMarkerWriter {
	return &standdownMarkerWriter{invoke: NewInProcessManagerLiveness()}
}

// standdownMarkerWriter is the adapter.
type standdownMarkerWriter struct {
	invoke ManagerLivenessInvoker
}

// WriteStanddown is `close-worker.py`'s `_stop()`: `--stop`, then read the slug
// back from `--json`. It records the `.reset` epoch and writes no `.stopped` marker.
//
// The read-back is not decoration — `--stop` prints only `stopped <slug>` on
// stdout, while the canonical slug is the `--json` view's, and the two can differ
// once a legacy twin is migrated.
func (w *standdownMarkerWriter) WriteStanddown(
	ctx context.Context,
	subject, branch string,
) (string, error) {
	if strings.TrimSpace(subject) == "" || strings.TrimSpace(branch) == "" {
		return "", errors.New(ctx, "a stop needs a subject and a branch")
	}
	_, errOut, code, err := w.invoke(ctx, "--stop", "--subject", subject, "--branch", branch)
	if err != nil {
		return "", errors.Wrap(ctx, err, "run manager-liveness --stop")
	}
	if code != 0 {
		return "", errors.Errorf(ctx, "manager-liveness --stop %q (%s) exited %d: %s",
			subject, branch, code, strings.TrimSpace(errOut))
	}
	stdout, _, _, err := w.invoke(ctx, "--json", "--subject", subject, "--branch", branch)
	if err != nil {
		return "", errors.Wrap(ctx, err, "read back the stand-down marker")
	}
	var view struct {
		Slug string `json:"slug"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &view); err != nil {
		return "", errors.Wrap(ctx, err, "parse the stand-down marker view")
	}
	return view.Slug, nil
}

// ClearStanddown is `task-standdown.py --clear`'s marker half: `--clear-standdown`.
//
// A non-zero exit is an error, never a silent success — a marker left standing after
// a reported clear is a subject the operator believes they released and the keep-alive
// still treats as stood down.
func (w *standdownMarkerWriter) ClearStanddown(
	ctx context.Context,
	subject, branch string,
) error {
	if strings.TrimSpace(subject) == "" || strings.TrimSpace(branch) == "" {
		return errors.New(ctx, "clearing a stand-down marker needs a subject and a branch")
	}
	_, errOut, code, err := w.invoke(
		ctx, "--clear-standdown", "--subject", subject, "--branch", branch)
	if err != nil {
		return errors.Wrap(ctx, err, "run manager-liveness --clear-standdown")
	}
	if code != 0 {
		return errors.Errorf(ctx, "manager-liveness --clear-standdown %q (%s) exited %d: %s",
			subject, branch, code, strings.TrimSpace(errOut))
	}
	return nil
}
