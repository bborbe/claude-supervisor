// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"

	"github.com/bborbe/errors"
)

// KeepaliveScriptRunner runs one script and returns its stdout and exit code,
// the shape `runScript` already has. It is a parameter rather than a package
// function so a test can drive the adapter without a script on disk.
//
// ⚠️ It is named for this file because `ScriptRunner` is already taken by the
// open-tab seam in this package, and two types of one name would not compile.
type KeepaliveScriptRunner func(ctx context.Context, args ...string) (string, int, error)

// KeepaliveClaim takes the resume claim for one session of one subject.
//
// ⚠️ **The vault and the subject are not optional, and neither is cosmetic.** The
// claim file's path is derived from both
// (`<state_path(vault, subject, branch)>.<token>.claim`), so a claim taken
// without them cannot be found — or released — by the record that follows. The
// script-backed predecessor required `--vault` and `--subject` for the same
// reason; measured 2026-12-05, every `action=dead-worker` tick logged
// `claim <sid> printed no verdict (exit 2)` 1085 times and no dead worker was
// ever resumed.
type KeepaliveClaim func(ctx context.Context, vaultPath, subject, branch, sessionID string) (bool, error)

// NewTopicKeepaliveClaim builds the topic tier's resume claim over the store the
// decider reads.
//
// It no longer shells out: the claim is an `O_EXCL` file whose name and token
// derivation are now Go's, in one place (`TopicKeepaliveStore`), so the deciding
// probe and the acting step cannot disagree about which file decides the race.
//
// The return is the acting step's answer: true means THIS writer won and may act;
// false means another writer holds a fresh claim.
func NewTopicKeepaliveClaim() KeepaliveClaim {
	return func(
		ctx context.Context,
		vaultPath, subject, branch, sessionID string,
	) (bool, error) {
		if sessionID == "" {
			return false, errors.New(ctx, "keepalive claim needs a session id")
		}
		if vaultPath == "" {
			return false, errors.New(ctx, "keepalive claim needs a vault path")
		}
		if subject == "" {
			return false, errors.New(ctx, "keepalive claim needs a subject")
		}
		if branch == "" {
			branch = "topic"
		}
		refusal := NewTopicKeepaliveStore(vaultPath, subject, branch).TakeClaim(sessionID)
		return refusal == "", nil
	}
}
