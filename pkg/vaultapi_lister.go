// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"

	"github.com/bborbe/errors"
)

// NewVaultAPILister returns a VaultLister backed by GET /api/v1/vaults.
//
// It replaces the former vault-cli lister, which shelled `vault-cli config
// list` under a 2 s bound. The endpoint serves the same eight fields, so the
// projection is a direct decode — no subprocess, no config file read, no
// timeout to tune.
func NewVaultAPILister(client HTTPVaultAPIClient) VaultLister {
	return &vaultAPILister{client: client}
}

type vaultAPILister struct {
	client HTTPVaultAPIClient
}

// List returns the configured vaults.
//
// An unreadable list is an error, never an empty slice: an empty list would make
// every vault name read as "not configured", which is a wrong answer with a
// plausible shape. A genuinely empty configured set is still an empty slice —
// the error is reserved for a list the API could not answer.
func (l *vaultAPILister) List(ctx context.Context) ([]Vault, error) {
	// Return before the call when the caller is already done, so a cancelled
	// caller is reported as cancelled rather than as an unavailable service.
	if err := ctx.Err(); err != nil {
		return nil, errors.Wrapf(ctx, ErrVaultListCanceled,
			"vault list not read: caller context already done")
	}
	var payload struct {
		Items []Vault `json:"items"`
		Total int     `json:"total"`
	}
	if err := l.client.get(ctx, "vaults", &payload); err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil, errors.Wrapf(ctx, ErrVaultListCanceled,
				"vault list read canceled before finishing: %v", err)
		}
		return nil, errors.Wrapf(ctx, ErrVaultListUnreadable,
			"read vault list from vault-api: %v", err)
	}
	if payload.Items == nil {
		return nil, errors.Wrapf(ctx, ErrVaultListUnreadable,
			"vault-api answered a vault list with no items array")
	}
	return payload.Items, nil
}
