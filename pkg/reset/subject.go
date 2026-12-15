// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package reset

import (
	"regexp"
	"strings"
)

// Candidate is one subject the resolver will try.
type Candidate struct {
	Source  string
	Subject string
}

// Resolved is the chosen subject and the report lines.
type Resolved struct {
	Subject string
	Branch  string
	Page    string
	Source  string
	Lines   []string
}

// SubjectDeps are the four reads the resolver needs.
type SubjectDeps struct {
	// Explicit is the operator's --subject, when given.
	Explicit     string
	ExplicitFrom string
	// SessionSubject is the worker-manager state file's subject, when it matches the vault.
	SessionSubject string
	// PaneName is the session's name, already read from the pid file.
	PaneName string
	// Held is the subject the `last-*` file holds — REPORTED, never a candidate.
	Held      string
	HeldLabel string
	// VaultName names the vault, for the fallback `last-<vault>.json` label.
	VaultName string
	// PageFor resolves a subject to its page.
	PageFor func(subject string) (branch, page string)
}

// leadingNoise strips the prefix a WezTerm title carries before the subject.
// Python's `\w` is Unicode-aware, so the class is spelled out.
var leadingNoise = regexp.MustCompile(`^[^\p{L}\p{N}_\[]+`)

// ResolveSubject picks the first candidate that names a real page.
//
// ⚠️ **The `last-*` file is READ for its held subject but is NEVER a candidate.** The line
// says `skipped … reset never reads it`, and that is deliberate: the last file records what
// the PREVIOUS run chose, so treating it as a candidate would make reset self-perpetuating —
// it would keep resetting whatever it reset last time rather than what the session is on.
//
// ⚠️ **A candidate that misses is reported as `miss`, one that is skipped after a winner as
// `unused`.** Both are printed, so the operator can see the order the resolver tried rather
// than only what it picked.
func ResolveSubject(deps SubjectDeps) (Resolved, bool) {
	var candidates []Candidate
	if deps.Explicit != "" {
		candidates = append(candidates, Candidate{Source: deps.ExplicitFrom, Subject: deps.Explicit})
	}
	if deps.SessionSubject != "" {
		candidates = append(candidates, Candidate{Source: "session", Subject: deps.SessionSubject})
	}
	if name := strings.TrimSpace(leadingNoise.ReplaceAllString(deps.PaneName, "")); name != "" {
		candidates = append(candidates, Candidate{Source: "name", Subject: name})
	}

	result := Resolved{}
	chosen := false
	for _, candidate := range candidates {
		branch, page := deps.PageFor(candidate.Subject)
		switch {
		case !chosen && page != "":
			chosen = true
			// ⚠️ Assign the FIELDS, never the struct: `result = Resolved{...}` would reset
			// `Lines` and silently drop every `miss` line already recorded — the operator
			// would see what was chosen and not what was tried first.
			result.Subject, result.Branch = candidate.Subject, branch
			result.Page, result.Source = page, candidate.Source
			result.Lines = append(result.Lines,
				"  used     "+candidate.Source+": "+candidate.Subject)
		case !chosen:
			result.Lines = append(result.Lines,
				"  miss     "+candidate.Source+": "+candidate.Subject+" (no goal/topic page)")
		default:
			result.Lines = append(result.Lines,
				"  unused   "+candidate.Source+": "+candidate.Subject)
		}
	}

	held := deps.Held
	if held == "" {
		held = "nothing"
	}
	label := deps.HeldLabel
	if label == "" {
		label = "last-" + deps.VaultName + ".json"
	}
	result.Lines = append(result.Lines,
		"  skipped  "+label+" (holds: "+held+") — reset never reads it")
	return result, chosen
}
