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
type sessionIdentityEntry struct {
	PID         int      `json:"pid"`
	Status      string   `json:"status"`
	Name        string   `json:"name"`
	FormerNames []string `json:"formerNames"`
	CWD         string   `json:"cwd"`
	NameSource  string   `json:"nameSource"`
	Alive       *bool    `json:"alive"`
}

// sessionIdentityPayload is the `--json` answer. `ok` is the Python's `None`/`{}`
// distinction: false means the registry could not be read, true with an empty map means it
// was read and holds nothing.
type sessionIdentityPayload struct {
	OK       bool                             `json:"ok"`
	Registry map[string]sessionIdentityEntry  `json:"registry,omitempty"`
	Entries  []sessionIdentityRecord          `json:"entries,omitempty"`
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
			payload.Registry[sid] = sessionIdentityEntry{
				PID:         entry.PID,
				Status:      entry.Status,
				Name:        entry.Name,
				FormerNames: entry.FormerNames,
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
