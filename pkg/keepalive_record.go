// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"

	"github.com/bborbe/errors"
)

// The record-resume half of the claim pair.
//
// `--claim-resume` takes the claim; `--record-resume` RELEASES it and arms the
// resume cap. A port that takes a claim and never records it leaves the cap
// unarmed, so the same session is resumed again on the next tick — forever. The
// source names that failure for the missing `--subject`: argparse exits 2 and the
// cap silently never arms.
//
// ⚠️ **The two tiers record through DIFFERENT stores, both now in Go.** The
// manager tier records here, on the Go resume ledger; the worker tier records
// through `pkg.RecordWorkerResume` (`worker_keepalive_record.go`), which keeps the
// Python's progress-capped ledger shape. The worker's script-backed adapter is
// gone with the script.

// NewTopicKeepaliveRecordResume builds the MANAGER tier's record adapter.
//
// ⚠️ **A session that does not read LIVE is an error, not a quiet tick.** The
// source refuses to record unless the id reads LIVE, because a refusal means the
// resume it is recording did not take — reporting that as success would arm a cap
// for a resume that never happened.
//
// ⚠️ **`--vault` and `--subject` are required, exactly as on the claim side.** A
// record that cannot resolve the ledger path arms no cap AND releases no claim,
// so the session is re-resumed as soon as the claim's 30-minute TTL expires. The
// same omission as the claim defect, on the other half of the pair.
func NewTopicKeepaliveRecordResume(
	probe SessionLivenessProbe,
) func(ctx context.Context, vaultPath, subject, branch, sessionID string) error {
	return func(ctx context.Context, vaultPath, subject, branch, sessionID string) error {
		if probe == nil {
			return errors.New(ctx, "record-resume has no liveness probe")
		}
		if sessionID == "" {
			return errors.New(ctx, "record-resume needs a session id")
		}
		if vaultPath == "" {
			return errors.New(ctx, "record-resume needs a vault path")
		}
		if subject == "" {
			return errors.New(ctx, "record-resume needs a subject")
		}
		if branch == "" {
			branch = "topic"
		}
		verdict, err := probe(ctx, sessionID)
		if err != nil {
			return errors.Wrapf(ctx, err, "record-resume %s could not probe", sessionID)
		}
		if verdict != SessionVerdictLive {
			return errors.Errorf(ctx, "record-resume %s reads %s, not LIVE — the resume did not take, so the cap must not arm", sessionID, verdict)
		}
		store := NewTopicKeepaliveStore(vaultPath, subject, branch)
		return store.RecordResume(ctx, sessionID)
	}
}
