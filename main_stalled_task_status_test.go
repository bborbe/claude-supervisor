// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"errors"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
)

// stalledStatusLister serves per-vault task rows or errors, so a test can prove
// an unrelated vault's failed list does not mask a task another vault answers.
type stalledStatusLister struct {
	rows map[string][]pkg.VaultAPIRow
	errs map[string]error
}

func (l *stalledStatusLister) ListVault(
	_ context.Context,
	_, vault string,
) ([]pkg.VaultAPIRow, error) {
	if err := l.errs[vault]; err != nil {
		return nil, err
	}
	return l.rows[vault], nil
}

func (l *stalledStatusLister) Page(
	context.Context,
	string,
	string,
	string,
) (pkg.VaultAPIPage, error) {
	return pkg.VaultAPIPage{}, nil
}

var _ = ginkgo.Describe("newStalledTaskStatus", func() {
	ctx := context.Background()
	vaults := []pkg.Vault{{Name: "private-agent"}, {Name: "private-personal"}}

	ginkgo.It("answers from a readable vault even when an earlier vault's list failed", func() {
		lister := &stalledStatusLister{
			rows: map[string][]pkg.VaultAPIRow{
				"private-personal": {{Title: "Some Task", Status: "completed"}},
			},
			errs: map[string]error{"private-agent": errors.New("vault-api timed out")},
		}
		probe := newStalledTaskStatus(newKeepaliveRowCache(lister), vaults)

		status, err := probe(ctx, "Some Task")

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(status).To(gomega.Equal("completed"))
	})

	ginkgo.It("fails closed when the title is in no readable vault and one list failed", func() {
		lister := &stalledStatusLister{
			rows: map[string][]pkg.VaultAPIRow{},
			errs: map[string]error{"private-agent": errors.New("vault-api timed out")},
		}
		probe := newStalledTaskStatus(newKeepaliveRowCache(lister), vaults)

		_, err := probe(ctx, "Missing Task")

		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("fails closed when no vault lists the title and every read succeeded", func() {
		lister := &stalledStatusLister{rows: map[string][]pkg.VaultAPIRow{}}
		probe := newStalledTaskStatus(newKeepaliveRowCache(lister), vaults)

		_, err := probe(ctx, "Missing Task")

		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("prefers a non-terminal row over a terminal one across vaults", func() {
		lister := &stalledStatusLister{
			rows: map[string][]pkg.VaultAPIRow{
				"private-agent":    {{Title: "Some Task", Status: "completed"}},
				"private-personal": {{Title: "Some Task", Status: "in_progress"}},
			},
		}
		probe := newStalledTaskStatus(newKeepaliveRowCache(lister), vaults)

		status, err := probe(ctx, "Some Task")

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(status).To(gomega.Equal("in_progress"))
	})
})
