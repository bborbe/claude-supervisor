// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// writeRecord writes a worker-manager record for sessionID.
func writeRecord(dir, sessionID, subject, branch string) error {
	return os.WriteFile(
		filepath.Join(dir, sessionID+".json"),
		[]byte(`{"subject":"`+subject+`","branch":"`+branch+`"}`),
		0o600,
	)
}

// writeMarker writes an empty stand-down marker into the state dir.
func writeMarker(dir, name string) error {
	return os.WriteFile(filepath.Join(dir, name), []byte("2026-11-23T20:51:26+01:00"), 0o600)
}

// writePage writes a subject page into a vault folder.
func writePage(vaultDir, folder, name, body string) error {
	dir := filepath.Join(vaultDir, folder)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, name+".md"), []byte(body), 0o600)
}

// fixedVaultLister supplies one vault without shelling `vault-cli config list`.
type fixedVaultLister struct {
	vaults []Vault
}

func (l fixedVaultLister) List(context.Context) ([]Vault, error) {
	return l.vaults, nil
}

// failingVaultLister always errors, to pin that an unreadable vault does not abort
// every subject's state read.
type failingVaultLister struct{}

func (failingVaultLister) List(context.Context) ([]Vault, error) {
	return nil, os.ErrClosed
}

// flakyVaultLister fails its first List and succeeds afterwards, to pin that a
// transient list failure is retried rather than cached.
type flakyVaultLister struct {
	calls  int
	vaults []Vault
}

func (l *flakyVaultLister) List(context.Context) ([]Vault, error) {
	l.calls++
	if l.calls == 1 {
		return nil, os.ErrClosed
	}
	return l.vaults, nil
}

