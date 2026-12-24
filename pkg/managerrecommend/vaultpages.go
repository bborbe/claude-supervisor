// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerrecommend

import (
	"context"
	stderrors "errors"
	"net"
	"strings"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
)

// isTimeout reports whether err is a timeout: the vault-api client's timeout sentinel,
// a deadline, or a net timeout.
func isTimeout(err error) bool {
	if stderrors.Is(err, pkg.ErrVaultAPITimeout) || stderrors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return stderrors.As(err, &netErr) && netErr.Timeout()
}

// VaultReader is the part of the vault-api client this package reads.
type VaultReader interface {
	ListVaultFields(
		ctx context.Context, kind, vault string, fields []string,
	) ([]pkg.VaultAPIRow, error)
	Page(ctx context.Context, kind, id, vault string) (pkg.VaultAPIPage, error)
}

// rowFields are the row fields a decision needs; the task list is large, so it is narrowed.
var rowFields = []string{
	"id", "title", "path", "vault", "status", "phase", "phase_raw", "phase_set",
	"flag", "flag_set_by", "approved_at", "goals", "topics",
	"defer_date", "defer_date_raw", "defer_date_invalid",
	"blocked_by", "blocked_by_scalar", "blocked_by_raw",
}

// VaultPages reads pages of one vault from vault-api, listing each kind at most once.
type VaultPages struct {
	Reader VaultReader
	Vault  string
	rows   map[string][]pkg.VaultAPIRow
}

// Tasks returns every task row as a Page, without its body.
func (v *VaultPages) Tasks(ctx context.Context) ([]Page, error) {
	rows, err := v.list(ctx, "task")
	if err != nil {
		return nil, err
	}
	result := make([]Page, 0, len(rows))
	for index := range rows {
		result = append(result, pageFromRow(rows[index]))
	}
	return result, nil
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
	record, err := v.Reader.Page(ctx, kind, match.ID, v.Vault)
	if err != nil {
		return Page{}, false, errors.Wrapf(ctx, err, "read %s %q", kind, title)
	}
	page := pageFromRow(*match)
	page.Body = record.Body
	page.Members = record.Members
	return page, true, nil
}

func (v *VaultPages) list(ctx context.Context, kind string) ([]pkg.VaultAPIRow, error) {
	if v.rows == nil {
		v.rows = map[string][]pkg.VaultAPIRow{}
	}
	if rows, listed := v.rows[kind]; listed {
		return rows, nil
	}
	rows, err := v.Reader.ListVaultFields(ctx, kind, v.Vault, rowFields)
	if err != nil && ctx.Err() == nil && isTimeout(err) {
		// The first read of a cold task list can outlast the client's timeout; the
		// second is answered from the service's warm index. Any other error (400, 5xx,
		// transport) is returned at once rather than doubling the load.
		rows, err = v.Reader.ListVaultFields(ctx, kind, v.Vault, rowFields)
	}
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "list %s rows of %s", kind, v.Vault)
	}
	v.rows[kind] = rows
	return rows, nil
}

func pageFromRow(row pkg.VaultAPIRow) Page {
	phase := row.Phase
	if !row.PhaseSet {
		phase = ""
	}
	// PhaseRaw carries the page's `phase:` verbatim when vault-api could not normalise
	// it; the page's own value wins over the projected one.
	if row.PhaseRaw != "" {
		phase = row.PhaseRaw
	}
	page := Page{
		Title:  row.Title,
		Status: row.Status, Phase: phase, PhaseSet: row.PhaseSet,
		OperatorFlagged: row.Flag && (row.FlagSetBy == "operator" || row.FlagSetBy == "legacy"),
		ApprovedAt:      row.ApprovedAt,
		Goals:           linkNames(row.Goals),
		Topics:          linkNames(row.Topics),
		DeferInvalid:    row.DeferDateInvalid,
		BlockedBy:       linkNames(row.BlockedBy),
		BlockedByScalar: row.BlockedByScalar,
		BlockedByRaw:    row.BlockedByRaw,
	}
	raw := row.DeferDateRaw
	if raw == "" {
		raw = row.DeferDate
	}
	if strings.TrimSpace(raw) != "" {
		if day, ok := ParseDay(raw); ok {
			page.DeferDate = day.Format("2006-01-02")
		} else {
			page.DeferInvalid = true
		}
	}
	return page
}

// linkNames turns parent entries into page titles. vault-api serves them as written in
// the page: `[[Name]]`, possibly with an alias or a heading.
func linkNames(entries []string) []string {
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if name := linkName(entry); name != "" {
			names = append(names, name)
		}
	}
	return names
}
