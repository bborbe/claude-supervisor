// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package notifygate

import (
	"context"
	"fmt"
	"io"
	"sort"
	"time"
)

// RoundInput is one sweep with every source injected, so the orchestration is assertable with no
// wezterm, no store and no network.
type RoundInput struct {
	Gates []Gate
	// Ledger is the layer's ledger, already loaded.
	Ledger map[string]Entry
	// Me is the escalating session id, read BEFORE the stamp lookup because the lookup needs it.
	Me string
	// Holds is the explicit hold store.
	Holds map[string]any
	// Panes is the pane listing; nil means the read FAILED.
	Panes []Pane
	// HoldWindow is the role map's Hold window; nil means unavailable.
	HoldWindow *int
	// Registry maps session name to session id, for the pane join.
	Registry map[string]string
	// Items is the store's open items; ItemsOK false means the store was unreachable.
	Items   []Item
	ItemsOK bool
	// RefreshItems re-reads the store once for the unresolved/ambiguous re-classification.
	RefreshItems func(ctx context.Context) ([]Item, bool)
	// Notify is the resolved publish target.
	Notify Notify
	// Now is the round's clock.
	Now time.Time
	// Commit persists the ledger.
	Commit func(ctx context.Context, ledger map[string]Entry, open []string, updates map[string]Entry, me string) (map[string]Entry, error)
	// Publish sends one message.
	Publish func(ctx context.Context, message string) (string, error)
	// Stamp marks the store item escalated by this session; a non-empty return is the reason.
	Stamp func(ctx context.Context, itemID, sessionID string) string
}

