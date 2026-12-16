// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/bborbe/errors"
)

// RunningClearer clears a subject page's `running` field — the stop signal a
// deliberate close leaves (the stop path writes no `.stopped` marker).
type RunningClearer interface {
	ClearRunning(ctx context.Context, kind, vault, subject string) error
}

// VaultCLIRunningClearer writes `running: false` through vault-cli.
//
// It is the same writer the Stop endpoint uses for the field, so a deliberate
// close and the operator's Stop leave the page in one shape.
type VaultCLIRunningClearer struct {
	// Binary defaults to `vault-cli`.
	Binary string
}

// ClearRunning writes `running: false` on the named page.
func (c VaultCLIRunningClearer) ClearRunning(
	ctx context.Context,
	kind, vault, subject string,
) error {
	switch kind {
	case "task", "goal", "topic":
	default:
		// The fleet tier has no page; that is not a failed write.
		return nil
	}
	if strings.TrimSpace(subject) == "" {
		return errors.Wrapf(ctx, os.ErrInvalid, "empty %s name", kind)
	}
	if strings.HasPrefix(subject, "-") {
		// A leading dash would be parsed as an option by vault-cli's flag parser.
		return errors.Wrapf(ctx, os.ErrInvalid, "subject must not start with '-'")
	}
	if strings.TrimSpace(vault) == "" {
		return errors.Wrapf(ctx, os.ErrInvalid, "empty vault")
	}
	if strings.HasPrefix(vault, "-") {
		// The vault reaches argv as a flag value; a leading dash would be parsed as an option.
		return errors.Wrapf(ctx, os.ErrInvalid, "vault must not start with '-'")
	}
	binary := c.Binary
	if binary == "" {
		binary = "vault-cli"
	} else if !filepath.IsAbs(binary) {
		// A relative override would resolve against PATH, so a caller could be made
		// to exec an unrelated binary of the same name.
		return errors.Wrapf(ctx, os.ErrInvalid, "binary %q is not an absolute path", binary)
	}
	argv := []string{"--vault", vault, kind, "set", "--", subject, "running", "false"}
	out, err := exec.CommandContext(ctx, binary, argv...).CombinedOutput() //nolint:gosec // argv is fixed; the name is one argv element
	if err != nil {
		return errors.Wrapf(ctx, err, "clear running on %s/%s failed: %s", kind, subject, out)
	}
	return nil
}
