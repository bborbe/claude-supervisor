// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"strings"

	"github.com/bborbe/errors"
)

// NewParkEventRepark re-arms one due watch after its task was resumed:
//
//	park-event register --repark --event <slug> --recheck <instant> --session <member> --task <task> --vault <vault>
//
// ⚠️ **The re-check instant is caller-computed.** `register --recheck` refuses
// an empty value, and `--repark` sets the instant unconditionally — the old
// instant is in the past, and keeping it would leave the watch due so `due`
// re-fired it every round. The tick moves the watch forward by the park
// threshold (`parkevent.ThresholdSeconds`).
//
// ⚠️ **`--vault` is required on the tick's call.** `--repark` advances every
// member task's `defer_date` through `vault-cli task set`, and without a vault
// name that write falls through to vault-cli's default vault — a task write to
// the wrong vault, or a non-zero exit after the store record was already
// written. The vault is resolved by the caller, the same first-hit scan the
// resume uses.
func NewParkEventRepark(
	run KeepaliveScriptRunner,
	recheck func() string,
	vaultName func(ctx context.Context, task string) (string, error),
) func(ctx context.Context, slug string, session string, task string) error {
	return func(ctx context.Context, slug string, session string, task string) error {
		if run == nil {
			return errors.New(ctx, "park-event repark has no script runner")
		}
		if vaultName == nil {
			return errors.New(ctx, "park-event repark has no vault resolver")
		}
		vault, err := vaultName(ctx, task)
		if err != nil {
			return errors.Wrapf(ctx, err, "resolve vault for %q failed", task)
		}
		output, code, runErr := run(ctx,
			"register", "--repark",
			"--event", slug,
			"--recheck", recheck(),
			"--session", session,
			"--task", task,
			"--vault", vault,
		)
		if runErr != nil {
			return errors.Wrapf(ctx, runErr, "park-event register --repark %s failed", slug)
		}
		if code != 0 {
			return errors.Errorf(ctx, "park-event register --repark %s exited %d: %s",
				slug, code, strings.TrimSpace(output))
		}
		return nil
	}
}
