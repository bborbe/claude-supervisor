// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package notifygate

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"github.com/bborbe/errors"
)

// GatesKey is the one key the stdin payload must carry.
const GatesKey = "gates"

// GateFields are the three keys every gate must carry, checked in this order.
//
// ⚠️ `session` is the BLOCKED session, not the escalating one — it is the only key that
// resolves the store item, so a gate without it loses cross-layer de-dup.
var GateFields = []string{"owner", "text", "session"}

// ParseGates reads the sweep's stdin payload.
//
// ⚠️ **A missing `gates` key is refused, never read as an empty sweep.** `{"gates": []}` is how
// a caller says "this sweep raised nothing"; a payload with no key at all is a typo, and reading
// it as empty would prune every open gate the ledger holds — the gates would then re-raise as
// first-sight forever. That distinction is the reason this is five refusals and not one.
//
// Every refusal carries the Python's own text, because the commands tell the manager to surface
// this message: a raw Go error would be surfaced *instead of* a fix, on a one-liner a manager
// types by hand.
func ParseGates(ctx context.Context, stdin []byte) ([]Gate, error) {
	decoder := json.NewDecoder(strings.NewReader(string(stdin)))
	decoder.UseNumber()
	var payload any
	if err := decoder.Decode(&payload); err != nil {
		return nil, errors.Errorf(ctx, "notify-gate: stdin is not valid JSON: %v", err)
	}
	object, isObject := payload.(map[string]any)
	if !isObject {
		return nil, errors.Errorf(
			ctx,
			"notify-gate: stdin must be an object with a `gates` list, got %s -- the call is "+
				`'{"gates": [{"owner": "...", "text": "..."}]}'`,
			pythonTypeName(payload),
		)
	}
	rawGates, present := object[GatesKey]
	if !present {
		return nil, errors.Errorf(
			ctx,
			"notify-gate: stdin has no `gates` key. Pass an explicit {\"gates\": []} for a "+
				"clean sweep -- a missing key is a typo, and reading it as empty would "+
				"silently prune every open gate.",
		)
	}
	list, isList := rawGates.([]any)
	if !isList {
		return nil, errors.Errorf(
			ctx, "notify-gate: `gates` must be a list, got %s", pythonTypeName(rawGates))
	}
	gates := make([]Gate, 0, len(list))
	for _, entry := range list {
		gateObject, isGate := entry.(map[string]any)
		if !isGate {
			return nil, errors.Errorf(
				ctx, "notify-gate: each gate must be an object, got %s: %s",
				pythonTypeName(entry), pythonJSONValue(entry),
			)
		}
		for _, field := range GateFields {
			if isTruthy(gateObject[field]) {
				continue
			}
			return nil, errors.Errorf(
				ctx,
				"notify-gate: a gate is missing `%s`: %s -- each gate needs "+
					`{"owner": "...", "text": "...", "session": "..."}, where `+"`session` is the "+
					"BLOCKED session and not the escalating one. It is the only key that "+
					"resolves the store item, so without it the gate loses cross-layer dedup.",
				field, pythonJSONValue(entry),
			)
		}
		gates = append(gates, Gate{
			Owner:   pythonDisplay(gateObject["owner"]),
			Text:    pythonDisplay(gateObject["text"]),
			Session: pythonDisplay(gateObject["session"]),
		})
	}
	return gates, nil
}

// pythonJSONValue renders one decoded value the way `json.dumps` rendered it, with keys sorted
// the way `sort_keys=True` would.
//
// ⚠️ **Key ORDER is a known divergence, recorded rather than hidden.** The Python dumped the
// parsed dict, which preserves the INPUT's key order; a Go map has none, so this sorts. The two
// agree whenever the caller's keys are already alphabetical (`owner`, `session`, `text`), and
// differ in order otherwise — the message's prefix, which is what a manager greps, is identical
// either way.
func pythonJSONValue(value any) string {
	switch typed := value.(type) {
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, key := range keys {
			parts = append(parts, quotePython(key)+": "+pythonJSONValue(typed[key]))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case []any:
		parts := make([]string, 0, len(typed))
		for _, item := range typed {
			parts = append(parts, pythonJSONValue(item))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case string:
		return quotePython(typed)
	case nil:
		return "null"
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case json.Number:
		return typed.String()
	default:
		return "null"
	}
}

// quotePython renders a string as a JSON string literal, ignoring the encoder error (a Go string
// is always encodable).
func quotePython(value string) string {
	rendered, err := pythonJSONString(context.Background(), value)
	if err != nil {
		return `""`
	}
	return rendered
}
