// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package notifygate

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/bborbe/errors"
)

// LedgerPath is where one layer's cadence ledger lives.
//
// ⚠️ **The ledger is PER LAYER, and that is load-bearing rather than tidy.** The two manager
// layers see different slices of the world: `fleet-loop` drops every gate whose owning
// manager is live, so its sweep is deliberately a subset. A shared ledger would let the
// fleet's sweep prune a worker-owned gate (absent from *its* list), after which the worker's
// next sweep would see that gate as first-sight and republish it with a fresh count — so a
// gate that stays open would re-notify on every fleet tick, forever, instead of at most
// MaxDeliveries times. Scoping the file to the layer makes "absent from this sweep" mean
// "cleared *for this layer*", the only reading that is true of a partial view.
//
// ⚠️ The layer is necessary and NOT sufficient: `--layer worker` is not one manager, it is
// every topic manager in the fleet, all pointed at this one file. The per-MANAGER half lives
// on each entry as `escalatedBy` and is enforced in OwnedByThisSweep.
func LedgerPath(layer string) string {
	if override := os.Getenv("SUPERVISOR_GATE_STATE"); override != "" {
		return override
	}
	return filepath.Join(serviceStateDir("gate-notifications-" + layer + ".json"))
}

// serviceStateDir is this service's own state root for name, honouring XDG_STATE_HOME
// exactly as the Python scripts do, so the daemon and the scripts never read different
// trees.
func serviceStateDir(name string) string {
	if base := os.Getenv("XDG_STATE_HOME"); base != "" {
		return filepath.Join(base, "claude-supervisor", name)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".local", "state", "claude-supervisor", name)
}

// LoadLedger reads one layer's ledger. An unreadable ledger reads as empty, never fatal.
//
// The file is rewritten every sweep, so a write truncated by a dying process would otherwise
// make every later run die on a JSON traceback — turning one bad write into the permanent
// loss of gate notifications. The same holds for a file that parses but is not a mapping, and
// for entries of the wrong shape.
//
// ⚠️ An IO/permission failure is a DIFFERENT thing and is returned: it will block the WRITE
// as well, so reading it as empty would re-raise every gate on every sweep forever.
func LoadLedger(ctx context.Context, path string) (map[string]Entry, error) {
	data, readErr := os.ReadFile(path) // #nosec G304 -- the ledger path is operator config.
	if readErr != nil {
		if os.IsNotExist(readErr) {
			return map[string]Entry{}, nil
		}
		return nil, errors.Wrapf(ctx, readErr, "cannot read %s", path)
	}
	var raw map[string]json.RawMessage
	if unmarshalErr := json.Unmarshal(data, &raw); unmarshalErr != nil {
		// A truncated or corrupt ledger self-heals: every gate re-raises once and the next
		// commit rewrites the file. Reading it as empty is right here.
		return map[string]Entry{}, nil
	}
	ledger := make(map[string]Entry, len(raw))
	for key, body := range raw {
		var entry Entry
		if entryErr := json.Unmarshal(body, &entry); entryErr != nil {
			// A shape-malformed entry is dropped, not fatal — same reason as ValidEntry.
			continue
		}
		if !ValidEntry(ctx, entry) {
			continue
		}
		ledger[key] = entry
	}
	return ledger, nil
}

// EnsureStateDir creates the ledger's directory if it has one.
//
// A bare filename — `SUPERVISOR_GATE_STATE=gate.json`, which the override permits — has no
// directory part, and `os.MkdirAll("")` errors rather than no-opping.
func EnsureStateDir(ctx context.Context, path string) error {
	directory := filepath.Dir(path)
	if directory == "" || directory == "." {
		return nil
	}
	if err := os.MkdirAll(directory, 0o750); err != nil {
		return errors.Wrapf(ctx, err, "cannot create %s", directory)
	}
	return nil
}

// LockLedger serialises the read-modify-write WITHIN a layer, not across layers.
//
// Since the ledger is per layer the two layers hold different files and cannot contend at
// all. The lock is still load-bearing for two overlapping sweeps of the SAME layer — a
// ScheduleWakeup round re-entering while the previous one is still publishing — where the
// later writer would otherwise read a file that predates the earlier writer's commit, losing
// one side's delivery count and re-notifying that gate later.
//
// The caller closes the returned file to release the lock; hold it for the whole round so the
// read, the publishes and the commit form one critical section rather than three.
func LockLedger(ctx context.Context, path string) (*os.File, error) {
	if err := EnsureStateDir(ctx, path); err != nil {
		return nil, err
	}
	handle, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_APPEND, 0o600) // #nosec G304 -- operator config.
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "cannot lock %s.lock", path)
	}
	if lockErr := flockExclusive(handle); lockErr != nil {
		_ = handle.Close()
		return nil, errors.Wrapf(ctx, lockErr, "cannot lock %s.lock", path)
	}
	return handle, nil
}

