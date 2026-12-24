// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerapproval

import (
	"context"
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

// Page finds the row by its exact title and reads its record. Two pages with one title are
// an error: neither can be told to be the one meant.
func (v *VaultPages) Page(ctx context.Context, kind, title string) (Page, bool, error) {
	rows, listed := v.rows[kind]
	if !listed {
		var err error
		rows, err = v.Reader.ListVaultFields(ctx, kind, v.Vault, rowFields)
		if err != nil && ctx.Err() == nil {
			// The first read of a cold task list can outlast the client's timeout; the
			// second is answered from the service's warm index.
			rows, err = v.Reader.ListVaultFields(ctx, kind, v.Vault, rowFields)
		}
		if err != nil {
			return Page{}, false, errors.Wrapf(ctx, err, "list %s rows of %s", kind, v.Vault)
		}
		if v.rows == nil {
			v.rows = map[string][]pkg.VaultAPIRow{}
		}
		v.rows[kind] = rows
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
	record, err := v.Reader.Page(ctx, kind, match.ID, v.Vault)
	if err != nil {
		return Page{}, false, errors.Wrapf(ctx, err, "read %s %q", kind, title)
	}
	phase := match.Phase
	if !match.PhaseSet {
		phase = ""
	}
	return Page{
		Path: match.Path, Status: match.Status, Phase: phase,
		OperatorFlagged: match.Flag &&
			(match.FlagSetBy == "operator" || match.FlagSetBy == "legacy"),
		Goals: linkNames(match.Goals), Topics: linkNames(match.Topics), Members: record.Members,
		ApprovedAt: record.Approval.At, ApprovedBy: record.Approval.By,
		ApprovedFor: record.Approval.For, ApprovedForItem: record.Approval.ForItem,
		ConfirmedItems: splitTokens(record.Approval.CriteriaConfirmedItems),
		Body:           record.Body,
	}, true, nil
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

// splitTokens reads a comma-separated list of item hashes.
func splitTokens(value string) []string {
	var tokens []string
	for _, part := range strings.Split(value, ",") {
		if part = strings.TrimSpace(part); part != "" {
			tokens = append(tokens, part)
		}
	}
	return tokens
}
