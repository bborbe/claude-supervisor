// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"context"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

const (
	// TeamVaultKey is the TeamVault entry the pushgateway credential lives in.
	TeamVaultKey = "zL8nyw"
	// teamVaultTimeout bounds one CLI read.
	teamVaultTimeout = 30 * time.Second
)

// TeamVaultCredentials reads the pushgateway credential from TeamVault at
// runtime. It is never a literal, never in a config file and never logged.
type TeamVaultCredentials struct {
	Runner CommandRunner
	// Binary is the CLI, default "teamvault-cli".
	Binary  string
	Timeout time.Duration
}

// Credentials reads the username and password fields.
//
// Each field is one CLI run. A failure names the FIELD and the exit reason, and
// an empty field is an error: a push with an empty password would fail at the
// gateway and read as a network problem. The value itself is never part of an
// error.
func (c TeamVaultCredentials) Credentials(ctx context.Context) (Credentials, error) {
	username, err := c.field(ctx, "username")
	if err != nil {
		return Credentials{}, err
	}
	password, err := c.field(ctx, "password")
	if err != nil {
		return Credentials{}, err
	}
	if username == "" {
		return Credentials{}, errors.Errorf(ctx, "teamvault-cli username is empty")
	}
	if password == "" {
		return Credentials{}, errors.Errorf(ctx, "teamvault-cli password is empty")
	}
	return Credentials{Username: username, Password: password}, nil
}

// field runs one TeamVault CLI field read and trims its stdout.
func (c TeamVaultCredentials) field(ctx context.Context, field string) (string, error) {
	if c.Runner == nil {
		return "", errors.Errorf(ctx, "teamvault-cli %s: no command runner wired", field)
	}
	out, err := c.Runner.Run(ctx, Command{
		Name:    c.binary(),
		Args:    []string{field, "--teamvault-key", TeamVaultKey},
		Timeout: c.timeout(),
	})
	if err != nil {
		return "", errors.Wrapf(ctx, err, "teamvault-cli %s", field)
	}
	return strings.TrimSpace(string(out)), nil
}

// binary is the CLI path, defaulting to "teamvault-cli".
func (c TeamVaultCredentials) binary() string {
	if c.Binary == "" {
		return "teamvault-cli"
	}
	return c.Binary
}

// timeout is the per-run bound, defaulting to teamVaultTimeout.
func (c TeamVaultCredentials) timeout() time.Duration {
	if c.Timeout <= 0 {
		return teamVaultTimeout
	}
	return c.Timeout
}
