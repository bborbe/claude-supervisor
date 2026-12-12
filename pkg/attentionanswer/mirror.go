// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionanswer

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
)

// MirrorGate is the producing session and the card kind of an event-log-only card.
type MirrorGate struct {
	// SessionID is the session that minted the card.
	SessionID string
	// Kind is the record's kind — a `permission` card must never be treated as a message.
	Kind string
}

// mirrorRecord is the slice of an event-log line the fold reads.
type mirrorRecord struct {
	ItemID    string          `json:"item_id"`
	Type      string          `json:"type"`
	Kind      string          `json:"kind"`
	SessionID string          `json:"session_id"`
	ClosedBy  json.RawMessage `json:"closed_by"`
}

// MirrorGateFor returns the gate for an EVENT-LOG-only card that is still open, and whether
// such a card exists.
//
// ⚠️ **A Stop-hook mirror card is not in the store.** The hook mints a card for a closer and
// writes it to the event log; the store never carries it. So the item lookup 404s on a
// mirror's id, and without this fallback that 404 escapes before any TARGET line is printed —
// the operator's approve reaches nobody and the session keeps waiting.
//
// ⚠️ **This is a SUPERSET of what the board offers, deliberately.** The board applies further
// gates that exclude exactly the record this branch exists for: a Stop-sourced closer panel is
// `event: "Stop"`, `kind: "question"` and a *rendered panel*, which the board filters out as a
// card that raises no ask. A mirror card IS that panel, so narrowing this to the board's class
// would make the branch answer nothing. The gates that do matter are enforced here: the card
// must be open, and the caller must refuse a `permission` kind as laundering.
//
// ⚠️ **The log is FOLDED, not scanned for a first match.** A record is a live card only when
// an `open` line names it and no `close` line does anywhere. The test is order-independent —
// any close wins, in any file. That matches the board's own fold and inherits its limitation:
// `item_id` is a hash of the ask, so a byte-identical ask re-parked after its card closed
// appends a second `open` for the same id, and any-close-wins then refuses a live card. The
// two surfaces agree, so this is consistent rather than novel — but it is a real edge. A
// first-match scan would be worse: it would route an answer for a card that closed, and the
// store path has a compare-and-set for exactly that, while the mirror path has none.
func MirrorGateFor(stateDir, itemID string) (MirrorGate, bool) {
	if stateDir == "" || itemID == "" {
		return MirrorGate{}, false
	}
	paths, err := filepath.Glob(filepath.Join(stateDir, "*.events.jsonl"))
	if err != nil {
		return MirrorGate{}, false
	}
	var opened *mirrorRecord
	closed := false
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
			var record mirrorRecord
			// A torn final line is expected, not fatal.
			if json.Unmarshal(line, &record) != nil {
				continue
			}
			if record.ItemID != itemID {
				continue
			}
			if record.ClosedBy != nil && string(record.ClosedBy) != "null" {
				closed = true
			} else if record.Type == "open" {
				copied := record
				opened = &copied
			}
		}
		_ = handle.Close()
	}
	if opened == nil || closed {
		return MirrorGate{}, false
	}
	return MirrorGate{SessionID: opened.SessionID, Kind: opened.Kind}, true
}
