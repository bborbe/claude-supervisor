// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// openForeignWorkTimeout bounds the whole owner read. Without it a hung
// vault-cli would keep the row's in-flight claim until the daemon restarts.
const openForeignWorkTimeout = 30 * time.Second

// OpenForeignWork says who a page belongs to and whether a cluster job is on it.
//
// A recorded session id with no transcript here was created somewhere else: by a
// colleague, on another machine, or by a cluster job. The open abandons such an
// id and starts a fresh session, so these are the facts that tell "nobody is on
// it" from "someone else is".
type OpenForeignWork struct {
	// Assignee is the page's `assignee`; empty when it has none.
	Assignee string
	// CurrentUser is vault-cli's configured user.
	CurrentUser string
	// CurrentJob is the page's `current_job`. agent-task-executor writes the job
	// name when it spawns the job and clears it when the job ends.
	CurrentJob string
	// SessionHost is the page's `claude_session_host`: the machine or cluster that
	// created the recorded session. Empty means unknown. It only explains why the
	// id cannot be resumed here and never decides anything.
	SessionHost string
}

// sessionOrigin names where a recorded session was created, for a message.
func sessionOrigin(host string) string {
	if host == "" {
		return "an unknown host"
	}
	return host
}

// assignedElsewhere reports whether the page names an assignee who is not the
// current user. An unknown current user counts as elsewhere: the guard cannot
// show that the page is ours.
func (w OpenForeignWork) assignedElsewhere() bool {
	return w.Assignee != "" && w.Assignee != w.CurrentUser
}

// OpenForeignWorkReader reads a page's OpenForeignWork.
type OpenForeignWorkReader interface {
	Read(ctx context.Context, vault, kind, name string) (OpenForeignWork, error)
}

// vaultCLIForeignWorkReader reads the page through `vault-cli <kind> get`.
//
// ⚠️ It deliberately does not take the values from OpenPage.Fields. Four builders
// fill that map (request, tick, reconcile, subject reader) and none carries
// `assignee` or `current_job`, so a guard on it would silently never fire. The
// read costs four short processes, and only for a row whose recorded id is
// about to be abandoned.
type vaultCLIForeignWorkReader struct {
	runner  CommandRunner
	timeout time.Duration
}

// NewVaultCLIForeignWorkReader returns a reader that runs `vault-cli`.
func NewVaultCLIForeignWorkReader(runner CommandRunner) OpenForeignWorkReader {
	return &vaultCLIForeignWorkReader{runner: runner, timeout: openForeignWorkTimeout}
}

// Read returns the page's owner, its running job and the current user. Any
// failed read is an error, so the caller can refuse rather than guess. The `--`
// keeps a title that starts with a dash from being parsed as an option. The
// session's host is the exception: it only explains, so a failed read of it leaves
// it unknown instead of blocking the open.
func (r *vaultCLIForeignWorkReader) Read(
	ctx context.Context,
	vault, kind, name string,
) (OpenForeignWork, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	assignee, err := r.run(ctx, "--vault", vault, kind, "get", "--", name, "assignee")
	if err != nil {
		return OpenForeignWork{}, err
	}
	job, err := r.run(ctx, "--vault", vault, kind, "get", "--", name, "current_job")
	if err != nil {
		return OpenForeignWork{}, err
	}
	user, err := r.run(ctx, "config", "current-user")
	if err != nil {
		return OpenForeignWork{}, err
	}
	if user == "" {
		// Without the current user "ours" cannot be told from "someone else's".
		return OpenForeignWork{}, errors.Errorf(ctx, "vault-cli config current-user is empty")
	}
	host, err := r.run(ctx, "--vault", vault, kind, "get", "--", name, "claude_session_host")
	if err != nil {
		host = ""
	}
	return OpenForeignWork{
		Assignee: assignee, CurrentUser: user, CurrentJob: job, SessionHost: host,
	}, nil
}

// run executes one vault-cli read as an argv, never a shell.
func (r *vaultCLIForeignWorkReader) run(ctx context.Context, args ...string) (string, error) {
	out, err := r.runner.Run(ctx, "vault-cli", args...)
	if err != nil {
		return "", errors.Wrapf(ctx, err, "vault-cli %s", strings.Join(args, " "))
	}
	return strings.TrimSpace(string(out)), nil
}
