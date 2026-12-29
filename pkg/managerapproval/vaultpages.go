// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerapproval

import (
	"context"
	"slices"
	"strings"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
)

// VaultReader is the part of the vault-api client this package reads.
type VaultReader interface {
	ListVaultFields(
		ctx context.Context, kind, vault string, fields []string,
	) ([]pkg.VaultAPIRow, error)
	Page(ctx context.Context, kind, id, vault string) (pkg.VaultAPIPage, error)
}

// rowFields are the row fields a decision needs; the task list is large, so it is narrowed.
var rowFields = []string{
	"id", "title", "path", "vault", "status", "phase", "phase_set",
	"flag", "flag_set_by", "goals", "topics",
}

// VaultPages reads pages of one vault from vault-api, listing each kind at most once.
type VaultPages struct {
	Reader VaultReader
	Vault  string
	rows   map[string][]pkg.VaultAPIRow
}

// list returns every row of one kind, reading it once.
func (v *VaultPages) list(ctx context.Context, kind string) ([]pkg.VaultAPIRow, error) {
	if rows, listed := v.rows[kind]; listed {
		return rows, nil
	}
	rows, err := v.Reader.ListVaultFields(ctx, kind, v.Vault, rowFields)
	if err != nil && ctx.Err() == nil {
		// The first read of a cold task list can outlast the client's timeout; the
		// second is answered from the service's warm index.
		rows, err = v.Reader.ListVaultFields(ctx, kind, v.Vault, rowFields)
	}
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "list %s rows of %s", kind, v.Vault)
	}
	if v.rows == nil {
		v.rows = map[string][]pkg.VaultAPIRow{}
	}
	v.rows[kind] = rows
	return rows, nil
}

// Page finds the row by its exact title and reads its record. Two pages with one title are
// an error: neither can be told to be the one meant.
func (v *VaultPages) Page(ctx context.Context, kind, title string) (Page, bool, error) {
	rows, err := v.list(ctx, kind)
	if err != nil {
		return Page{}, false, err
	}
	var match *pkg.VaultAPIRow
	for index := range rows {
		if rows[index].Title != title {
			continue
		}
		if match != nil {
			return Page{}, false, errors.Errorf(ctx, "two %s pages are named %q", kind, title)
		}
		match = &rows[index]
	}
	if match == nil {
		return Page{}, false, nil
	}
	page, err := v.read(ctx, kind, *match)
	return page, err == nil, err
}

// closedStatus are the statuses in which a page covers nothing any more.
var closedStatus = map[string]bool{"completed": true, "aborted": true}

// Started returns the open pages below a subject that have left the approval inbox: tasks
// of a goal, and goals and direct tasks of a topic. members are the rows the topic
// page itself declares.
func (v *VaultPages) Started(
	ctx context.Context, subjectKind, subject string, members []string,
) ([]Page, error) {
	kinds := []string{"task"}
	if subjectKind == "topic" {
		kinds = append(kinds, "goal")
	}
	var pages []Page
	for _, kind := range kinds {
		rows, err := v.list(ctx, kind)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			parents := row.Goals
			if subjectKind == "topic" {
				parents = row.Topics
			}
			below := slices.Contains(linkNames(parents), subject) ||
				slices.Contains(members, row.Title)
			if !below || !row.PhaseSet || row.Phase == "todo" || closedStatus[row.Status] {
				continue
			}
			page, err := v.read(ctx, kind, row)
			if err != nil {
				return nil, err
			}
			pages = append(pages, page)
		}
	}
	return pages, nil
}

func (v *VaultPages) read(ctx context.Context, kind string, row pkg.VaultAPIRow) (Page, error) {
	record, err := v.Reader.Page(ctx, kind, row.ID, v.Vault)
	if err != nil {
		return Page{}, errors.Wrapf(ctx, err, "read %s %q", kind, row.Title)
	}
	phase := row.Phase
	if !row.PhaseSet {
		phase = ""
	}
	return Page{
		Path: row.Path, Status: row.Status, Phase: phase,
		OperatorFlagged: row.Flag &&
			(row.FlagSetBy == "operator" || row.FlagSetBy == "legacy"),
		Goals: linkNames(row.Goals), Topics: linkNames(row.Topics), Members: record.Members,
		ApprovedAt: record.Approval.At, ApprovedBy: record.Approval.By,
		ApprovedFor: record.Approval.For, ApprovedForItem: record.Approval.ForItem,
		ConfirmedItems: splitTokens(record.Frontmatter["criteria_confirmed_items"]),
		ConfirmCard:    frontmatterString(record.Frontmatter["criteria_confirm_card"]),
		DeclinedKey:    frontmatterString(record.Frontmatter["criteria_declined_key"]),
		Body:           record.Body,
	}, nil
}

// splitTokens reads a comma-joined string or a YAML list of strings.
func splitTokens(value any) []string {
	switch typed := value.(type) {
	case string:
		var tokens []string
		for _, token := range strings.Split(typed, ",") {
			if token = strings.TrimSpace(token); token != "" {
				tokens = append(tokens, token)
			}
		}
		return tokens
	case []any:
		var tokens []string
		for _, entry := range typed {
			if token := frontmatterString(entry); token != "" {
				tokens = append(tokens, token)
			}
		}
		return tokens
	}
	return nil
}

// frontmatterString reads one frontmatter scalar as a string.
func frontmatterString(value any) string {
	if typed, ok := value.(string); ok {
		return strings.TrimSpace(typed)
	}
	return ""
}

// linkNames turns parent entries into page titles. vault-api serves them as written in
// the page: `[[Name]]`, possibly with an alias or a heading.
func linkNames(entries []string) []string {
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := strings.TrimSpace(entry)
		name = strings.TrimSuffix(strings.TrimPrefix(name, "[["), "]]")
		name, _, _ = strings.Cut(name, "|")
		name, _, _ = strings.Cut(name, "#")
		if name = strings.TrimSpace(name); name != "" {
			names = append(names, name)
		}
	}
	return names
}
