// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package reset

import (
	"flag"
	"fmt"
	"io"
	"strings"
)

// MainDeps are the entry point's seams.
type MainDeps struct {
	Stdout io.Writer
	Stderr io.Writer
	// SessionID is the caller's session.
	SessionID string
	// ReadState reads a JSON state file, or nil.
	ReadState func(path string) map[string]any
	// WriteState writes a JSON state file.
	WriteState func(path string, data map[string]any) error
	// VaultConfig resolves a vault by name; an error means the lookup failed.
	VaultConfig func(name string) (*VaultConfig, error)
	// Resolve is the subject resolver.
	Resolve func(sid, subject string, explicit bool, cfg VaultConfig) (Resolved, bool)
	// Digest is the sweep-gate digest.
	Digest func(subject, vault string, dry bool) ([]string, error)
	// Revalidate is the ledger re-validation.
	Revalidate func(sid string, dry bool) ([]string, error)
	// Tracked is the tracked-set computation.
	Tracked func(subject, branch, page string, cfg VaultConfig) ([]string, error)
	// StateDir is where worker-manager state lives.
	StateDir func() string
	// Now is the timestamp form.
	Now func() string
}

// Main re-discovers a manager's state from disk. It never deletes.
//
// ⚠️ **Exit 3 means "no subject resolves" — a distinct code, not a generic failure.** The
// caller distinguishes "pass a subject" from "something broke", and collapsing them would
// report a normal, expected state as an error.
func Main(argv []string, deps MainDeps) int {
	fs := flag.NewFlagSet("reset", flag.ContinueOnError)
	fs.SetOutput(deps.Stderr)
	subject := fs.String("subject", "", "goal or topic name")
	source := fs.String("source", "explicit", "explicit or conversation")
	vault := fs.String("vault", "", "vault name")
	session := fs.String("session", deps.SessionID, "session id")
	dry := fs.Bool("dry-run", false, "report only, write nothing")
	if err := fs.Parse(argv); err != nil {
		return 2
	}
	sid := *session
	if sid == "" {
		fmt.Fprintln(deps.Stderr, "error: no session id — pass --session")
		// ⚠️ 1, not 2: Python's `sys.exit("error: …")` exits 1, and SC2 requires the
		// exit codes to match. 2 is argparse's usage-error code, a different arm.
		return 1
	}
	if strings.ContainsAny(sid, `/\`) || strings.Contains(sid, "..") {
		fmt.Fprintln(deps.Stderr, "error: invalid session id")
		return 1
	}

	statePath := deps.StateDir() + "/worker-manager/" + sid + ".json"
	vname := *vault
	if vname == "" {
		if state := deps.ReadState(statePath); state != nil {
			vname, _ = state["vault"].(string)
		}
	}
	var cfg *VaultConfig
	if vname != "" {
		var cfgErr error
		cfg, cfgErr = deps.VaultConfig(vname)
		if cfgErr != nil {
			fmt.Fprintf(deps.Stderr, "error: %v\n", cfgErr)
			return 2
		}
	}
	if cfg == nil {
		label := vname
		if label == "" {
			label = "(none)"
		}
		fmt.Fprintf(deps.Stderr, "error: vault %s not in vault-cli config — pass --vault\n", label)
		return 1
	}

	suffix := ""
	if *dry {
		suffix = " · dry-run"
	}
	fmt.Fprintf(deps.Stdout, "🔄 RESET · session %s · vault %s%s\n", short(sid), cfg.Name, suffix)

	resolved, ok := deps.Resolve(sid, *subject, *source == "explicit", *cfg)
	fmt.Fprintln(deps.Stdout, "1. subject")
	fmt.Fprintln(deps.Stdout, join(resolved.Lines))
	if !ok {
		fmt.Fprintln(deps.Stdout, "❌ No subject resolves. Pass one: /supervisor:reset \"<goal or topic>\"")
		return 3
	}
	fmt.Fprintf(deps.Stdout, "  Subject: %s (from %s) · %s · %s\n",
		resolved.Subject, resolved.Source, resolved.Branch, resolved.Page)
	if !*dry {
		if err := deps.WriteState(statePath, map[string]any{
			"subject": resolved.Subject, "vault": cfg.Name,
			"branch": resolved.Branch, "resolved_at": deps.Now(),
		}); err != nil {
			fmt.Fprintf(deps.Stderr, "error: %v\n", err)
			return 1
		}
	}

	fmt.Fprintln(deps.Stdout, "2. sweep-gate digest")
	if lines, err := deps.Digest(resolved.Subject, cfg.Name, *dry); err != nil {
		fmt.Fprintf(deps.Stderr, "error: %v\n", err)
		return 1
	} else {
		fmt.Fprintln(deps.Stdout, join(lines))
	}
	fmt.Fprintln(deps.Stdout, "3. ledger re-validation")
	if lines, err := deps.Revalidate(sid, *dry); err != nil {
		fmt.Fprintf(deps.Stderr, "error: %v\n", err)
		return 1
	} else {
		fmt.Fprintln(deps.Stdout, join(lines))
	}
	fmt.Fprintln(deps.Stdout, "4. tracked set")
	if lines, err := deps.Tracked(resolved.Subject, resolved.Branch, resolved.Page, *cfg); err != nil {
		fmt.Fprintf(deps.Stderr, "error: %v\n", err)
		return 1
	} else {
		fmt.Fprintln(deps.Stdout, join(lines))
	}
	return 0
}

// short is the first eight characters of a session id.
func short(sid string) string {
	if len(sid) > 8 {
		return sid[:8]
	}
	return sid
}

// join is strings.Join without the import churn.
func join(lines []string) string {
	out := ""
	for index, line := range lines {
		if index > 0 {
			out += "\n"
		}
		out += line
	}
	return out
}
