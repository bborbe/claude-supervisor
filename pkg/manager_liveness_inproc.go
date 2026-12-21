// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/managerliveness"
)

// ManagerLivenessInvoker runs one `manager-liveness` invocation and returns its
// STDOUT, STDERR and exit code, exactly as the Python script printed and exited.
// A non-zero code is a verdict, never an error.
type ManagerLivenessInvoker func(ctx context.Context, args ...string) (string, string, int, error)

// managerLivenessRun is the seam under the invoker: one run, output and code.
type managerLivenessRun func(ctx context.Context, args []string) (string, string, int)

// NewInProcessManagerLiveness runs pkg/managerliveness in this process — no
// interpreter, no script. Every call builds a fresh Runner over the process
// environment, so the MANAGER_LIVENESS_* overrides apply per call; the one
// TranscriptIndex and the one StateCache are shared by every Runner this invoker
// builds, so a tick reuses the transcript directory listing until a project
// directory changes and serves unchanged state files from the cache.
func NewInProcessManagerLiveness() ManagerLivenessInvoker {
	index := managerliveness.NewTranscriptIndex()
	stateCache := managerliveness.NewStateCache()
	gateIndex := managerliveness.NewGateIndex()
	return newManagerLivenessInvoker(func(ctx context.Context, args []string) (string, string, int) {
		var out, errOut bytes.Buffer
		code := managerliveness.NewRunner(&out, &errOut,
			managerliveness.WithWorkers(NewEnvLiveWorkerLister()),
			managerliveness.WithTranscriptIndex(index),
			managerliveness.WithStateCache(stateCache),
			managerliveness.WithGateIndex(gateIndex)).Run(ctx, args)
		return out.String(), errOut.String(), code
	})
}

// newManagerLivenessInvoker wraps run with the semantics runScript had as a
// subprocess: a context already done runs nothing and returns ctx.Err(); one
// done after the run returns ctx.Err() too, because the verdict of a cancelled
// run is not the checker's answer; and a panic becomes an error, never a crash
// of the daemon.
func newManagerLivenessInvoker(run managerLivenessRun) ManagerLivenessInvoker {
	return func(ctx context.Context, args ...string) (stdout string, stderr string, code int, err error) {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", "", 0, ctxErr //nolint:wrapcheck // callers match the context error itself
		}
		defer func() {
			if r := recover(); r != nil {
				stdout, stderr, code = "", "", 0
				err = errors.Errorf(ctx, "manager-liveness panic: %v", r)
			}
		}()
		stdout, stderr, code = run(ctx, args)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", "", 0, ctxErr //nolint:wrapcheck // callers match the context error itself
		}
		return stdout, stderr, code, nil
	}
}

// NewManagerLivenessScriptRunner adapts the in-process port to the
// KeepaliveScriptRunner shape the keepalive and reaper callers already take.
func NewManagerLivenessScriptRunner() KeepaliveScriptRunner {
	invoke := NewInProcessManagerLiveness()
	return func(ctx context.Context, args ...string) (string, int, error) {
		out, _, code, err := invoke(ctx, args...)
		return out, code, err
	}
}
