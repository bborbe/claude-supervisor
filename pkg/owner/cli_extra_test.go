// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package owner

import (
	"bytes"
	"context"
	"testing"

	"github.com/bborbe/claude-supervisor/pkg"
)

// TestOwnerCLIPrintsVerdictLine carries the test_owner.py CliTest assertion for
// the of_session argument shape (no --vault): the five-field verdict line is
// printed and exit code is 0.
func TestOwnerCLIPrintsVerdictLine(t *testing.T) {
	probes := pkg.OwnershipProbes{
		SessionVerdict: func(_ context.Context, _ string) (string, error) {
			return "LIVE", nil
		},
		LoopState: func(_ context.Context, _, _, _ string) (string, string, error) {
			return "STOPPED", "marker present", nil
		},
	}
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"--session", "gm-1", "--subject", "A Goal"},
		&stdout, &stderr, probes)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr %q)", code, stderr.String())
	}
	want := "not-owner\tloop-stopped\tLIVE\tSTOPPED\tmarker present\n"
	if stdout.String() != want {
		t.Fatalf("stdout = %q, want %q", stdout.String(), want)
	}
}