// OwnedByThisSweep reports whether this sweep's manager is the one that escalated `entry`.
//
// This is what makes the prune scoped to a MANAGER rather than to a layer. Without it a
// manager whose sweep raised nothing published `{"gates": []}`, `current` came out empty, and
// the commit dropped EVERY entry in the file — including gates owned by other managers, which
// then re-notified as first-sight.
//
// ⚠️ An entry with no `escalatedBy` predates the field, so its owner is unknown — and unknown
// is NOT this sweep's. It is kept, which is both the conservative direction and the migration
// path: the entry is adopted the moment its own manager publishes it again (the update carries
// `escalatedBy`), and only then does it become prunable. The same reading covers
// `escalatedBy: ""`, written by a sweep that ran with no identity: a blank is not a wildcard
// matching a later blank, so two identity-less managers never prune each other.
func OwnedByThisSweep(entry Entry, me string) bool {
	return me != "" && entry.EscalatedBy == me
}

// Commit keeps only identities still open AND owned by this sweep, then applies updates.
//
// `open` is this sweep's own gate identities — the Python's `current` dict, of which only the
// keys are ever read.
//
// Pruning falls out of `kept`: a gate that cleared is absent from `open`, so its count is
// dropped and a later re-raise starts fresh. The OwnedByThisSweep half is what keeps "absent
// from MY sweep" from reading as "cleared" for a gate another manager raised.
//
// ⚠️ The loop runs over `ledger` rather than over `open`, and that is load-bearing rather than
// stylistic: iterating `open` can only ever keep keys THIS sweep published, so an empty sweep
// would drop the whole file no matter what the ownership test said. A foreign entry is
// precisely one that is absent from `open`, so it has to be reachable from the ledger side.
//
// `me` is passed rather than read from the environment so the identity is decided in one place
// instead of at each write, and so a caller cannot commit against an identity it did not
// escalate with.
func Commit(
	ctx context.Context,
	path string,
	ledger map[string]Entry,
	open []string,
	updates map[string]Entry,
	me string,
) (map[string]Entry, error) {
	current := make(map[string]struct{}, len(open))
	for _, key := range open {
		current[key] = struct{}{}
	}
	kept := make(map[string]Entry, len(ledger)+len(updates))
	for key, entry := range ledger {
		if _, stillOpen := current[key]; stillOpen || !OwnedByThisSweep(entry, me) {
			kept[key] = entry
		}
	}
	for key, entry := range updates {
		kept[key] = entry
	}
	if err := EnsureStateDir(ctx, path); err != nil {
		return nil, err
	}
	payload, err := marshalLedger(ctx, kept)
	if err != nil {
		return nil, err
	}
	// Written through a temp file and renamed, so no reader ever sees a half-written ledger
	// even if this process dies mid-dump.
	tmp := path + ".tmp"
	if writeErr := os.WriteFile(tmp, payload, 0o600); writeErr != nil {
		return nil, errors.Wrapf(ctx, writeErr, "cannot write %s", tmp)
	}
	if renameErr := os.Rename(tmp, path); renameErr != nil {
		return nil, errors.Wrapf(ctx, renameErr, "cannot replace %s", path)
	}
	return kept, nil
}

// marshalLedger renders the ledger the way `json.dump(..., indent=2, sort_keys=True)` did.
//
// ⚠️ Three details the hash-free reader still needs: Go's encoder escapes `<`, `>` and `&` for
// HTML safety where Python does not, it appends a newline the Python did not, and map keys are
// sorted by Go already. A gate text carrying `<` would otherwise be rewritten on every write.
func marshalLedger(ctx context.Context, kept map[string]Entry) ([]byte, error) {
	buffer := &bytes.Buffer{}
	encoder := json.NewEncoder(buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(kept); err != nil {
		return nil, errors.Wrap(ctx, err, "marshal ledger")
	}
	return bytes.TrimSuffix(buffer.Bytes(), []byte("\n")), nil
}