// RunRound is `publish_round`.
//
// ⚠️ **The order is the behaviour.** Holds run BEFORE the store read and independently of it,
// because a hold is local operator policy that must apply even when the store is unreachable —
// unlike cross-layer de-dup, which needs the store and degrades without it. The store is read once,
// then re-read once for the re-classification, because a gate's item can be created after the
// snapshot. And the commit runs even when a later publish fails, so an earlier delivery is not
// re-sent next sweep.
func RunRound(ctx context.Context, in RoundInput, out io.Writer) (map[string]Entry, error) {
	current := make(map[string]Gate, len(in.Gates))
	for _, gate := range in.Gates {
		current[GateKey(gate.Owner, gate.Text)] = gate
	}

	lookup := RegistryLookup(in.Registry)
	held := map[string]Gate{}
	holdReadFailed := false
	for key, gate := range current {
		switch IsHeld(gate.Session, in.Holds, InHoldWindow(gate.Session, in.HoldWindow, in.Panes, lookup)) {
		case HoldUnreadable:
			// A FAILED Hold-window read must not silence the gate.
			holdReadFailed = true
		case Held:
			held[key] = gate
			delete(current, key)
		}
	}
	if holdReadFailed {
		_, _ = fmt.Fprintln(out, "notify-gate: `wezterm cli list` unreadable -- the Hold window could not be checked; gates are escalated WITHOUT hold-window suppression")
	}

	buckets := GateBuckets{ItemIDs: map[string]string{}, Suppressed: map[string]Stamp{}, AmbiguousCounts: map[string]int{}}
	if in.ItemsOK {
		buckets = ClassifyGates(in.Items, current, in.Me)
	} else {
		_, _ = fmt.Fprintf(out, "notify-gate: attention store unreachable at %s -- escalating WITHOUT cross-layer de-dup; a gate another layer already raised will be sent again\n", in.Notify.BaseURL)
	}

	// Re-read ONCE and RE-CLASSIFY: a gate can move between the two buckets in either direction.
	if len(buckets.Unresolved) > 0 || len(buckets.Ambiguous) > 0 {
		if in.RefreshItems != nil {
			if refreshed, ok := in.RefreshItems(ctx); ok {
				for key := range buckets.Suppressed {
					delete(current, key)
				}
				buckets = ClassifyGates(refreshed, current, in.Me)
			}
		}
	}
	for key := range buckets.Suppressed {
		delete(current, key)
	}

	var due []string
	for key := range current {
		var entryPtr *Entry
		if entry, exists := in.Ledger[key]; exists {
			entryPtr = &entry
		}
		isDue, err := Decide(ctx, entryPtr, in.Now)
		if err != nil {
			return in.Ledger, err
		}
		if isDue {
			due = append(due, key)
		}
	}
	sort.Strings(due)

	for key, stamp := range buckets.Suppressed {
		_, _ = fmt.Fprintf(out, "notify-gate: skipping '%s' -- already escalated by session %s (item %s)\n",
			Truncate(Normalise(currentText(in.Gates, key)), 60), stamp.SessionID, OrUnknown(stamp.ItemID))
	}
	for _, gate := range held {
		_, _ = fmt.Fprintf(out, "notify-gate: HELD '%s' -- session %s carries an operator hold; not published\n",
			Truncate(Normalise(gate.Text), 60), Truncate(Normalise(gate.Session), 8))
	}
	for _, key := range buckets.Ambiguous {
		_, _ = fmt.Fprintf(out, "notify-gate: ambiguous '%s' -- session %s holds %d open item(s) and the tiebreak could not pick one; cross-layer de-dup is NOT in force for this gate\n",
			Truncate(Normalise(currentText(in.Gates, key)), 60), Normalise(currentSession(in.Gates, key)), buckets.AmbiguousCounts[key])
	}
	for _, key := range buckets.Unresolved {
		_, _ = fmt.Fprintf(out, "notify-gate: unresolved '%s' -- no open store item for session %s; cross-layer de-dup is NOT in force for this gate\n",
			Truncate(Normalise(currentText(in.Gates, key)), 60), Normalise(currentSession(in.Gates, key)))
	}
	if in.Me == "" && (len(buckets.Suppressed) > 0 || len(due) > 0) {
		_, _ = fmt.Fprintln(out, "notify-gate: CLAUDE_CODE_SESSION_ID unset -- escalating WITHOUT a stamp; a duplicate of this gate will not be suppressed")
	}

	open := make([]string, 0, len(current))
	for key := range current {
		open = append(open, key)
	}
	if len(due) == 0 {
		kept, err := in.Commit(ctx, in.Ledger, open, map[string]Entry{}, in.Me)
		if err != nil {
			return kept, err
		}
		_, _ = fmt.Fprintf(out, "notify-gate: %d open, %d suppressed%s, 0 due\n",
			len(current)+len(buckets.Suppressed), len(buckets.Suppressed),
			LossTail(len(buckets.Unresolved), len(buckets.Ambiguous)))
		return kept, nil
	}

	updates := map[string]Entry{}
	delivered := make([]string, 0, len(due))
	var publishErr error
	for _, key := range due {
		gate := current[key]
		if _, err := in.Publish(ctx, RenderMessage(gate)); err != nil {
			publishErr = err
			break
		}
		previous, exists := in.Ledger[key]
		deliveries, firstRaised := 1, FormatTime(in.Now)
		if exists {
			deliveries, firstRaised = previous.Deliveries+1, previous.FirstRaisedAt
		}
		updates[key] = Entry{
			Deliveries:     deliveries,
			EscalatedBy:    in.Me,
			FirstRaisedAt:  firstRaised,
			LastDeliveryAt: FormatTime(in.Now),
			Owner:          Normalise(gate.Owner),
			Text:           Normalise(gate.Text),
		}
		// Stamped AFTER a successful publish: a stamp for a gate that failed to send would
		// suppress the other layer's attempt to raise it.
		if in.Me != "" && buckets.ItemIDs[key] != "" && in.Stamp != nil {
			if failure := in.Stamp(ctx, buckets.ItemIDs[key], in.Me); failure != "" {
				_, _ = fmt.Fprintf(out, "notify-gate: could not stamp '%s' -- %s\n", Truncate(Normalise(gate.Text), 60), failure)
			}
		}
		delivered = append(delivered, fmt.Sprintf("%s (%d/%d)", gate.Owner, deliveries, MaxDeliveries))
	}
	kept, commitErr := in.Commit(ctx, in.Ledger, open, updates, in.Me)
	if publishErr != nil {
		return kept, publishErr
	}
	if commitErr != nil {
		return kept, commitErr
	}
	_, _ = fmt.Fprintf(out, "notify-gate: env=%s type=%s delivered %d%s -- %s\n",
		in.Notify.Env, in.Notify.Type, len(delivered),
		LossTail(len(buckets.Unresolved), len(buckets.Ambiguous)), JoinDelivered(delivered))
	return kept, nil
}

// currentText returns the gate text for a key, from the round's own gate list.
func currentText(gates []Gate, key string) string {
	for _, gate := range gates {
		if GateKey(gate.Owner, gate.Text) == key {
			return gate.Text
		}
	}
	return ""
}

// currentSession returns the gate's subject session for a key.
func currentSession(gates []Gate, key string) string {
	for _, gate := range gates {
		if GateKey(gate.Owner, gate.Text) == key {
			return gate.Session
		}
	}
	return ""
}
