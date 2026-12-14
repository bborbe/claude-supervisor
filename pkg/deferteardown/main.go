// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package deferteardown

import (
	"flag"
	"fmt"
	"io"
	"strings"
	"time"
)

// MainDeps are the entry point's seams.
type MainDeps struct {
	Stdout io.Writer
	Stderr io.Writer
	Env    func(string) string
	Now    func() time.Time
	// ResolveSubject is the subject the session owns, or nil.
	ResolveSubject func(sessionID, vaultRoot string) []string
	// Find and ReadPage back the tree walk. Find takes the vault root because a page path is
	// only resolvable against it: a closure with a hardcoded root resolved nothing and made the
	// whole teardown inert (measured 2026-12-14, every dry-run returned an empty tree).
	Find     func(root, kind, name string) string
	ReadPage func(path string) (map[string]string, string)
	// ListPages enumerates the page names in a kind's directory, for the frontmatter `topics:`
	// scan. Nil disables it.
	ListPages func(root, kind string) []string
	// IsLive is the liveness oracle; the second return says whether it answered.
	IsLive func(sessionID string) (bool, bool)
	// Close closes one session.
	Close func(sessionID string, dryRun bool) (string, string)
}

// stringList is a repeatable string flag.
type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }

func (s *stringList) Set(value string) error {
	*s = append(*s, value)
	return nil
}

// Main runs one subcommand: `time`, `subject` or `close`.
func Main(argv []string, deps MainDeps) int {
	if len(argv) == 0 {
		return 2
	}
	switch argv[0] {
	case "time":
		fs := flag.NewFlagSet("time", flag.ContinueOnError)
		fs.SetOutput(deps.Stderr)
		if err := fs.Parse(argv[1:]); err != nil || fs.NArg() != 1 {
			return 2
		}
		value, reason := ResolveTime(fs.Arg(0), deps.Now())
		if reason != "" {
			_, _ = fmt.Fprintf(deps.Stdout, "past-time\t%s\n", reason)
			return 1
		}
		_, _ = fmt.Fprintln(deps.Stdout, value)
		return 0

	case "subject":
		fs := flag.NewFlagSet("subject", flag.ContinueOnError)
		fs.SetOutput(deps.Stderr)
		session := fs.String("session", deps.Env("CLAUDE_CODE_SESSION_ID"), "the calling session")
		vaultRoot := fs.String("vault-root", "", "the vault root")
		if err := fs.Parse(argv[1:]); err != nil {
			return 2
		}
		if *session == "" {
			_, _ = io.WriteString(deps.Stdout, "no-session\tno --session and no CLAUDE_CODE_SESSION_ID\n")
			return 1
		}
		if deps.ResolveSubject == nil {
			return 1
		}
		hit := deps.ResolveSubject(*session, *vaultRoot)
		if len(hit) == 0 {
			short := *session
			if len(short) > 8 {
				short = short[:8]
			}
			_, _ = fmt.Fprintf(deps.Stdout,
				"unresolved\tsession %s owns no subject — pass a name\n", short)
			return 1
		}
		_, _ = fmt.Fprintln(deps.Stdout, strings.Join(hit, "\t"))
		return 0

	case "close":
		return closeCommand(argv[1:], deps)
	}
	return 2
}

// closeCommand is the `close` subcommand: the tree, its liveness and the teardown report.
func closeCommand(argv []string, deps MainDeps) int {
	fs := flag.NewFlagSet("close", flag.ContinueOnError)
	fs.SetOutput(deps.Stderr)
	subject := fs.String("subject", "", "the subject")
	branch := fs.String("branch", "", "topic, goal or task")
	vaultRoot := fs.String("vault-root", "", "the vault root")
	caller := fs.String("caller", deps.Env("CLAUDE_CODE_SESSION_ID"), "the calling session")
	dryRun := fs.Bool("dry-run", false, "report without closing")
	var keepList stringList
	fs.Var(&keepList, "keep", "page name to leave up — shared with a parent outside this park (repeatable)")
	if err := fs.Parse(argv); err != nil {
		return 2
	}

	keep := map[string]bool{}
	for _, name := range keepList {
		keep[name] = true
	}
	find := func(kind, name string) string { return deps.Find(*vaultRoot, kind, name) }
	var list func(kind string) []string
	if deps.ListPages != nil {
		list = func(kind string) []string { return deps.ListPages(*vaultRoot, kind) }
	}
	tree := BuildTree(*vaultRoot, *branch, *subject, find, deps.ReadPage, list)
	rows := make([]Row, 0, len(tree))
	for _, node := range tree {
		rows = append(rows, Row{
			Kind: node.Tier, Page: node.Page, SessionID: node.SessionID,
			ParentGoals: node.ParentGoals,
		})
	}
	live := map[string]bool{}
	for _, row := range rows {
		if known, answered := deps.IsLive(row.SessionID); answered {
			live[row.SessionID] = known
		}
	}
	results := Teardown(rows, live, *caller, keep, *dryRun, deps.Close)

	suffix := ""
	if *dryRun {
		suffix = " · dry-run"
	}
	_, _ = fmt.Fprintf(deps.Stdout, "🧹 TEARDOWN — %s (%s)%s\n", *subject, *branch, suffix)
	_, _ = io.WriteString(deps.Stdout, "session\ttier\tpage\tresult\tdetail\n")
	for _, r := range results {
		_, _ = fmt.Fprintf(deps.Stdout, "%s\t%s\t%s\t%s\t%s\n",
			r.SessionID, r.Tier, r.Page, r.Verdict, r.Detail)
	}
	idle := 0
	for _, row := range rows {
		if known, answered := live[row.SessionID]; answered && !known {
			idle++
		}
	}
	if idle > 0 {
		_, _ = fmt.Fprintf(deps.Stdout, "not live: %d (untouched)\n", idle)
	}
	callerInTree := false
	for _, row := range rows {
		if row.SessionID == *caller {
			callerInTree = true
		}
	}
	callerWord := "outside tree"
	if callerInTree {
		callerWord = "in tree — closes last"
	}
	up := 0
	for _, r := range results {
		if !Settled(r.Verdict) {
			up++
		}
	}
	blocking := "all closed"
	if up > 0 {
		blocking = fmt.Sprintf("blocking: %d", up)
	}
	_, _ = fmt.Fprintf(deps.Stdout, "caller: %s · %s\n", callerWord, blocking)
	if up > 0 {
		return 1
	}
	return 0
}
