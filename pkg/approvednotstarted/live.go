// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package approvednotstarted

import (
	"context"
	"os"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
	"github.com/bborbe/claude-supervisor/pkg/liveworkers"
	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
)

// ReadLiveRegistry returns the live session records the liveness authority
// reports, or ok=false when the liveness read failed.
//
// The identity registry is always read; an unreadable registry is UNKNOWN, never
// an empty fleet. When the session-heartbeat store answers, its live rows join
// the registry's live entries; when it is unreachable the registry plus the
// headless heartbeat store are the measurement, mirroring liveness-oracle.py's
// degraded fallback. The heartbeatDir argument is accepted for flag parity; the
// liveness authority does not honour that override either.
func ReadLiveRegistry(
	ctx context.Context,
	registryDir string,
	heartbeatDir string,
	now time.Time,
) (fleetboard.Registry, bool) {
	_ = heartbeatDir
	entries, registryOK := sessionidentity.NewRegistry(registryDir).ReadContext(ctx)
	if !registryOK {
		return nil, false
	}
	out := fleetboard.Registry{}
	for sid, entry := range entries {
		if entry.Alive != nil && !*entry.Alive {
			continue
		}
		if sid == "" {
			continue
		}
		out[sid] = fleetboard.RegistryEntry{
			Status: entry.Status,
			Name:   entry.Name,
			Cwd:    entry.CWD,
		}
	}
	base := pkg.SpawnLedgerEndpointBase(os.Getenv("ATTENTION_STORE_URL"))
	rows, err := pkg.NewHeartbeatClient(base, nil).Rows(ctx)
	if err == nil {
		for _, row := range rows {
			if row.SessionID == "" || !row.Live {
				continue
			}
			if _, exists := out[row.SessionID]; !exists {
				out[row.SessionID] = fleetboard.RegistryEntry{Status: row.State}
			}
		}
		return out, true
	}
	stamps, ok := liveworkers.ReadLive(
		liveworkers.HeartbeatDir(),
		time.Duration(liveworkers.TTLSeconds)*time.Second,
		now,
	)
	if ok {
		for _, stamp := range stamps {
			if stamp.State != liveworkers.StateLive || stamp.SessionID == "" {
				continue
			}
			if _, exists := out[stamp.SessionID]; !exists {
				out[stamp.SessionID] = fleetboard.RegistryEntry{}
			}
		}
	}
	if len(out) == 0 {
		return nil, false
	}
	return out, true
}
