// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"strings"
)

// confirmFreshLiveness re-checks ONE session's liveness immediately before an
// act.
//
// The per-tick oracle snapshot only selects candidates: a session that read
// ABSENT when the snapshot was taken may be LIVE by the time the act runs, and
// resuming onto a live session starts a second writer. want is the verdict the
// act needs — SessionVerdictAbsent for a resume, SessionVerdictLive for a
// restart. Any other fresh verdict (LIVE when ABSENT is wanted, UNKNOWN,
// AMBIGUOUS, MALFORMED, or a probe error) withholds the act and returns the
// skip effect the procedure reports. A nil probe skips the check (tests and
// callers with no probe); the wiring MUST set it.
func confirmFreshLiveness(
	ctx context.Context,
	probe SessionLivenessProbe,
	sessionID string,
	want string,
) (bool, *KeepaliveEffect) {
	if probe == nil {
		return true, nil
	}
	verdict, err := probe(ctx, sessionID)
	if err != nil || verdict == "" {
		verdict = SessionVerdictUnknown
	}
	if verdict == want {
		return true, nil
	}
	if verdict == SessionVerdictLive && want == SessionVerdictAbsent {
		return false, &KeepaliveEffect{
			Result:    KeepaliveResultKept,
			SessionID: sessionID,
			Reason:    "fresh-live",
		}
	}
	return false, &KeepaliveEffect{
		Result:    KeepaliveResultSkipped,
		SessionID: sessionID,
		Reason:    "fresh-" + strings.ToLower(verdict),
	}
}
