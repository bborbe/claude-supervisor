// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerapproval

import (
	"testing"
	"time"
)

func TestCardFromItem(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	open := map[string]any{
		"state":      "open",
		"created_at": "2026-12-29T10:00:00Z",
		"expires_at": "2026-12-30T10:00:00Z",
	}
	with := func(extra map[string]any) map[string]any {
		item := map[string]any{}
		for key, value := range open {
			item[key] = value
		}
		for key, value := range extra {
			if value == nil {
				delete(item, key)
				continue
			}
			item[key] = value
		}
		return item
	}
	answer := func(kind, value, answerer string) map[string]any {
		body := map[string]any{"kind": kind}
		if value != "" {
			body["value"] = value
		}
		if answerer != "" {
			body["answerer"] = answerer
		}
		return map[string]any{
			"state": "answered", "answered_at": "2026-12-29T11:00:00Z", "answer": body,
		}
	}
	cases := []struct {
		name string
		item map[string]any
		want Card
	}{
		{"open card waits", with(nil), Card{}},
		{"open card past its deadline expired", with(map[string]any{
			"expires_at": "2026-12-29T11:59:59Z",
		}), Card{Expired: true}},
		{"open card with no deadline expires 24 h after creation", with(map[string]any{
			"expires_at": nil, "created_at": "2026-12-28T11:59:59Z",
		}), Card{Expired: true}},
		{"open card with no deadline inside 24 h waits", with(map[string]any{
			"expires_at": nil, "created_at": "2026-12-28T12:00:01Z",
		}), Card{}},
		{"reopened after a failed delivery waits", with(map[string]any{
			"answer_delivery": "failed_returned", "answered_at": "2026-12-29T11:00:00Z",
			"answer": map[string]any{"kind": "option", "value": "confirm", "answerer": "operator"},
		}), Card{}},
		{"operator confirms", answer("option", "confirm", "operator"),
			Card{Answered: "confirm"}},
		{"operator chooses another option", answer("option", "not now", "operator"),
			Card{Answered: "not now"}},
		{"operator answer with no answerer is the operator's", answer("option", "confirm", ""),
			Card{Answered: "confirm"}},
		{"manager's answer is never a confirmation", answer("option", "confirm", "manager"),
			Card{ByManager: true}},
		{"dismissed card declined", answer("skip", "", "operator"), Card{Declined: true}},
		{"hidden card declined", answer("hidden", "", "operator"), Card{Declined: true}},
		{"closed with no answer expired", map[string]any{"state": "closed"}, Card{Expired: true}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := cardFromItem(c.item, now); got != c.want {
				t.Fatalf("cardFromItem() = %+v, want %+v", got, c.want)
			}
		})
	}
}
