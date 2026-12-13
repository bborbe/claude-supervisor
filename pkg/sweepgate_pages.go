// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// sweepGatePageReader adapts the vault-api client to the sweep gate's page port.
//
// The sweep gate cannot import this package — the import runs the other way — so
// the port is an interface and this adapter is the one place the two meet.
type sweepGatePageReader struct {
	client VaultAPIClient
}

// Page reads one goal or topic page through vault-api.
func (r sweepGatePageReader) Page(
	ctx context.Context,
	kind, id string,
) (sweepgate.PageDocument, error) {
	page, err := r.client.Page(ctx, kind, id)
	if err != nil {
		return sweepgate.PageDocument{}, err
	}
	return sweepgate.PageDocument{
		Frontmatter: page.Frontmatter,
		Body:        page.Body,
		Members:     page.Members,
	}, nil
}

// NewSweepGatePageReader builds the sweep gate's page reader against baseURL.
//
// An empty baseURL falls back to DefaultVaultAPIURL, matching every other
// caller: a client built with an empty URL fails every read, and a sweep that
// silently rendered every page empty would read as a vault with no content.
func NewSweepGatePageReader(baseURL string) sweepgate.PageReader {
	if baseURL == "" {
		baseURL = DefaultVaultAPIURL
	}
	return sweepGatePageReader{client: VaultAPIClientFromEnv(baseURL)}
}
