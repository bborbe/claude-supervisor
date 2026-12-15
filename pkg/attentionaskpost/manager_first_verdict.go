// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost

// DefaultRoundSeconds is the Python's `DEFAULT_ROUND_SECONDS`.
const DefaultRoundSeconds = 900

// fleetUnowned / fleetUnknown mirror the Python's `FLEET_UNOWNED` / `FLEET_UNKNOWN`.
var (
	fleetUnowned = map[string]bool{"UNARMED": true, "STOPPED": true, "EXITED": true}
	fleetUnknown = map[string]bool{"INVALID": true}
)

// ManagerFirstVerdictInput is the pure input to ManagerFirstVerdict.
type ManagerFirstVerdictInput struct {
	IsWorker     bool
	OperatorOnly bool
	Declined     bool
	Answered     bool
	AskedAt      *float64
	RoundSeconds float64
	Now          float64
	Tier         string
	ManagerSID   string
	FleetState   string
}

// ManagerFirstVerdict returns (accept, reason) for one post — the Python's
// `manager_first_verdict`. Pure: no IO, no clock read.
//
// `accept=false` means refuse and route; `reason` names the cause.
//
// ⚠️ UNKNOWN NEVER LICENCES A POST. An unreadable tier, an unreadable fleet state and
// a missing record all refuse.
func ManagerFirstVerdict(in ManagerFirstVerdictInput) (bool, string) {
	if !in.IsWorker {
		return true, "not-a-worker"
	}
	if in.OperatorOnly {
		return true, "operator-only-by-form"
	}
	if in.Declined {
		return true, "manager-declined"
	}
	// (c) no manager above is live.
	if in.Tier == "fleet" && fleetUnowned[in.FleetState] {
		return true, "no-manager-live"
	}
	// Unknown is not absence: it does not licence a post.
	if in.Tier == "" || in.Tier == "unknown" {
		return false, "manager-unknown"
	}
	if in.Tier == "fleet" && (in.FleetState == "" || fleetUnknown[in.FleetState]) {
		return false, "manager-liveness-unknown"
	}
	// (d) a manager exists but did not answer within one of its rounds.
	if in.AskedAt != nil {
		if in.Answered {
			return false, "manager-answered"
		}
		round := in.RoundSeconds
		if round == 0 {
			round = DefaultRoundSeconds
		}
		if (in.Now - *in.AskedAt) >= round {
			return true, "manager-silent-one-round"
		}
		return false, "manager-asked-not-yet-a-round"
	}
	// A live manager exists and has not been asked yet.
	tier := in.Tier
	if tier == "" {
		tier = "unknown"
	}
	return false, "manager-live:" + tier
}
