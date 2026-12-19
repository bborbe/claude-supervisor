// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessionscope

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg"
)

const usageLine = "usage: session-scope.py [-h] --self SELF_ID [--vault VAULT] [--json]\n" +
	"                        [--session SESSION]"

// Options carries the CLI flags plus the injectable ownership override used by
// the parity fixture.
type Options struct {
	SelfID     string
	Vaults     []string
	JSON       bool
	Sessions   []string
	Ownership  *pkg.Ownership
	Probes     pkg.OwnershipProbes
	VaultsRoot string
	// VaultAPI and VaultLister default to the local index when nil.
	VaultAPI    VaultAPI
	VaultLister pkg.VaultLister
}

func usageError(errOut io.Writer, message string) int {
	fmt.Fprintln(errOut, usageLine)
	fmt.Fprintln(errOut, "session-scope.py: error: "+message)
	return 2
}

//nolint:gocognit // faithful port of argparse's option loop
func parseArgs(argv []string, errOut io.Writer) (Options, int, bool) {
	opts := Options{}
	seenSelf := false
	for i := 0; i < len(argv); i++ {
		token := argv[i]
		if token == "-h" || token == "--help" {
			return opts, 0, false
		}
		if token == "--json" {
			opts.JSON = true
			continue
		}
		name, inline, inlineSet := strings.Cut(token, "=")
		var target *string
		switch name {
		case "--self":
			target = &opts.SelfID
		case "--vault", "--session":
			target = nil
		default:
			return opts, usageError(errOut, "unrecognized arguments: "+strings.Join(argv[i:], " ")), false
		}
		value := ""
		if inlineSet {
			value = inline
		} else if i+1 >= len(argv) || strings.HasPrefix(argv[i+1], "-") {
			return opts, usageError(errOut, "argument "+name+": expected one argument"), false
		} else {
			i++
			value = argv[i]
		}
		if target != nil {
			*target = value
			if name == "--self" {
				seenSelf = true
			}
		} else if name == "--vault" {
			opts.Vaults = append(opts.Vaults, value)
		} else {
			opts.Sessions = append(opts.Sessions, value)
		}
	}
	if !seenSelf {
		return opts, usageError(errOut, "the following arguments are required: --self"), false
	}
	return opts, 0, true
}

type sessionOut struct {
	Title string   `json:"title"`
	Kind  string   `json:"kind"`
	Goals []string `json:"goals"`
}

type scopeOut struct {
	SelfGoals  []string                `json:"self_goals"`
	SelfTopics []string                `json:"self_topics"`
	OwnTitles  []string                `json:"own_titles"`
	Reason     string                  `json:"reason"`
	Sessions   map[string][]sessionOut `json:"sessions"`
}

// Run executes the session-scope command.
//
//nolint:gocognit // CLI entry: parse, load, render
func Run(argv []string, opts Options, out, errOut io.Writer) int {
	for _, token := range argv {
		if token == "-h" || token == "--help" {
			fmt.Fprintln(out, usageLine)
			return 0
		}
	}
	parsed, exit, ok := parseArgs(argv, errOut)
	if !ok {
		return exit
	}
	parsed.Ownership, parsed.Probes, parsed.VaultsRoot = opts.Ownership, opts.Probes, opts.VaultsRoot
	parsed.VaultAPI, parsed.VaultLister = opts.VaultAPI, opts.VaultLister
	scope := Load(context.Background(), parsed.SelfID, parsed.Vaults, LoadOptions{
		Probes: parsed.Probes, Ownership: parsed.Ownership, VaultsRoot: parsed.VaultsRoot,
		VaultAPI: parsed.VaultAPI, Vaults: parsed.VaultLister,
	})
	if parsed.JSON {
		body, err := scopeJSON(scope)
		if err != nil {
			fmt.Fprintln(errOut, "session-scope: "+err.Error())
			return 2
		}
		fmt.Fprint(out, body)
		return 0
	}
	if !scope.Resolved() {
		fmt.Fprintf(errOut, "SCOPE  unresolved: %s — every gate emits\n", scope.Reason)
		return 0
	}
	fmt.Fprintf(out, "SCOPE  goals: %d  own titles: %d  sessions: %d\n",
		len(scope.SelfGoals), len(scope.OwnTitles), len(scope.Sessions))
	for _, sessionID := range parsed.Sessions {
		excluded, reason := scope.Exclusion(sessionID, parsed.SelfID)
		if excluded {
			fmt.Fprintf(out, "%s  excluded %s\n", first8(sessionID), reason)
		} else {
			fmt.Fprintf(out, "%s  own\n", first8(sessionID))
		}
	}
	return 0
}

func scopeJSON(scope *Scope) (string, error) {
	render := scopeOut{
		SelfGoals: scope.SelfGoals, SelfTopics: scope.SelfTopics,
		OwnTitles: sortedKeys(scope.OwnTitles), Reason: scope.Reason,
		Sessions: map[string][]sessionOut{},
	}
	if render.SelfGoals == nil {
		render.SelfGoals = []string{}
	}
	if render.SelfTopics == nil {
		render.SelfTopics = []string{}
	}
	for sessionID, entries := range scope.Sessions {
		list := make([]sessionOut, 0, len(entries))
		for _, entry := range entries {
			goals := entry.Goals
			if goals == nil {
				goals = []string{}
			}
			list = append(list, sessionOut{Title: entry.Title, Kind: entry.Kind, Goals: goals})
		}
		render.Sessions[sessionID] = list
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(render); err != nil {
		return "", err
	}
	return buffer.String(), nil
}
