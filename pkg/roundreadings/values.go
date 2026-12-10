// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package roundreadings

import "fmt"

// The JSON value helpers every reader shares. They live in one file so a later
// reader cannot grow a second, subtly different notion of "absent".

// asString reads a JSON value as a string, mapping absent and null to "".
func asString(value interface{}) string {
	switch typed := value.(type) {
	case string:
		return typed
	case nil:
		return ""
	default:
		return fmt.Sprint(typed)
	}
}

// asNumber reads a JSON number, rejecting strings and absent values — a `ts` that
// is not a number cannot order two records.
func asNumber(value interface{}) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	default:
		return 0, false
	}
}

// asRows returns a JSON array's object elements, dropping anything that is not an
// object — the input is JSON from another process and one bad row must not take
// the whole reading down.
func asRows(value interface{}) []map[string]interface{} {
	rows, ok := value.([]interface{})
	if !ok {
		return nil
	}
	out := make([]map[string]interface{}, 0, len(rows))
	for _, row := range rows {
		fields, ok := row.(map[string]interface{})
		if !ok {
			continue
		}
		out = append(out, fields)
	}
	return out
}
