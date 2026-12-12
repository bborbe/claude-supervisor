// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionanswer

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/bborbe/errors"
)

// The `attempt` verb: record what this arm observed about a delivery it attempted.

// PostAttempt records what this arm observed about the delivery attempt.
//
// ⚠️ Called AFTER the delivery step, never at answer time. An attempt is a fact about the
// carrier: recording it where the answer is recorded would make every answer read as
// attempted, which is the defect the delivery trail exists to close. The store stamps
// `attempted_at` from its own clock, so an arm cannot date its own attempt.
func PostAttempt(ctx context.Context, cfg Config, itemID, carrier, outcome string) error {
	body, err := json.Marshal(map[string]string{"carrier": carrier, "outcome": outcome})
	if err != nil {
		return errors.Wrap(ctx, err, "marshal attempt body")
	}
	request, err := newJSONRequest(ctx, cfg.StoreURL+"/api/1.0/attention/"+itemID+"/attempt", body)
	if err != nil {
		return err
	}
	return doJSON(cfg, request, nil)
}

// MirrorKnown reports whether the event log has ever named this id — open OR closed.
//
// ⚠️ The attempt leg must not ask for a still-open gate. By the time a delivery is reported
// the card has usually ALREADY CLOSED — the session's next turn clears it — so requiring an
// open gate there would re-raise a failure for a delivery that succeeded. "The log knows
// this id" does not depend on card state, and still separates a mirror from a store id: the
// two id spaces are disjoint, so a store id is never in the log.
func MirrorKnown(stateDir, itemID string) bool {
	if stateDir == "" {
		return false
	}
	paths, err := filepath.Glob(filepath.Join(stateDir, "*.events.jsonl"))
	if err != nil {
		return false
	}
	for _, path := range paths {
		handle, openErr := os.Open(path)
		if openErr != nil {
			continue
		}
		scanner := bufio.NewScanner(handle)
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for scanner.Scan() {
			line := scanner.Bytes()
			if len(line) == 0 {
				continue
			}
			var record struct {
				ItemID string `json:"item_id"`
			}
			if json.Unmarshal(line, &record) != nil {
				continue
			}
			if record.ItemID == itemID {
				_ = handle.Close()
				return true
			}
		}
		_ = handle.Close()
	}
	return false
}

// CmdAttempt records the outcome of a delivery this arm attempted.
//
// The outcome is refused rather than defaulted, on the same reasoning `--decision` carries:
// a default of `delivered` would record a success nobody observed, `failed` a failure nobody
// observed, and both would be indistinguishable downstream from a real measurement.
func CmdAttempt(
	ctx context.Context,
	cfg Config,
	stateDir, itemID, carrier, outcome string,
	out io.Writer,
) int {
	if outcome != "delivered" && outcome != "failed" {
		_, _ = fmt.Fprintf(out, "REFUSED: --outcome must be delivered or failed, got '%s'\n", outcome)
		return 1
	}
	if err := PostAttempt(ctx, cfg, itemID, carrier, outcome); err != nil {
		var status *StatusError
		// ⚠️ A 404 alone does NOT mean "mirror". Against a store older than
		// attention-controller v0.30.0 the `/attempt` endpoint does not exist, and that is a
		// missing endpoint, not a failed delivery — swallowing every 404 would delete that
		// documented signal and mislabel it as a mirror card.
		if !asStatus(err, &status) || status.Code != 404 || !MirrorKnown(stateDir, itemID) {
			return storeFailure(ctx, cfg, err, out)
		}
		// A mirror card has no store record, so there is no attempt trail to append to.
		// Reporting that as a failure would turn a delivery that DID happen into a failed
		// attempt — the command runs this step unconditionally after every delivery.
		_, _ = fmt.Fprintf(out,
			"ATTEMPT: %s %s by %s (mirror card — no store record, nothing recorded)\n",
			itemID, outcome, carrier)
		return 0
	}
	_, _ = fmt.Fprintf(out, "ATTEMPT: %s %s by %s\n", itemID, outcome, carrier)
	return 0
}