var _ = ginkgo.Describe("SubjectStateReader", func() {
	var records, state string

	ginkgo.BeforeEach(func() {
		records = ginkgo.GinkgoT().TempDir()
		state = ginkgo.GinkgoT().TempDir()
	})

	// SC1's read half: a stand-down marker is the state the pusher was blind to.
	ginkgo.It("reports a subject with a stand-down marker as STOPPED", func() {
		gomega.Expect(writeRecord(records, "s1", "Trading Strategy Factory", "topic")).
			To(gomega.Succeed())
		gomega.Expect(writeMarker(state, "topic--trading-strategy-factory.stopped")).
			To(gomega.Succeed())

		reader := NewSubjectStateReader(records, state, libtime.NewCurrentDateTime())
		got, resolved, err := reader.State(context.Background(), "s1")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(resolved).To(gomega.BeTrue())
		gomega.Expect(got).To(gomega.Equal(SubjectStateStopped))
	})

	// The page's `running` is the preferred stand-down: an explicit false retires
	// the subject even with no marker, which is what the cutover will leave behind.
	ginkgo.It("reports a page with running false as STOPPED", func() {
		vault := ginkgo.GinkgoT().TempDir()
		gomega.Expect(writePage(vault, "24 Goals", "Trading Strategy Factory", "---\nrunning: false\n---\n")).
			To(gomega.Succeed())
		gomega.Expect(writeRecord(records, "s1", "Trading Strategy Factory", "goal")).
			To(gomega.Succeed())

		reader := NewSubjectStateReaderWithPages(records, state, fixedVaultLister{
			vaults: []Vault{{Name: "v", Path: vault}},
		}, subjectStatePages{dir: vault}, libtime.NewCurrentDateTime())
		got, resolved, err := reader.State(context.Background(), "s1")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(resolved).To(gomega.BeTrue())
		gomega.Expect(got).To(gomega.Equal(SubjectStateStopped))
	})

	// `running` outranks the marker: the operator's re-arm sets it, and a stale
	// marker must not keep a re-armed subject asleep.
	ginkgo.It("prefers running true over a stand-down marker", func() {
		vault := ginkgo.GinkgoT().TempDir()
		gomega.Expect(writePage(vault, "24 Goals", "Trading Strategy Factory", "---\nrunning: true\n---\n")).
			To(gomega.Succeed())
		gomega.Expect(writeRecord(records, "s1", "Trading Strategy Factory", "goal")).
			To(gomega.Succeed())
		gomega.Expect(writeMarker(state, "goal--trading-strategy-factory.stopped")).
			To(gomega.Succeed())

		reader := NewSubjectStateReaderWithPages(records, state, fixedVaultLister{
			vaults: []Vault{{Name: "v", Path: vault}},
		}, subjectStatePages{dir: vault}, libtime.NewCurrentDateTime())
		got, _, err := reader.State(context.Background(), "s1")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(got).To(gomega.BeEmpty())
	})

	// ⚠️ CUTOVER-DELETABLE: a page with no `running` field must fall back to the
	// marker, or every pre-cutover stand-down is lost on deploy.
	ginkgo.It("falls back to the marker when the page carries no running field", func() {
		vault := ginkgo.GinkgoT().TempDir()
		gomega.Expect(writePage(vault, "24 Goals", "Trading Strategy Factory", "---\nstatus: next\n---\n")).
			To(gomega.Succeed())
		gomega.Expect(writeRecord(records, "s1", "Trading Strategy Factory", "goal")).
			To(gomega.Succeed())
		gomega.Expect(writeMarker(state, "goal--trading-strategy-factory.stopped")).
			To(gomega.Succeed())

		reader := NewSubjectStateReaderWithPages(records, state, fixedVaultLister{
			vaults: []Vault{{Name: "v", Path: vault}},
		}, subjectStatePages{dir: vault}, libtime.NewCurrentDateTime())
		got, _, err := reader.State(context.Background(), "s1")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(got).To(gomega.Equal(SubjectStateStopped))
	})

	// A page with no `running` and no marker is simply running.
	ginkgo.It("leaves a page with no running field and no marker running", func() {
		vault := ginkgo.GinkgoT().TempDir()
		gomega.Expect(writePage(vault, "24 Goals", "Trading Strategy Factory", "---\nstatus: next\n---\n")).
			To(gomega.Succeed())
		gomega.Expect(writeRecord(records, "s1", "Trading Strategy Factory", "goal")).
			To(gomega.Succeed())

		reader := NewSubjectStateReaderWithPages(records, state, fixedVaultLister{
			vaults: []Vault{{Name: "v", Path: vault}},
		}, subjectStatePages{dir: vault}, libtime.NewCurrentDateTime())
		got, _, err := reader.State(context.Background(), "s1")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(got).To(gomega.BeEmpty())
	})

	// A transient `vault-cli config list` failure must NOT wedge the guard: caching the
	// error would make every later State() read "no page" and fall back to the marker
	// for the life of the process.
	ginkgo.It("retries a failed vault list instead of caching the error", func() {
		vault := ginkgo.GinkgoT().TempDir()
		gomega.Expect(writePage(vault, "24 Goals", "Trading Strategy Factory", "---\nrunning: false\n---\n")).
			To(gomega.Succeed())
		gomega.Expect(writeRecord(records, "s1", "Trading Strategy Factory", "goal")).
			To(gomega.Succeed())

		lister := &flakyVaultLister{vaults: []Vault{{Name: "v", Path: vault}}}
		reader := NewSubjectStateReaderWithPages(records, state, lister, subjectStatePages{dir: vault}, libtime.NewCurrentDateTime())

		// The failed list falls back to the markers (none here) rather than erroring.
		got, _, err := reader.State(context.Background(), "s1")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(got).To(gomega.BeEmpty())
		gomega.Expect(lister.calls).To(gomega.Equal(1))

		// The retry reaches the page, which says not running.
		got, _, err = reader.State(context.Background(), "s1")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(lister.calls).To(gomega.Equal(2))
		gomega.Expect(got).To(gomega.Equal(SubjectStateStopped))
	})

	// An unreadable vault must NOT abort the read: the marker is still the live stop
	// source, and an error here fails the guard closed for every subject at once.
	ginkgo.It("falls back to the markers when the vault list is unreadable", func() {
		gomega.Expect(writeRecord(records, "s1", "Trading Strategy Factory", "goal")).
			To(gomega.Succeed())
		gomega.Expect(writeMarker(state, "goal--trading-strategy-factory.stopped")).
			To(gomega.Succeed())

		reader := NewSubjectStateReaderWithVaults(records, state, failingVaultLister{},
			libtime.NewCurrentDateTime())
		got, resolved, err := reader.State(context.Background(), "s1")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(resolved).To(gomega.BeTrue())
		gomega.Expect(got).To(gomega.Equal(SubjectStateStopped))
	})

	// A page that exists but cannot be READ must not fail the guard closed either: one
	// unreadable page would stop the whole fleet waking. The marker decides instead.
	ginkgo.It("falls back to the markers when a page cannot be read", func() {
		vault := ginkgo.GinkgoT().TempDir()
		// A DIRECTORY at the page path: the stat succeeds, the read fails.
		dir := filepath.Join(vault, "24 Goals", "Trading Strategy Factory.md")
		gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
		gomega.Expect(writeRecord(records, "s1", "Trading Strategy Factory", "goal")).
			To(gomega.Succeed())
		gomega.Expect(writeMarker(state, "goal--trading-strategy-factory.stopped")).
			To(gomega.Succeed())

		reader := NewSubjectStateReaderWithPages(records, state, fixedVaultLister{
			vaults: []Vault{{Name: "v", Path: vault}},
		}, subjectStatePages{dir: vault}, libtime.NewCurrentDateTime())
		got, resolved, err := reader.State(context.Background(), "s1")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(resolved).To(gomega.BeTrue())
		gomega.Expect(got).To(gomega.Equal(SubjectStateStopped))
	})

	// ⚠️ CUTOVER-DELETABLE: a topic stop wrote `stopped: true` and no `running`, so the
	// legacy pair must still read as stopped or the fleet restarts it.
	ginkgo.It("honours a legacy page stopped field with no running", func() {
		vault := ginkgo.GinkgoT().TempDir()
		gomega.Expect(writePage(vault, "23 Topics", "Echo Sky Run", "---\nstopped: true\n---\n")).
			To(gomega.Succeed())
		gomega.Expect(writeRecord(records, "s1", "Echo Sky Run", "topic")).To(gomega.Succeed())

		reader := NewSubjectStateReaderWithPages(records, state, fixedVaultLister{
			vaults: []Vault{{Name: "v", Path: vault}},
		}, subjectStatePages{dir: vault}, libtime.NewCurrentDateTime())
		got, _, err := reader.State(context.Background(), "s1")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(got).To(gomega.Equal(SubjectStateStopped))
	})

	// Pre-split records live under the bare base name; the reference `resolve()`
	// honours them, so a subject that never re-armed is still recognised.
	ginkgo.It("honours a legacy pre-split stand-down marker", func() {
		gomega.Expect(writeRecord(records, "s1", "Driftline", "topic")).To(gomega.Succeed())
		gomega.Expect(writeMarker(state, "driftline.stopped")).To(gomega.Succeed())

		reader := NewSubjectStateReader(records, state, libtime.NewCurrentDateTime())
		got, _, err := reader.State(context.Background(), "s1")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(got).To(gomega.Equal(SubjectStateStopped))
	})

	// ⚠️ One tier only. A topic and a goal may share a name, so a marker on
	// another tier must NOT skip this subject — that would be the original defect
	// mirrored, and permanent on the wake path.
	ginkgo.It("ignores a stand-down recorded on another tier", func() {
		gomega.Expect(writeRecord(records, "s1", "Shared Name", "topic")).To(gomega.Succeed())
		gomega.Expect(writeMarker(state, "goal--shared-name.stopped")).To(gomega.Succeed())

		reader := NewSubjectStateReader(records, state, libtime.NewCurrentDateTime())
		got, resolved, err := reader.State(context.Background(), "s1")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(resolved).To(gomega.BeTrue())
		gomega.Expect(got).To(gomega.BeEmpty())
	})

	ginkgo.It("reports a future sleep marker as SLEEPING", func() {
		gomega.Expect(writeRecord(records, "s1", "Sleeper", "goal")).To(gomega.Succeed())
		until := time.Now().Add(time.Hour).Format(time.RFC3339)
		gomega.Expect(os.WriteFile(
			filepath.Join(state, "goal--sleeper.sleeping"), []byte(until), 0o600,
		)).To(gomega.Succeed())

		reader := NewSubjectStateReader(records, state, libtime.NewCurrentDateTime())
		got, _, err := reader.State(context.Background(), "s1")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(got).To(gomega.Equal(SubjectStateSleeping))
	})

	ginkgo.It("reports an elapsed sleep marker as awake", func() {
		gomega.Expect(writeRecord(records, "s1", "Sleeper", "goal")).To(gomega.Succeed())
		until := time.Now().Add(-time.Hour).Format(time.RFC3339)
		gomega.Expect(os.WriteFile(
			filepath.Join(state, "goal--sleeper.sleeping"), []byte(until), 0o600,
		)).To(gomega.Succeed())

		reader := NewSubjectStateReader(records, state, libtime.NewCurrentDateTime())
		got, _, err := reader.State(context.Background(), "s1")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(got).To(gomega.BeEmpty())
	})

	ginkgo.It("reports no state for a subject with no marker", func() {
		gomega.Expect(writeRecord(records, "s1", "Some Subject", "goal")).To(gomega.Succeed())

		reader := NewSubjectStateReader(records, state, libtime.NewCurrentDateTime())
		got, resolved, err := reader.State(context.Background(), "s1")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(resolved).To(gomega.BeTrue())
		gomega.Expect(got).To(gomega.BeEmpty())
	})

	ginkgo.It("resolves nothing for a record with no subject or branch", func() {
		gomega.Expect(writeRecord(records, "s1", "", "goal")).To(gomega.Succeed())

		reader := NewSubjectStateReader(records, state, libtime.NewCurrentDateTime())
		_, resolved, err := reader.State(context.Background(), "s1")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(resolved).To(gomega.BeFalse())
	})

	ginkgo.It("resolves nothing for a session with no record", func() {
		reader := NewSubjectStateReader(records, state, libtime.NewCurrentDateTime())
		_, resolved, err := reader.State(context.Background(), "absent")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(resolved).To(gomega.BeFalse())
	})
})

