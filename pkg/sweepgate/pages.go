// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"fmt"
)

// PageDocument is one goal or topic page as vault-api serves it: the parsed
// frontmatter, the body after the closing `---` fence, and — for a topic — the
// members its `## Goals` section declares.
//
// Members is served rather than parsed here because vault-api already parses it
// for all three shapes the vault writes, and a second parser in this package is
// the client-side frontmatter parse the typed route exists to remove.
type PageDocument struct {
	Frontmatter map[string]any
	Body        string
	Members     []string
}

// PageReader reads one goal or topic page through vault-api.
//
// An interface, not a concrete client: this package cannot import `pkg` (the
// import runs the other way), so the caller injects the HTTP client. Nil means
// "no reader wired" — a one-shot test that drives a mode without a vault.
type PageReader interface {
	Page(ctx context.Context, kind, id string) (PageDocument, error)
}

// pageOf reads one goal or topic page, returning the zero document when no
// reader is wired or the read fails.
//
// An error collapses to the zero document deliberately. The call sites are a
// table row's checkbox tally and a status label, never a decision, and the
// behaviour matches the file read this replaces: a page that cannot be read
// rendered as "0/0" and "in_progress" before, and a render that aborted on one
// page would drop the whole table.
func pageOf(ctx context.Context, cfg Config, kind, id string) PageDocument {
	if cfg.Pages == nil {
		return PageDocument{}
	}
	doc, err := cfg.Pages.Page(ctx, kind, id)
	if err != nil {
		return PageDocument{}
	}
	return doc
}

// scalarString renders one frontmatter value as the scalar a label needs.
//
// Frontmatter arrives as `map[string]any`, so a value can be a string, a number
// or a bool; `%v` covers all three and an absent key yields "".
func scalarString(value any) string {
	if value == nil {
		return ""
	}
	return fmt.Sprintf("%v", value)
}
