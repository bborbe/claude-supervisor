// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package workerquestion

import (
	"strconv"
	"strings"
	"time"
)

// AnswererKinds are the values the attention reader accepts for `answerer_kind`.
var AnswererKinds = []string{"manager", "operator", "other"}

// The arms that speak for the operator, mirrored from `attention-answer.py`'s `OPERATOR_ARM_*`
// so the marker and the metric agree on who the operator is.
var (
	// OperatorArmExact is the operator's own `--by operator`.
	OperatorArmExact = []string{"operator"}
	// OperatorArmSubstr are the board's own surfaces.
	OperatorArmSubstr = []string{"attention-board"}
	// OperatorArmPrefix is the `attention-next` relay.
	OperatorArmPrefix = []string{"supervisor:attention-next"}
)

// GateAnswererArm is the one non-operator arm whose answer is a MANAGER's, by its own contract.
const GateAnswererArm = "supervisor:gate-answerer"

// AnswerTTL is how long a marker stays readable; the reader (`attention-log.py`'s
// `ANSWER_TTL`) uses the same bound.
const AnswerTTL = 900 * time.Second

// CardTTLGrace keeps the card alive past the poll, so the store cannot reap it while the hook
// is still reading the answer.
const CardTTLGrace = 60 * time.Second

// IsOperatorArm reports whether `arm` names the operator's own answer surface.
//
// Mirrors `attention-answer.py`'s `OPERATOR_ARM_*`, so the marker and the metric agree on who
// the operator is: the board, the operator's own `--by operator`, and the `attention-next`
// relay are the operator's; every other arm is a lower tier.
func IsOperatorArm(arm string) bool {
	for _, exact := range OperatorArmExact {
		if arm == exact {
			return true
		}
	}
	for _, substr := range OperatorArmSubstr {
		if strings.Contains(arm, substr) {
			return true
		}
	}
	for _, prefix := range OperatorArmPrefix {
		if strings.HasPrefix(arm, prefix) {
			return true
		}
	}
	return false
}

// AnswererKindOf is the kind to record for an answer that arrived through `arm`.
//
// `manager` ONLY for the gate answerer, whose own contract says it answers as a manager;
// `operator` for the operator's arms; `other` for anything this router cannot prove.
// ⚠️ **The conservative default is deliberate** — an unknown arm is never counted as a manager,
// because that is the direction that would make the `--by-answerer` reading look better than it
// is.
func AnswererKindOf(arm string) string {
	if IsOperatorArm(arm) {
		return "operator"
	}
	if strings.TrimSpace(arm) == GateAnswererArm {
		return "manager"
	}
	return "other"
}

// MarkerFresh reports whether a marker carries a kind the reader accepts and a live `ts`.
//
// The reader applies the same window and the same future-date rejection; a marker outside it is
// ignored there, so it is safe to replace rather than preserve.
func MarkerFresh(record map[string]any, now time.Time) bool {
	kind, _ := record["answerer_kind"].(string)
	if !isAnswererKind(kind) {
		return false
	}
	ts, ok := epochSeconds(record["ts"])
	if !ok {
		return false
	}
	return !(ts.After(now.Add(60*time.Second)) || now.Sub(ts) > AnswerTTL)
}

// isAnswererKind reports whether kind is one the reader accepts.
func isAnswererKind(kind string) bool {
	for _, known := range AnswererKinds {
		if kind == known {
			return true
		}
	}
	return false
}

// epochSeconds reads a JSON number or numeric string as an instant in seconds since the epoch.
func epochSeconds(value any) (time.Time, bool) {
	switch v := value.(type) {
	case float64:
		return time.Unix(int64(v), int64((v-float64(int64(v)))*1e9)).UTC(), true
	case int64:
		return time.Unix(v, 0).UTC(), true
	case int:
		return time.Unix(int64(v), 0).UTC(), true
	case string:
		if parsed, err := time.Parse(time.RFC3339, v); err == nil {
			return parsed.UTC(), true
		}
		// Python's `float(...)` accepts a numeric string, so a `ts` written as `"1700000000"`
		// reads the same here as it does there.
		seconds, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil {
			return time.Time{}, false
		}
		return time.Unix(int64(seconds), 0).UTC(), true
	default:
		return time.Time{}, false
	}
}

// CardExpiry is the card's deadline: the poll budget plus a grace, as an RFC3339 UTC stamp.
//
// ⚠️ **The `+00:00` suffix is Python's `isoformat`, not Go's `Z`.** Both are valid RFC3339, but
// the store's own writers and this marker are diffed against each other, so the spelling is
// kept identical rather than merely equivalent.
func CardExpiry(ttl time.Duration, now time.Time) string {
	return now.UTC().Add(ttl + CardTTLGrace).Format("2006-01-02T15:04:05.000000-07:00")
}
