// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package whoneedsmyhelp

import (
	"context"
	"sort"
)

// sweepLive reads the live fleet and classifies it.
func (e *engine) sweepLive(ctx context.Context) (Sweep, PaneFailure) {
	pmap, failure := weztermPanes(ctx)
	if failure != "" {
		return Sweep{}, failure
	}
	registryNames, regRecords, registryOK := e.readRegistry(ctx)
	var liveIDs map[string]struct{}
	if registryOK {
		liveIDs = make(map[string]struct{}, len(registryNames))
		for sid := range registryNames {
			liveIDs[sid] = struct{}{}
		}
	}
	load := e.loadNeeds(ctx)
	e.storeOK = load.StoreOK
	e.sourceNote = load.SourceNote
	e.storeCarded = load.StoreCarded
	records := load.Records
	known := make(map[string]struct{}, len(records)+1)
	for _, rec := range records {
		known[rec.SessionID] = struct{}{}
	}
	known[e.cfg.SessionID] = struct{}{}
	if registryOK {
		for _, sid := range sortedKeys(registryNames) {
			if _, ok := known[sid]; ok {
				continue
			}
			records = append(records, Record{
				SessionID:   sid,
				Pane:        "",
				PanePresent: true,
				Detail:      "",
				Kind:        "idle",
				TS:          0,
			})
		}
	}
	e.resolveMissingPanes(records, pmap, registryNames)
	quiet := e.quietSessionIDs(records, liveIDs, registryOK)
	live := make([]Record, 0, len(records))
	for _, rec := range records {
		if isLive(rec, pmap, quiet) {
			live = append(live, e.reclassifyIdle(rec))
		}
	}
	causes := e.readCauses()
	return e.build(ctx, pmap, registryNames, regRecords, live, causes), ""
}

// sortedStrings returns a sorted copy of values.
func sortedStrings(values []string) []string {
	out := append([]string(nil), values...)
	sort.Strings(out)
	return out
}
