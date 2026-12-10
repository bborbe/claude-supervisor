// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"

	"github.com/bborbe/claude-supervisor/pkg/managerliveness"
)

// ManagerLivenessInvoker runs one `manager-liveness` invocation and returns its
// STDOUT, STDERR and exit code, exactly as the Python script printed and exited.
// A non-zero code is a verdict, never an error.
type ManagerLivenessInvoker func(ctx context.Context, args ...string) (string, string, int, error)

// NewInProcessManagerLiveness runs pkg/managerliveness in this process — no
// interpreter, no script. Every call builds a fresh Runner over the process
// environment, so the MANAGER_LIVENESS_* overrides apply per call.
func NewInProcessManagerLiveness() ManagerLivenessInvoker {
	return func(ctx context.Context, args ...string) (string, string, int, error) {
		var out, errOut bytes.Buffer
		code := managerliveness.NewRunner(&out, &errOut).Run(ctx, args)
		return out.String(), errOut.String(), code, nil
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
