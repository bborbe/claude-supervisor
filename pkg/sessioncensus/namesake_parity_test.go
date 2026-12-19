// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"go.yaml.in/yaml/v3"

	"github.com/bborbe/claude-supervisor/pkg"
)

const (
	// namesakeFixtureVault is the fixture vault whose one task row is a namesake
	// row: a dead recorded claude_session_id whose page name matches a live session.
	namesakeFixtureVault = "testdata/namesake-fixture"
	namesakeFixturePage  = "25 Tasks/Namesake Task.md"
	namesakeLiveSession  = "sess-live-namesake"
	// namesakeLiveTabName is the registry label: the `⚙ ` prefix is stripped by
	// LiveSessionNames before the page-name match.
	namesakeLiveTabName = "⚙ Namesake Task"
)

// namesakeVaultAPI serves the fixture vault's one task row.
type namesakeVaultAPI struct {
	row  pkg.VaultAPIRow
	body string
}

func (n namesakeVaultAPI) List(_ context.Context, kind string) ([]pkg.VaultAPIRow, error) {
	if kind == "task" {
		return []pkg.VaultAPIRow{n.row}, nil
	}
	return nil, nil
}

func (n namesakeVaultAPI) ListAll(ctx context.Context, kind string) ([]pkg.VaultAPIRow, error) {
	return n.List(ctx, kind)
}

func (n namesakeVaultAPI) ListFields(
	ctx context.Context, kind string, _ []string,
) ([]pkg.VaultAPIRow, error) {
	return n.List(ctx, kind)
}

func (n namesakeVaultAPI) ListRunning(_ context.Context, _ string) ([]pkg.VaultAPIRow, error) {
	return nil, nil
}

func (n namesakeVaultAPI) Page(_ context.Context, _, _, _ string) (pkg.VaultAPIPage, error) {
	return pkg.VaultAPIPage{Body: n.body}, nil
}

// namesakeChildren is a ChildLister with no child rows: the live namesake is
// proven by the registry alone, the source the namesake rule reads.
type namesakeChildren struct{}

func (namesakeChildren) List(_ context.Context) ([]pkg.Session, error) { return nil, nil }

// namesakeRegistry is a SessionRegistry whose Live returns the live namesake.
type namesakeRegistry struct{ entries []pkg.RegistryEntry }

func (r namesakeRegistry) Live(context.Context) ([]pkg.RegistryEntry, error) {
	return r.entries, nil
}

func (r namesakeRegistry) Entries(context.Context) ([]pkg.RegistryEntry, error) {
	return r.entries, nil
}

func (r namesakeRegistry) Status(context.Context, string) (*string, error) { return nil, nil }

func (r namesakeRegistry) Cwd(context.Context, string) (*string, error) { return nil, nil }

func (r namesakeRegistry) Named(context.Context, string) ([]string, error) { return nil, nil }

func (r namesakeRegistry) NamesForSession(context.Context, string) ([]string, error) {
	return nil, nil
}

// namesakeRows adapts the fixture's flagged rows to the FleetReader's source.
type namesakeRows struct{ rows []pkg.FlaggedRow }

func (n *namesakeRows) Rows(context.Context) ([]pkg.FlaggedRow, error) { return n.rows, nil }

// namesakeFrontmatter splits a fixture page into its frontmatter map and body.
func namesakeFrontmatter(raw []byte) (map[string]string, string) {
	text := strings.TrimPrefix(string(raw), "---\n")
	end := strings.Index(text, "\n---")
	if end < 0 {
		return nil, ""
	}
	head, body := text[:end], text[end+4:]
	var parsed map[string]any
	gomega.Expect(yaml.Unmarshal([]byte(head), &parsed)).To(gomega.Succeed())
	out := map[string]string{}
	for key, value := range parsed {
		out[key] = strings.TrimSpace(strings.Trim(fmt.Sprint(value), `"`))
	}
	return out, body
}

var _ = ginkgo.Describe("namesake fixture: the census live count matches the Python classifier", func() {
	ginkgo.It("counts the namesake row live and not absent", func() {
		ctx := context.Background()
		raw, err := os.ReadFile(filepath.Join(namesakeFixtureVault, namesakeFixturePage))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		fm, body := namesakeFrontmatter(raw)
		row := pkg.VaultAPIRow{
			ID:        "namesake-task",
			Title:     "Namesake Task",
			Path:      namesakeFixturePage,
			Status:    fm["status"],
			Flag:      fm["flag"] == "true",
			Vault:     "fixture-namesake",
			SessionID: fm["claude_session_id"],
			Role:      fm["role"],
			FlagSetBy: fm["flag_set_by"],
		}
		source := pkg.VaultAPIFlaggedRowsSource{
			Client:     namesakeVaultAPI{row: row, body: body},
			Supervisor: namesakeChildren{},
			Registry: namesakeRegistry{entries: []pkg.RegistryEntry{
				{PID: 1, SessionID: namesakeLiveSession, Name: namesakeLiveTabName},
			}},
			Now: libtime.NewCurrentDateTime(),
		}
		rows, err := source.Rows(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Liveness).To(gomega.Equal("LIVE"))
		gomega.Expect(rows[0].Branch).To(gomega.Equal("skip"))

		reader := FleetReader{
			Rows:        &namesakeRows{rows: rows},
			ProjectsDir: ginkgo.GinkgoT().TempDir(),
			Now:         libtime.NewCurrentDateTime(),
		}
		fleet, _, err := reader.Read(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(fleet.Counts["task"]["worker"]["live"]).To(gomega.Equal(1))
		gomega.Expect(fleet.Counts["task"]["worker"]["absent"]).To(gomega.Equal(0))
	})
})
