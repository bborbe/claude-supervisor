// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/bborbe/errors"
)

// RunningSetter marks a page as "a session should be alive here".
//
// It exists because the flag no longer starts work by itself: the tick opens a
// row that carries `running`, and a flagged row that lacks it has it set here
// first. That is what keeps the operator's existing habit — flag it — working,
// while the field stays the single thing the tick reads.
type RunningSetter interface {
	SetRunning(ctx context.Context, kind, vault, name string) error
}

// VaultCLIRunningSetter writes `running: true` through vault-cli.
//
// It is the same writer the open endpoint uses for role and mode: one CLI, one
// frontmatter write, no second implementation of the field's semantics.
type VaultCLIRunningSetter struct {
	// Binary defaults to `vault-cli`.
	Binary string
}

// SetRunning writes `running: true` on the named page.
func (s VaultCLIRunningSetter) SetRunning(
	ctx context.Context,
	kind, vault, name string,
) error {
	// The kind reaches argv, so it is validated against the three the tick knows
	// rather than passed through: an unexpected value would otherwise become an
	// arbitrary subcommand argument.
	switch kind {
	case "task", "goal", "topic":
	default:
		return errors.Wrapf(ctx, os.ErrInvalid, "unknown kind %q", kind)
	}
	if strings.TrimSpace(name) == "" {
		return errors.Wrapf(ctx, os.ErrInvalid, "empty %s name", kind)
	}
	binary := s.Binary
	if binary == "" {
		binary = "vault-cli"
	} else if !filepath.IsAbs(binary) {
		// A relative override would resolve against PATH, so a caller could be made
		// to exec an unrelated binary of the same name.
		return errors.Wrapf(ctx, os.ErrInvalid, "binary %q is not an absolute path", binary)
	}
	// argv, no shell: the page name is vault-controlled and never interpolated.
	out, err := exec.CommandContext( //nolint:gosec // argv is fixed; the name is one argv element
		ctx, binary, "--vault", vault, kind, "set", name, "running", "true",
	).CombinedOutput()
	if err != nil {
		return errors.Wrapf(ctx, err, "set running on %s/%s failed: %s", kind, name, out)
	}
	return nil
}
