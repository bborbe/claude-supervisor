// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package topicstart

import (
	"context"
	stderrors "errors"
	"net"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
)

// isTimeout reports whether err is a timeout: the vault-api client's timeout
// sentinel, a deadline, or a net timeout.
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

// VaultPages reads pages of one vault from vault-api, listing each kind at most
// once.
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
	rows, err := v.Reader.ListVaultFields(ctx, kind, v.Vault, nil)
	if err != nil && ctx.Err() == nil && isTimeout(err) {
		// The first read of a cold list can outlast the client's timeout; the
		// second is answered from the service's warm index.
		rows, err = v.Reader.ListVaultFields(ctx, kind, v.Vault, nil)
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

// Page finds the row by its exact title and reads its record. Two pages with
// one title are an error: neither can be told to be the one meant.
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
	return Page{
		Body:      record.Body,
		Status:    match.Status,
		Phase:     match.Phase,
		DeferDate: match.DeferDate,
	}, true, nil
}
