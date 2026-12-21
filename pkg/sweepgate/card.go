// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// CardBuilder returns the card function a tick takes, so a tick writes the card
// file exactly as the invariant mode would.
//
// InvariantPayload never writes to the process's stderr itself; the writer
// supplied here is the only channel, and it goes to cfg.Logf line by line, never
// to the tick's stdout.
func CardBuilder(cfg Config) CardFunc {
	return func(ctx context.Context, prepared Prepared) ([]byte, error) {
		stderr := newLogWriter(cfg.Logf, "sweep-gate "+cfg.Subject+": ")
		payload, _, err := InvariantPayload(ctx, cfg, prepared, stderr)
		if err != nil {
			return nil, err
		}
		return payload, nil
	}
}

// OpenCards returns EVERY open gate on the attention feed.
//
// It deliberately does not use ReadFeed: that reader collapses the feed to one
// record per session, so a subject holding three open cards would count as one and
// a subject whose card is not its session's preferred item would count as zero.
// The sources, order and fallback rules are identical to ReadFeed; the only
// difference is that nothing is collapsed.
func OpenCards(ctx context.Context, cfg Config) ([]FeedRecord, error) {
	if cfg.cards == nil {
		return readOpenCards(ctx, cfg)
	}
	if !cfg.cards.read {
		cfg.cards.cards, cfg.cards.err = readOpenCards(ctx, cfg)
		cfg.cards.read = true
	}
	return cfg.cards.cards, cfg.cards.err
}

// cardsMemo is one pass's read of the open cards.
//
// Every subject of a pass builds its card from the same list, and rebuilding it
// per subject was the daemon's largest single allocation term: measured
// 2026-12-11 on pid 74020, `OpenCards` was 595 MB cum of a 122 MB/s
// `alloc_space` rate — 24 % of it — while the sweep-gate's own share of CPU was
// 1.78 %. One read per pass is the same list at a ninth of the cost.
type cardsMemo struct {
	read  bool
	cards []FeedRecord
	err   error
}

// readOpenCards is OpenCards without the pass memo.
func readOpenCards(ctx context.Context, cfg Config) ([]FeedRecord, error) {
	index := cfg.eventIndexFor(cfg.eventLogItems())
	events, ordered := index.byItem, index.sorted()
	covered := map[string]bool{}

	items, ok := storeItemsFor(ctx, cfg)
	kept := make([]FeedRecord, 0, len(items))
	if ok {
		for _, item := range items {
			rec, keep := normalizeStoreItem(item, events)
			if !keep {
				continue
			}
			kept = append(kept, rec)
			covered[rec.SessionID] = true
		}
	} else {
		for _, rec := range ordered {
			covered[rec.SessionID] = true
		}
	}
	// The legacy needs are collected BEFORE the slice is made, so the slice is
	// sized for the records it ends up holding: appending them after a slice
	// sized exactly to len(ordered) reallocated the whole 24 MB slice (measured
	// 30.45 MB of a 150 s profile, 2026-12-21).
	legacy := legacyNeedCards(cfg, covered)
	out := make([]FeedRecord, 0, len(ordered)+len(legacy))
	if ok {
		out = append(out, kept...)
		for _, rec := range ordered {
			if rec.Kind == "idle" {
				out = append(out, rec)
			}
		}
	} else {
		for _, rec := range ordered {
			rec.Replayed = true
			out = append(out, rec)
		}
	}
	out = append(out, legacy...)
	gc := GateContext{TaskStatus: taskStatusFromCloser(ctx, cfg)}
	gc.Panes = openPanes(ctx, out, gc)
	return openGateRecords(ctx, out, gc), nil
}

// sortedEvents returns the event-log records in a stable item-id order.
func sortedEvents(events map[string]FeedRecord) []FeedRecord {
	ids := make([]string, 0, len(events))
	for id := range events {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]FeedRecord, 0, len(ids))
	for _, id := range ids {
		out = append(out, events[id])
	}
	return out
}

// legacyNeedCards appends `<sid>.needs.json` for sessions the primary did not
// cover, giving each the identity `needs:<sid>`.
//
// The prefix keeps the synthetic id from colliding with a real item id and from
// matching a subject slug in CardsForSubject's `:`-segment test.
func legacyNeedCards(cfg Config, covered map[string]bool) []FeedRecord {
	records := legacyNeedsFor(cfg)
	out := make([]FeedRecord, 0, len(records))
	for _, rec := range records {
		if covered[rec.SessionID] {
			continue
		}
		rec.ItemID = "needs:" + rec.SessionID
		out = append(out, rec)
		covered[rec.SessionID] = true
	}
	return out
}

