// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet

import (
	"bytes"
	"context"
	stderrors "errors"
	"os/exec"
	"strings"
	"time"
)

// WorktreeVerdict is the worktree probe's answer for one session's cwd.
type WorktreeVerdict string

const (
	// WorktreeUnknown means the probe proved nothing — no cwd, or the git call
	// itself failed. It never refuses: an unreadable probe says nothing about
	// whether tracked work is at risk.
	WorktreeUnknown WorktreeVerdict = "unknown"
	// WorktreeNotARepo means the cwd is not a git worktree. It never refuses: a
	// session outside a repo has no tracked work to strand.
	WorktreeNotARepo WorktreeVerdict = "not-a-repo"
	// WorktreeClean means the worktree carries no tracked changes.
	WorktreeClean WorktreeVerdict = "clean"
	// WorktreeDirty means tracked changes exist. Only this verdict refuses.
	WorktreeDirty WorktreeVerdict = "dirty"
)

// worktreeProbeTimeout bounds one `git status`. The Python uses 15 s.
const worktreeProbeTimeout = 15 * time.Second

// WorktreeProbe is `worktree_probe()`: `(verdict, tracked_lines, untracked_count)`
// for the session's own cwd.
//
// `not-a-repo` and `unknown` are distinct answers from `clean`, and neither
// refuses: a session whose cwd is not a git worktree has no tracked work to
// strand, and an unreadable probe proves nothing about one. Only `dirty` refuses.
//
// It returns no error on purpose. Every failure is already a verdict — `unknown`
// — and the caller's contract is to decide on the verdict, not to branch on an
// error beside it. Adding an error would give the same fact two representations
// and let a caller read a failed probe as `clean`.
func WorktreeProbe(ctx context.Context, cwd string) (WorktreeVerdict, []string, int) {
	if cwd == "" {
		return WorktreeUnknown, nil, 0
	}
	runCtx, cancel := context.WithTimeout(ctx, worktreeProbeTimeout)
	defer cancel()
	var out bytes.Buffer
	cmd := exec.CommandContext(runCtx, "git", "-C", cwd, "status", "--porcelain")
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		// A non-zero exit means "not a worktree"; anything else is a probe
		// failure. Collapsing the two would report an unreadable repo as a
		// repo with nothing to strand.
		var exitErr *exec.ExitError
		if stderrors.As(err, &exitErr) {
			return WorktreeNotARepo, nil, 0
		}
		return WorktreeUnknown, nil, 0
	}
	var tracked []string
	untracked := 0
	for _, line := range strings.Split(out.String(), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if strings.HasPrefix(line, "??") {
			untracked++
			continue
		}
		tracked = append(tracked, line)
	}
	if len(tracked) > 0 {
		return WorktreeDirty, tracked, untracked
	}
	return WorktreeClean, tracked, untracked
}
