// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"errors"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
)

// censusFakeVaultAPI answers the flagged rows source with fixed task rows and
// fails the page read for the ids in pageErr.
type censusFakeVaultAPI struct {
	tasks   []pkg.VaultAPIRow
	pageErr map[string]error
}

func (c censusFakeVaultAPI) List(_ context.Context, kind string) ([]pkg.VaultAPIRow, error) {
	if kind == "task" {
		return c.tasks, nil
	}
	return nil, nil
}

func (c censusFakeVaultAPI) ListAll(ctx context.Context, kind string) ([]pkg.VaultAPIRow, error) {
	return c.List(ctx, kind)
}

func (c censusFakeVaultAPI) ListFields(
	ctx context.Context, kind string, _ []string,
) ([]pkg.VaultAPIRow, error) {
	return c.List(ctx, kind)
}

func (c censusFakeVaultAPI) ListRunning(_ context.Context, _ string) ([]pkg.VaultAPIRow, error) {
	return nil, nil
}

func (c censusFakeVaultAPI) Page(_ context.Context, _, id, _ string) (pkg.VaultAPIPage, error) {
	if err := c.pageErr[id]; err != nil {
		return pkg.VaultAPIPage{}, err
	}
	return pkg.VaultAPIPage{Body: "# Progress\n- one\n"}, nil
}

// censusEmptyChildren is a ChildLister with no children.
type censusEmptyChildren struct{}

func (censusEmptyChildren) List(_ context.Context) ([]pkg.Session, error) {
	return nil, nil
}

var _ = ginkgo.Describe("censusFleetRows: the Go flagged-rows wiring", func() {
	ctx := context.Background()

	ginkgo.It("wires the parked signal and drops rows whose page could not be read", func() {
		client := censusFakeVaultAPI{
			tasks: []pkg.VaultAPIRow{
				{
					ID: "t-good", Title: "Good Task", Path: "25 Tasks/Good Task.md",
					Status: "in_progress", Flag: true, Vault: "private-personal",
					SessionID: "sess-parked", Role: "agent", FlagSetBy: "operator",
				},
				{
					ID: "t-bad", Title: "Bad Task", Path: "25 Tasks/Bad Task.md",
					Status: "in_progress", Flag: true, Vault: "private-personal",
					Role: "agent", FlagSetBy: "operator",
				},
			},
			pageErr: map[string]error{"t-bad": errors.New("vault-api 500")},
		}
		rows := censusFleetRows{
			Client:     client,
			Supervisor: censusEmptyChildren{},
			Registry:   pkg.NewSessionRegistry(ginkgo.GinkgoT().TempDir()),
			Now:        libtime.NewCurrentDateTime(),
			Waits: func(context.Context) (map[string]bool, error) {
				return map[string]bool{"sess-parked": true}, nil
			},
		}
		got, err := rows.Rows(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(got).To(gomega.HaveLen(1))
		gomega.Expect(got[0].Name).To(gomega.Equal("Good Task"))
		gomega.Expect(got[0].Branch).To(gomega.Equal("parked"))
		gomega.Expect(got[0].RowError).To(gomega.BeEmpty())
	})

	ginkgo.It("returns the wait-read error instead of rows", func() {
		rows := censusFleetRows{
			Waits: func(context.Context) (map[string]bool, error) {
				return nil, errors.New("store unreadable")
			},
		}
		_, err := rows.Rows(ctx)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("store unreadable"))
	})
})
