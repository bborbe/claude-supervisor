// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// StoreItemIDLen is the Python's `STORE_ITEM_ID_LEN`.
const StoreItemIDLen = 32

// Carrier suffixes — the Python's `ASKED_SUFFIX` / `ANSWER_SUFFIX` / `DECLINE_SUFFIX`.
const (
	AskedSuffix   = ".asked.json"
	AnswerSuffix  = ".answer.json"
	DeclineSuffix = ".decline.json"
)

// IsStoreItemID reports whether candidate has the shape the store mints for an item
// id — 32 lowercase hex digits. Shape only: it never asks whether the store holds it.
func IsStoreItemID(candidate string) bool {
	if len(candidate) != StoreItemIDLen {
		return false
	}
	for _, c := range candidate {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// KeeperTag is the Python's `keeper_tag`: the `context` stamp
// `keeper=<tier>/<sid>/<loop> tier=<operator|manager>`.
func KeeperTag(tier, managerSID, fleetState string) string {
	if tier == "" {
		tier = "unknown"
	}
	sid := managerSID
	if sid == "" {
		sid = "-"
	}
	loop := fleetState
	if loop == "" {
		loop = "-"
	}
	tierLabel := "tier=operator"
	if tier == "goal" || tier == "topic" || tier == "fleet" {
		tierLabel = "tier=manager"
	}
	return "keeper=" + tier + "/" + sid + "/" + loop + " " + tierLabel
}

// Headers is the Python's `_headers`: the request headers, carrying the bearer token
// from `ATTENTION_STORE_TOKEN` when one is configured.
func Headers(extra map[string]string) map[string]string {
	headers := make(map[string]string, len(extra)+1)
	for k, v := range extra {
		headers[k] = v
	}
	if token := strings.TrimSpace(os.Getenv("ATTENTION_STORE_TOKEN")); token != "" {
		headers["Authorization"] = "Bearer " + token
	}
	return headers
}

// StateDir is the Python's `STATE_DIR` — `ATTENTION_STATE_DIR`, else
// `~/.claude/state/attention`.
func StateDir() string {
	if value := os.Getenv("ATTENTION_STATE_DIR"); value != "" {
		return value
	}
	return expandHome("~/.claude/state/attention")
}

// CarrierPath is the Python's `_carrier_path`.
func CarrierPath(producerID, suffix string) string {
	return filepath.Join(StateDir(), producerID+suffix)
}

// WriteCarrier writes one carrier atomically. Best-effort: returns false, never panics.
func WriteCarrier(producerID, suffix string, record any) bool {
	if producerID == "" {
		return false
	}
	path := CarrierPath(producerID, suffix)
	tmp := path + "." + itoa(os.Getpid()) + ".tmp"
	if err := os.MkdirAll(StateDir(), 0o755); err != nil {
		return false
	}
	body, err := json.Marshal(record)
	if err != nil {
		return false
	}
	if err := os.WriteFile(tmp, body, 0o600); err != nil {
		_ = os.Remove(tmp)
		return false
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return false
	}
	return true
}

// ReadCarrier returns the carrier's record, or nil when absent, unreadable, or not a
// JSON object — the Python's `read_carrier`.
func ReadCarrier(producerID, suffix string) map[string]any {
	if producerID == "" {
		return nil
	}
	body, err := os.ReadFile(CarrierPath(producerID, suffix))
	if err != nil {
		return nil
	}
	var record map[string]any
	if err := json.Unmarshal(body, &record); err != nil {
		return nil
	}
	return record
}
