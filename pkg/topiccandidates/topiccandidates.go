// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package topiccandidates selects the topic pages the fleet keep-alive leg's § 1
// must look at.
//
// The leg selected on `claude_session_id` — the exact field the stood-down handover
// clears — so a page it had just handed over dropped out of the population and no
// replacement manager was ever opened for it. This selects on the shared resolver's
// verdict instead (`scripts/owner.py`, the one ownership definition) and never
// re-derives ownership here.
//
// **Population: every topic page whose verdict is not `loop-stopped`.** A deliberate
// stand-down is contractually never re-opened (`docs/session-tiers.md` § Keep-alive),
// and every other state — including `no-session`, which is what a handed-over page
// reads — is a candidate the action ladder decides. `claude_session_id` is never
// consulted: a page that carries none is exactly the page this leg exists to recover.
//
// Output matches the shape `the wrapper's keep-alive tick` § 1 renders: one line per
// candidate, `name<TAB>` followed by the ladder's first two lines, each
// tab-terminated.
//
// ⚠️ Ported from the Python reader this command replaces. Its three surviving edges are
// called,
// never restated: the topics directory through `resolve-folders.py`, each page's
// verdict through `owner.py --subject <name> --vault <vault> --branch topic`, and
// each candidate's ladder head through `topic-keepalive.py`. Those scripts have other
// Go and doc callers and stay; reimplementing any of them here would be a second
// definition of a rule this package exists to stop duplicating.
package topiccandidates

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// RefusedReason is the one reason that removes a page from the population.
// Everything else is the ladder's to decide — this answers "should the leg look at
// it", never "what should it do".
const RefusedReason = "loop-stopped"

// VerdictFunc answers one page's ownership reason. Production reads it from
// `owner.py`; the tests construct it.
type VerdictFunc func(subject string) string

// LadderFunc answers one candidate's ladder head. Production reads it from
// `topic-keepalive.py`; the tests construct it.
type LadderFunc func(subject string) string

// ResolveFunc answers the topics directory and, when it cannot, the one-line reason.
type ResolveFunc func(vault, explicit string) (string, string)

// Wiring is the set of edges this package calls out to.
type Wiring struct {
	Resolve ResolveFunc
	// Bind answers the per-page edges once the vault and directory are known: the
	// Python closes over both, and so must a port that calls the same scripts.
	Bind func(vault, directory string) (VerdictFunc, LadderFunc)
}

// Row is one candidate: the page's name and its ladder head.
type Row struct {
	Name string
	Head string
}

// Candidates returns every topic page the leg must look at, in name order.
func Candidates(vault, directory string, verdict VerdictFunc, ladder LadderFunc) []Row {
	base := topicsDir(vault, directory)
	entries, err := os.ReadDir(base)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".md") || strings.HasPrefix(entry.Name(), ".") {
			// bash `*.md` never matches a dotfile
			continue
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)

	rows := make([]Row, 0, len(names))
	for _, name := range names {
		if _, readErr := os.ReadFile(filepath.Join(base, name)); readErr != nil {
			// an unreadable file fails `grep -q` too
			continue
		}
		subject := strings.TrimSuffix(name, ".md")
		if verdict(subject) == RefusedReason {
			continue
		}
		rows = append(rows, Row{Name: subject, Head: ladder(subject)})
	}
	return rows
}

// topicsDir is `vault` joined with the topics directory, or the directory itself
// when it is absolute.
//
// ⚠️ Python's `Path(vault) / directory` DISCARDS the vault for an absolute
// directory; `filepath.Join` would concatenate instead and find nothing.
func topicsDir(vault, directory string) string {
	if filepath.IsAbs(directory) {
		return directory
	}
	return filepath.Join(vault, directory)
}

// Run is `topic-candidates --vault V [--dir D]`.
func Run(argv []string, out, errOut io.Writer, wiring Wiring) int {
	flags := flag.NewFlagSet("topic-candidates", flag.ContinueOnError)
	flags.SetOutput(errOut)
	vault := flags.String("vault", "", "the vault root (required)")
	directoryFlag := flags.String("dir", "", "topics directory (default: the vault's config)")
	if err := flags.Parse(argv); err != nil {
		return 2
	}
	if *vault == "" {
		fmt.Fprintln(errOut, "topic-candidates: --vault is required")
		return 2
	}

	directory, problem := wiring.Resolve(*vault, *directoryFlag)
	if problem != "" {
		fmt.Fprintln(errOut, "folders: "+problem)
		return 2
	}

	verdict, ladder := wiring.Bind(*vault, directory)
	for _, row := range Candidates(*vault, directory, verdict, ladder) {
		fmt.Fprint(out, row.Name+"\t"+strings.ReplaceAll(row.Head, "\n", "\t")+"\n")
	}
	return 0
}

// DefaultWiring builds the production edges over the given interpreter and scripts
// directory.
func DefaultWiring(pythonBin, scriptsDir string) Wiring {
	return Wiring{
		Resolve: func(vault, explicit string) (string, string) {
			return resolveDirectory(pythonBin, scriptsDir, vault, explicit)
		},
		Bind: func(vault, directory string) (VerdictFunc, LadderFunc) {
			return func(subject string) string {
					return verdictOf(pythonBin, scriptsDir, vault, directory, subject)
				}, func(subject string) string {
					return ladderHead(pythonBin, scriptsDir, vault, directory, subject)
				}
		},
	}
}
