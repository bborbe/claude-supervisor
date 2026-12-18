// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package whoneedsmyhelp

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Record is one attention row, in the shape the Python classifies.
//
// PanePresent keeps the Python's absent/None distinction: str(rec.get("pane"))
// is "None" when the key is absent or null and "" when it is an empty string.
type Record struct {
	SessionID    string
	Pane         string
	PanePresent  bool
	StoreVouched bool
	Kind         string
	State        string
	Detail       string
	Event        string
	ItemID       string
	StoreItemID  string
	Replayed     bool
	TS           float64
	Role         string
	SessionName  string
	Transcript   string
	Cwd          string
	Target       *string
}

// recordJSON is the raw JSON shape decoded into Record.
type recordJSON struct {
	SessionID    string          `json:"session_id"`
	Pane         json.RawMessage `json:"pane"`
	StoreVouched bool            `json:"store_vouched"`
	Kind         string          `json:"kind"`
	State        string          `json:"state"`
	Detail       string          `json:"detail"`
	Event        string          `json:"event"`
	ItemID       string          `json:"item_id"`
	StoreItemID  string          `json:"store_item_id"`
	Replayed     bool            `json:"replayed"`
	TS           json.RawMessage `json:"ts"`
	Role         string          `json:"role"`
	SessionName  string          `json:"session_name"`
	Transcript   string          `json:"transcript"`
	Cwd          string          `json:"cwd"`
	Target       json.RawMessage `json:"target"`
}

// UnmarshalJSON decodes a record the way the Python reads a JSON dict: absent
// fields take their zero value, pane accepts a string or a number, and target
// keeps absent distinct from empty.
func (r *Record) UnmarshalJSON(data []byte) error {
	var raw recordJSON
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*r = Record{
		SessionID:    raw.SessionID,
		StoreVouched: raw.StoreVouched,
		Kind:         raw.Kind,
		State:        raw.State,
		Detail:       raw.Detail,
		Event:        raw.Event,
		ItemID:       raw.ItemID,
		StoreItemID:  raw.StoreItemID,
		Replayed:     raw.Replayed,
		TS:           decodeTS(raw.TS),
		Role:         raw.Role,
		SessionName:  raw.SessionName,
		Transcript:   raw.Transcript,
		Cwd:          raw.Cwd,
		Target:       decodeTarget(raw.Target),
	}
	pane, present, err := decodePane(raw.Pane)
	if err != nil {
		return err
	}
	r.Pane = pane
	r.PanePresent = present
	return nil
}

// decodeTS decodes a numeric timestamp, or 0 when absent or null.
func decodeTS(raw json.RawMessage) float64 {
	if len(raw) == 0 || string(raw) == "null" {
		return 0
	}
	var number json.Number
	if err := json.Unmarshal(raw, &number); err == nil {
		if value, err := number.Float64(); err == nil {
			return value
		}
	}
	return 0
}

// decodeTarget keeps absent/null as nil and a string as its value.
func decodeTarget(raw json.RawMessage) *string {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return &text
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil
	}
	rendered := pyStr(value)
	if pyTruthy(value) {
		return &rendered
	}
	empty := ""
	return &empty
}

// decodePane accepts a string or number pane and records whether it was present.
func decodePane(raw json.RawMessage) (string, bool, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", false, nil
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return text, true, nil
	}
	var number json.Number
	if err := json.Unmarshal(raw, &number); err == nil {
		return number.String(), true, nil
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", false, err
	}
	return pyStr(value), true, nil
}

// pyStr renders a decoded JSON value the way Python's str() does for the
// scalar shapes the writers emit.
func pyStr(value any) string {
	switch typed := value.(type) {
	case nil:
		return "None"
	case bool:
		if typed {
			return "True"
		}
		return "False"
	case string:
		return typed
	case json.Number:
		return typed.String()
	case float64:
		return strconv.FormatFloat(typed, 'g', -1, 64)
	default:
		return fmt.Sprint(value)
	}
}

// paneKey is Python's str(rec.get("pane")): "None" when absent or null.
func (r Record) paneKey() string {
	if !r.PanePresent {
		return "None"
	}
	return r.Pane
}

// paneTruthy is Python's truthiness of rec.get("pane").
func (r Record) paneTruthy() bool {
	return r.PanePresent && r.Pane != ""
}

// StoreItem is one item the attention store returns.
type StoreItem struct {
	ItemID          string          `json:"item_id"`
	DedupKey        string          `json:"dedup_key"`
	ProducerID      string          `json:"producer_id"`
	AnswerMechanism string          `json:"answer_mechanism"`
	Payload         string          `json:"payload"`
	State           string          `json:"state"`
	CreatedAt       json.RawMessage `json:"created_at"`
	Target          json.RawMessage `json:"target"`
}

// targetValue mirrors `item.get("target") is not None` plus the `or ""` fold.
func (s StoreItem) targetValue() *string {
	if len(s.Target) == 0 || string(s.Target) == "null" {
		return nil
	}
	var text string
	if err := json.Unmarshal(s.Target, &text); err == nil {
		return &text
	}
	var value any
	if err := json.Unmarshal(s.Target, &value); err != nil {
		return nil
	}
	if !pyTruthy(value) {
		empty := ""
		return &empty
	}
	rendered := pyStr(value)
	return &rendered
}

// pyTruthy mirrors Python truthiness for decoded JSON values.
func pyTruthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case json.Number:
		number, err := typed.Float64()
		if err != nil {
			return true
		}
		return number != 0
	case float64:
		return typed != 0
	case []any:
		return len(typed) > 0
	case map[string]any:
		return len(typed) > 0
	default:
		return true
	}
}

// asString returns a string field from a decoded JSON map, or "".
func asString(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

// stringsTrimLower mirrors `.strip().lower()` on a possibly-absent value.
func stringsTrimLower(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}