// openGateRecords keeps only records IsOpenGate accepts.
func openGateRecords(ctx context.Context, records []FeedRecord, gc GateContext) []FeedRecord {
	out := make([]FeedRecord, 0, len(records))
	for _, rec := range records {
		if IsOpenGate(ctx, rec, gc) {
			out = append(out, rec)
		}
	}
	return out
}

// ManagerSubject returns the subject a producer session manages.
//
// Absent, unreadable or malformed -> ("", false), never a guess: a wrong
// attribution either suppresses a card that is owed or raises one that is not.
func ManagerSubject(ctx context.Context, cfg Config, producerSessionID string) (string, bool) {
	if !safePathComponent(producerSessionID) {
		return "", false
	}
	if cfg.manager != nil {
		return cfg.manager.subject(cfg, producerSessionID)
	}
	return readManagerSubject(cfg, producerSessionID)
}

// readManagerSubject reads one producer's manager record.
func readManagerSubject(cfg Config, producerSessionID string) (string, bool) {
	if !safePathComponent(producerSessionID) {
		return "", false
	}
	raw, err := os.ReadFile(filepath.Join(cfg.WorkerManagerDir, producerSessionID+".json"))
	if err != nil {
		return "", false
	}
	var record struct {
		Subject string `json:"subject"`
	}
	if err := json.Unmarshal(raw, &record); err != nil {
		return "", false
	}
	if record.Subject == "" {
		return "", false
	}
	return record.Subject, true
}

// CardsForSubject returns the cards attributable to a subject, by both signals.
//
// A card is attributable when its producer session is registered as this
// subject's manager, or when its ItemID carries the subject's slug as one of its
// `:`-separated segments. Either signal alone fails one of the pinned cases.
func CardsForSubject(
	ctx context.Context,
	cfg Config,
	subject string,
	cards []FeedRecord,
) []FeedRecord {
	want, err := Slug(ctx, subject)
	if err != nil {
		want = ""
	}
	out := make([]FeedRecord, 0)
	for _, rec := range cards {
		if managed, ok := ManagerSubject(ctx, cfg, rec.SessionID); ok && managed == subject {
			out = append(out, rec)
			continue
		}
		if want != "" && containsSegment(rec.ItemID, want) {
			out = append(out, rec)
		}
	}
	return out
}

// containsSegment reports whether slug is one `:`-separated segment of itemID.
func containsSegment(itemID, slug string) bool {
	for _, segment := range strings.Split(itemID, ":") {
		if segment == slug {
			return true
		}
	}
	return false
}

// SubjectHasManager reports whether any manager registration names this subject.
//
// Declared ownership counts; the registration need not belong to a live session.
// An absent or unreadable registry is false: emit only when an owner exists.
func SubjectHasManager(ctx context.Context, cfg Config, subject string) bool {
	want := strings.TrimSpace(subject)
	if want == "" {
		return false
	}
	if cfg.manager != nil {
		return cfg.manager.hasManagerSubject(cfg, want)
	}
	return subjectHasManagerUncached(cfg, want)
}

// subjectHasManagerUncached is SubjectHasManager without the pass memo.
func subjectHasManagerUncached(cfg Config, want string) bool {
	entries, err := os.ReadDir(cfg.WorkerManagerDir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		sessionID := strings.TrimSuffix(entry.Name(), ".json")
		if managed, ok := readManagerSubject(cfg, sessionID); ok && managed == want {
			return true
		}
	}
	return false
}

// CachedVerdicts reads the audit verdict cached for each of a subject's rows.
//
// An absent or unreadable cache yields an empty map and a nil error: a missing
// cache must never turn every row into "blocked on the operator".
func CachedVerdicts(
	ctx context.Context,
	cfg Config,
	subject string,
) (map[string]string, error) {
	out := map[string]string{}
	slug, err := Slug(ctx, subject)
	if err != nil {
		return out, nil
	}
	raw, err := os.ReadFile(filepath.Join(cfg.PredispatchDir, slug+".verdicts.json"))
	if err != nil {
		return out, nil
	}
	var cache map[string]json.RawMessage
	if err := json.Unmarshal(raw, &cache); err != nil {
		return out, nil
	}
	for name, entry := range cache {
		var value struct {
			Verdict string `json:"verdict"`
		}
		if err := json.Unmarshal(entry, &value); err != nil {
			continue
		}
		out[name] = value.Verdict
	}
	return out, nil
}

// safePathComponent refuses a file-name component that could escape its directory.
func safePathComponent(value string) bool {
	if value == "" || strings.Contains(value, "..") {
		return false
	}
	return !strings.ContainsAny(value, `/\`)
}