// subjectStatePages serves the fixture's pages as vault-api rows and records, so
// the reader reads them through the client interface the production path uses.
type subjectStatePages struct{ dir string }

func (p subjectStatePages) ListVault(
	_ context.Context,
	kind, _ string,
) ([]VaultAPIRow, error) {
	folder, ok := subjectStateFolderFor(kind)
	if !ok {
		return nil, nil
	}
	entries, err := os.ReadDir(filepath.Join(p.dir, folder))
	if err != nil {
		return nil, nil
	}
	rows := make([]VaultAPIRow, 0, len(entries))
	for _, entry := range entries {
		title := strings.TrimSuffix(entry.Name(), ".md")
		if title == entry.Name() {
			continue
		}
		raw, readErr := os.ReadFile(filepath.Join(p.dir, folder, entry.Name()))
		if readErr != nil {
			continue
		}
		fields := subjectStateFrontmatter(string(raw))
		running, runningSet := fields["running"]
		rows = append(rows, VaultAPIRow{
			ID:         title,
			Title:      title,
			Vault:      "v",
			Status:     subjectStateScalar(fields["status"]),
			Running:    running == true,
			RunningSet: runningSet,
			Stopped:    fields["stopped"] == true,
		})
	}
	return rows, nil
}

func (p subjectStatePages) Page(
	_ context.Context,
	kind, id, _ string,
) (VaultAPIPage, error) {
	folder, ok := subjectStateFolderFor(kind)
	if !ok {
		return VaultAPIPage{}, nil
	}
	raw, err := os.ReadFile(filepath.Join(p.dir, folder, id+".md"))
	if err != nil {
		return VaultAPIPage{}, err
	}
	return VaultAPIPage{Frontmatter: subjectStateFrontmatter(string(raw))}, nil
}

func subjectStateFolderFor(kind string) (string, bool) {
	switch kind {
	case "task":
		return "25 Tasks", true
	case "goal":
		return "24 Goals", true
	case "topic":
		return "23 Topics", true
	}
	return "", false
}

func subjectStateFrontmatter(raw string) map[string]any {
	fields := map[string]any{}
	lines := strings.Split(raw, "\n")
	if len(lines) < 2 || strings.TrimSpace(lines[0]) != "---" {
		return fields
	}
	for _, line := range lines[1:] {
		if strings.TrimSpace(line) == "---" {
			break
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		trimmed := strings.Trim(strings.TrimSpace(value), `"'`)
		switch trimmed {
		case "true":
			fields[strings.TrimSpace(key)] = true
		case "false":
			fields[strings.TrimSpace(key)] = false
		default:
			fields[strings.TrimSpace(key)] = trimmed
		}
	}
	return fields
}

func subjectStateScalar(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}
