// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"strings"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// VaultAPISubjectSource lists a vault's goal and topic pages from the index.
//
// It backs the two armed slug lookups, which need to know whether a page exists
// before they can refuse an arm. Reading the folder instead was the last thing
// keeping the arming path on the filesystem.
type VaultAPISubjectSource struct {
	Client HTTPVaultAPIClient
}

// NewVaultAPISubjectSource wires the index client into the subject lister.
func NewVaultAPISubjectSource(client HTTPVaultAPIClient) sweepgate.SubjectSource {
	return &VaultAPISubjectSource{Client: client}
}

// ListSubjects returns every page name of one kind, without its `.md`.
//
// It asks the index for ONE vault: `/goals` and `/topics` answer every vault the
// instance serves and refuse a `vault` parameter with `unknown_filter`, so the
// filter is applied here on the row's own `vault` field. The lists are small
// (562 goals, 37 topics measured 2026-12-12), so that costs nothing — but it is
// a filter, not a server-side predicate, and it must not be mistaken for one.
func (s *VaultAPISubjectSource) ListSubjects(
	ctx context.Context,
	vaultPath, kind string,
) ([]string, error) {
	vault, err := vaultNameFromPath(ctx, vaultPath)
	if err != nil {
		return nil, err
	}
	if kind != sweepgate.SubjectKindGoal && kind != sweepgate.SubjectKindTopic {
		return nil, errors.Wrapf(ctx, sweepgate.ErrNoSubjectSource, "unknown subject kind %q", kind)
	}
	rows, err := s.Client.ListVault(ctx, kind, vault)
	if err != nil {
		// `/goals` and `/topics` have no vault filter, so ListVault cannot serve
		// them; fall back to the unfiltered list and filter here.
		all, allErr := s.Client.ListAll(ctx, kind)
		if allErr != nil {
			return nil, errors.Wrapf(ctx, allErr, "list %ss of vault %s", kind, vault)
		}
		rows = filterRowsByVault(all, vault)
	}
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		if name := taskNameFromRow(row); name != "" {
			names = append(names, name)
		}
	}
	return names, nil
}

// filterRowsByVault keeps the rows the index reported for one vault.
func filterRowsByVault(rows []VaultAPIRow, vault string) []VaultAPIRow {
	out := make([]VaultAPIRow, 0, len(rows))
	for _, row := range rows {
		if row.Vault == vault {
			out = append(out, row)
		}
	}
	return out
}

// Page returns one page's typed document by its vault-relative path.
//
// Two reads make up the document: the record endpoint for the typed row
// (`status`, `running`/`running_set`, `quiet_check_exempt`) and the `/content`
// route for the body (and a topic's `members`). Every consumer reads a typed
// field; no frontmatter map is carried.
//
// The vault path resolves to a vault name, and that name is sent as the
// request's `?vault=<name>` qualifier: a goal or topic id can exist in more than
// one vault, and an unqualified read of a colliding id is refused by vault-api
// (409 ambiguous_name) rather than served from whichever vault the index
// reached first. The vault path is also still checked for emptiness, which would
// otherwise send an unqualified request.
func (s *VaultAPISubjectSource) Page(
	ctx context.Context,
	vaultPath, relPath string,
) (sweepgate.PageDocument, bool, error) {
	vault, err := vaultNameFromPath(ctx, vaultPath)
	if err != nil {
		return sweepgate.PageDocument{}, false, err
	}
	if strings.TrimSpace(relPath) == "" {
		return sweepgate.PageDocument{}, false, errors.Wrapf(ctx, sweepgate.ErrNoSubjectSource, "page path is empty")
	}
	kind, id, ok := subjectKindAndName(relPath)
	if !ok {
		return sweepgate.PageDocument{}, false, errors.Wrapf(
			ctx, sweepgate.ErrNoSubjectSource, "not a goal or topic page: %q", relPath)
	}
	row, err := s.Client.Row(ctx, kind, id, vault)
	if err != nil {
		return sweepgate.PageDocument{}, false, err
	}
	page, err := s.Client.Page(ctx, kind, id, vault)
	if err != nil {
		return sweepgate.PageDocument{}, false, err
	}
	return sweepgate.PageDocument{
		Status:           row.Status,
		Running:          row.Running,
		RunningSet:       row.RunningSet,
		OperatorFlagged:  FlagLiftsStandDown(row.Status, row.Flag, row.FlagSetBy, row.DeferDate, time.Now()),
		QuietCheckExempt: row.QuietCheckExempt,
		Body:             page.Body,
		Members:          page.Members,
	}, true, nil
}

// subjectKindAndName maps a vault-relative page path to the index's kind and id.
//
// The typed `/content` routes are addressed by kind and id, not by path: a path
// in the request is the thing the typed surface exists to remove.
func subjectKindAndName(relPath string) (kind string, id string, ok bool) {
	clean := strings.TrimSuffix(relPath, ".md")
	for _, candidate := range []struct{ dir, kind string }{
		{"23 Topics/", sweepgate.SubjectKindTopic},
		{"24 Goals/", sweepgate.SubjectKindGoal},
	} {
		if strings.HasPrefix(clean, candidate.dir) {
			return candidate.kind, strings.TrimPrefix(clean, candidate.dir), true
		}
	}
	return "", "", false
}

// compile-time assertion: the index-backed lister also serves subject pages.
var _ sweepgate.SubjectSource = (*VaultAPISubjectSource)(nil)
