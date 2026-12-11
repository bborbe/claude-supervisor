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
// It exists so the close path can write the marker IN PROCESS. `close-worker.py`
// shelled to `claude-wrapper manager-liveness --stop`; the Go close path calls the
// same runner directly, which is the whole point of the port.
type StanddownMarkerWriter interface {
	// WriteStanddown writes the stand-off marker for one subject and returns its
	// slug. A refused or failed write is an error — the caller reports it and never
	// undoes a close that already happened.
	WriteStanddown(ctx context.Context, subject, branch string) (string, error)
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
// back from `--json`.
//
// The read-back is not decoration — `--stop` prints only `stopped <slug>` on
// stdout, while the marker's canonical slug is the `--json` view's, and the two
// can differ once a legacy twin is migrated.
func (w *standdownMarkerWriter) WriteStanddown(
	ctx context.Context,
	subject, branch string,
) (string, error) {
	if strings.TrimSpace(subject) == "" || strings.TrimSpace(branch) == "" {
		return "", errors.New(ctx, "stand-down marker needs a subject and a branch")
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
