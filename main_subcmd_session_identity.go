// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
)

// `claude-wrapper session-identity` — the plugin's single session-registry reader behind a
// verb, so the Python scripts that loaded `scripts/session-identity.py` by path reach the Go
// `pkg/sessionidentity` instead.
//
// Two views, matching the Python's two functions: the default dict (`read_registry`) and
// `--entries` (`read_registry_entries`, the list shape that preserves two files claiming one
// session id).
func init() {
	registerSubcommand("session-identity", func(argv []string) int {
		return runSessionIdentity(argv, os.Stdout, os.Stderr)
	})
}

// sessionIdentityEntry is one registry record as the Python `read_registry()` dict returns
// it: `{pid, status, name, formerNames, cwd, nameSource, alive}`.
//
// Shape contract, pinned by `main_subcmd_session_identity_test.go`:
//   - `formerNames` is ALWAYS an array — `[]` when the record carries none, never null
//     (the Python built it from `rec.get("formerNames") or []`).
//   - `pid` is `null` when the record carried no integer pid.
//   - `alive` is three-state: `true` (pid occupied and the record's procStart matches),
//     `false` (pid gone or held by another process), `null` (cannot tell — either the pid
//     is occupied without a usable procStart, or the record carried no integer pid).
//     The Python emitted `false` for a missing pid; `pkg/sessionidentity` deliberately
//     models no-pid as cannot-tell, so a caller reads `null` as unknown, never as dead
//     (liveness-oracle.py: `alive is not False`; who-needs-me.py: `alive is True`).
type sessionIdentityEntry struct {
	PID         *int     `json:"pid"`
	Status      string   `json:"status"`
	Name        string   `json:"name"`
	FormerNames []string `json:"formerNames"`
	CWD         string   `json:"cwd"`
	NameSource  string   `json:"nameSource"`
	Alive       *bool    `json:"alive"`
}

// sessionIdentityPayload is the `--json` answer. `ok` is the Python's `None`/`{}`
// distinction: false means the registry could not be read, true with an empty map means it
// was read and holds nothing. Neither `registry` nor `entries` carries `omitempty`: a
// readable empty registry must emit `"registry":{}` / `"entries":[]` so the key is present
// for callers that read or iterate it.
type sessionIdentityPayload struct {
	OK       bool                            `json:"ok"`
	Registry map[string]sessionIdentityEntry `json:"registry"`
	Entries  []sessionIdentityRecord         `json:"entries"`
}

// sessionIdentityRecord is one `--entries` row: the path and the RAW record the file carried.
type sessionIdentityRecord struct {
	Path   string         `json:"path"`
	Record map[string]any `json:"record"`
}

// runSessionIdentity is `session-identity [--dir D] [--entries] [--json]`.
func runSessionIdentity(argv []string, out, errOut io.Writer) int {
	flags := flag.NewFlagSet("session-identity", flag.ContinueOnError)
	flags.SetOutput(errOut)
	dir := flags.String("dir", "", "override the registry directory")
	entries := flags.Bool("entries", false,
		"emit the list shape (path + raw record) instead of the session-id dict")
	_ = flags.Bool("json", false, "emit JSON (the only output mode; accepted for parity)")
	if err := flags.Parse(argv); err != nil {
		return 2
	}

	registry := sessionidentity.NewRegistry(*dir)
	if *entries {
		records, ok := registry.ReadEntries()
		payload := sessionIdentityPayload{OK: ok}
		if ok {
			payload.Entries = make([]sessionIdentityRecord, 0, len(records))
			for _, record := range records {
				payload.Entries = append(payload.Entries, sessionIdentityRecord{
					Path:   record.Path,
					Record: record.Data,
				})
			}
		}
		return writeSessionIdentityJSON(out, errOut, payload)
	}

	read, ok := registry.Read()
	payload := sessionIdentityPayload{OK: ok}
	if ok {
		payload.Registry = make(map[string]sessionIdentityEntry, len(read))
		for sid, entry := range read {
			formerNames := entry.FormerNames
			if formerNames == nil {
				formerNames = []string{}
			}
			var pid *int
			if entry.PID != 0 {
				p := entry.PID
				pid = &p
			}
			payload.Registry[sid] = sessionIdentityEntry{
				PID:         pid,
				Status:      entry.Status,
				Name:        entry.Name,
				FormerNames: formerNames,
				CWD:         entry.CWD,
				NameSource:  entry.NameSource,
				Alive:       entry.Alive,
			}
		}
	}
	return writeSessionIdentityJSON(out, errOut, payload)
}

// writeSessionIdentityJSON emits the payload on stdout. An unreadable registry is `ok:
// false` with exit 0 — the caller reads `ok`, exactly as the Python checked `is None`.
func writeSessionIdentityJSON(out, errOut io.Writer, payload sessionIdentityPayload) int {
	if err := json.NewEncoder(out).Encode(payload); err != nil {
		fmt.Fprintf(errOut, "session-identity: %v\n", err)
		return 1
	}
	return 0
}
