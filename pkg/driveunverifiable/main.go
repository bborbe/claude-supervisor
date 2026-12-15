// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package driveunverifiable

import (
	"encoding/json"
	"flag"
	"io"
	"os"
)

// Exit codes the caller reads.
const (
	// ExitRefused is a read that failed or a payload that cannot be acted on.
	ExitRefused = 2
	// ExitMirrorFailed is a rendered block that could not be mirrored into the digest.
	ExitMirrorFailed = 3
	// MaxActions is how many rows one round acts on.
	MaxActions = 3
)

// Deps are the seams the round needs.
type Deps struct {
	Stdout io.Writer
	Stderr io.Writer
	// Runner runs the ledger and link scripts.
	Runner Runner
	// ResolvePane is the session→pane answer, injected so the ambiguity rule stays testable.
	ResolvePane func(sid string) string
	// PaneText is the pane's screen, or nil when it cannot be read.
	PaneText func(pane string) *string
	// RenderLink is the pane's jump target, or "" when none can be rendered.
	RenderLink func(pane string) string
	// ReadFile and WriteFile are the entry payload's I/O.
	ReadFile  func(path string) ([]byte, error)
	WriteFile func(path string, data []byte) error
}

// Main runs one `handle` round and returns the process exit code.
func Main(argv []string, deps Deps) int {
	fs := flag.NewFlagSet("drive-unverifiable", flag.ContinueOnError)
	fs.SetOutput(deps.Stderr)
	entries := fs.String("entries", "", "this round's merge payload")
	jsonOut := fs.String("json-out", "", "also write the entries back here")
	ledgerScript := fs.String("ledger-script", "", "path to a Python drive-ledger (test override); default runs claude-wrapper drive-ledger read")
	digest := fs.String("digest", "", "also mirror the block into this round's .digest")
	maxActions := fs.Int("max-actions", MaxActions, "rows acted on in one round")
	if err := fs.Parse(argv); err != nil {
		return ExitRefused
	}
	return handle(deps, *entries, *jsonOut, *ledgerScript, *digest, *maxActions)
}

// handle is the round itself.
func handle(deps Deps, entriesPath, jsonOut, ledgerScript, digest string, maxActions int) int {
	ledger, reason := ReadLedger(deps.Runner, ledgerScript)
	if reason != "" {
		_, _ = io.WriteString(deps.Stderr, "drive-unverifiable: "+reason+"\n")
		return ExitRefused
	}

	raw, err := deps.ReadFile(entriesPath)
	if err != nil {
		_, _ = io.WriteString(deps.Stderr, "drive-unverifiable: entries unreadable: "+err.Error()+"\n")
		return ExitRefused
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		_, _ = io.WriteString(deps.Stderr, "drive-unverifiable: entries unreadable: "+err.Error()+"\n")
		return ExitRefused
	}
	rows := mapSlice(payload, "entries")
	if rows == nil {
		_, _ = io.WriteString(deps.Stderr,
			"drive-unverifiable: entries payload carries no `entries` list -- nothing acted on\n")
		return ExitRefused
	}

	roundTag := mapString(payload, "round")
	acted, held, deduped := Plan(
		rows, ledger, roundTag, deps.ResolvePane, deps.PaneText, deps.RenderLink, maxActions,
	)
	// The deduped slice is what the merge payload must carry: a session appearing twice makes
	// `drive-ledger.py merge` refuse the whole round's write.
	payload["entries"] = toAnySlice(deduped)

	if jsonOut != "" {
		encoded, err := json.MarshalIndent(payload, "", "  ")
		if err == nil {
			_ = deps.WriteFile(jsonOut, append(encoded, '\n'))
		}
	}

	block := Render(acted, held, maxActions)
	// ⚠️ Print BEFORE the mirror: a failed digest write must never take the block the agent
	// pastes out of stdout with it. The write's failure is then reported by its own exit.
	_, _ = io.WriteString(deps.Stdout, block+"\n")
	if digest != "" {
		if _, err := WriteDigest(digest, block); err != nil {
			_, _ = io.WriteString(deps.Stderr,
				"drive-unverifiable: digest not mirrored: "+err.Error()+"\n")
			return ExitMirrorFailed
		}
	}
	return 0
}

// toAnySlice widens the entry maps for the JSON payload.
func toAnySlice(rows []map[string]any) []any {
	out := make([]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, row)
	}
	return out
}

// ReadFileDefault is `os.ReadFile`, the production value for `Deps.ReadFile`.
func ReadFileDefault(path string) ([]byte, error) { return os.ReadFile(path) }

// WriteFileDefault is `os.WriteFile` at 0o644, the production value for `Deps.WriteFile`.
func WriteFileDefault(path string, data []byte) error { return os.WriteFile(path, data, 0o644) }
