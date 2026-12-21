// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("FileSubjectReader", func() {
	var (
		ctx      context.Context
		subjects string
		state    string
		vault    string
		reader   *FileSubjectReader
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		dir := ginkgo.GinkgoT().TempDir()
		subjects = filepath.Join(dir, "worker-manager")
		state = filepath.Join(dir, "sweep-gate")
		vault = ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.MkdirAll(subjects, 0o755)).To(gomega.Succeed())
		gomega.Expect(os.MkdirAll(state, 0o755)).To(gomega.Succeed())
		reader = NewFileSubjectReader(subjects,
			fixedVaultLister{vaults: []Vault{{Name: "v", Path: vault}}},
			subjectStatePages{dir: vault},
		)
	})

	writeSubject := func(session, body string) {
		gomega.Expect(
			os.WriteFile(filepath.Join(subjects, session+".json"), []byte(body), 0o644),
		).To(gomega.Succeed())
	}

	ginkgo.It("returns no subject for a session that recorded none", func() {
		subject, err := reader.Subject(ctx, "absent")

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(subject).To(gomega.BeEmpty())
	})

	ginkgo.It("folds the recorded subject, so Personal and personal compare equal", func() {
		writeSubject("m1", `{"subject": "  Personal   Work "}`)

		subject, err := reader.Subject(ctx, "m1")

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(subject).To(gomega.Equal("personal work"))
	})

	ginkgo.It("reads a malformed record as no subject rather than failing the tick", func() {
		writeSubject("m1", `{not json`)

		subject, err := reader.Subject(ctx, "m1")

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(subject).To(gomega.BeEmpty())
	})

	ginkgo.It("reports not-stopped when no page says running: false", func() {
		marker, stopped, err := reader.Stopped(ctx, "personal work")

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(stopped).To(gomega.BeFalse())
		gomega.Expect(marker).To(gomega.BeEmpty())
	})

	ginkgo.It("finds the running: false page on every tier and names the page", func() {
		for _, folder := range []string{"24 Goals", "23 Topics", "25 Tasks"} {
			gomega.Expect(writePage(vault, folder, "Personal Work", "---\nrunning: false\n---\n")).
				To(gomega.Succeed())

			found, stopped, err := reader.Stopped(ctx, "Personal Work")

			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(stopped).To(gomega.BeTrue())
			gomega.Expect(found).To(gomega.HaveSuffix("Personal Work.md"))

			gomega.Expect(os.Remove(filepath.Join(vault, folder, "Personal Work.md"))).
				To(gomega.Succeed())
		}
	})

	ginkgo.It("matches the folded subject against a mixed-case page title", func() {
		gomega.Expect(writePage(vault, "24 Goals", "Personal Work", "---\nrunning: false\n---\n")).
			To(gomega.Succeed())

		_, stopped, err := reader.Stopped(ctx, "personal work")

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(stopped).To(gomega.BeTrue())
	})

	ginkgo.It("ignores a planted marker when the page says running: true", func() {
		gomega.Expect(writePage(vault, "24 Goals", "Personal Work", "---\nrunning: true\n---\n")).
			To(gomega.Succeed())
		gomega.Expect(os.WriteFile(
			filepath.Join(state, "goal--personal-work.stopped"), []byte("x"), 0o644,
		)).To(gomega.Succeed())

		_, stopped, err := reader.Stopped(ctx, "Personal Work")

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(stopped).To(gomega.BeFalse())
	})

	ginkgo.It("ignores a planted marker when the page has no running field", func() {
		gomega.Expect(writePage(vault, "24 Goals", "Personal Work", "---\nstatus: next\n---\n")).
			To(gomega.Succeed())
		gomega.Expect(os.WriteFile(
			filepath.Join(state, "goal--personal-work.stopped"), []byte("x"), 0o644,
		)).To(gomega.Succeed())

		_, stopped, err := reader.Stopped(ctx, "Personal Work")

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(stopped).To(gomega.BeFalse())
	})

	ginkgo.It("ignores a legacy stopped field when the page has no running field", func() {
		gomega.Expect(writePage(vault, "24 Goals", "Personal Work", "---\nstopped: true\n---\n")).
			To(gomega.Succeed())

		_, stopped, err := reader.Stopped(ctx, "Personal Work")

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(stopped).To(gomega.BeFalse())
	})

	ginkgo.It("fails CLOSED when the vault list cannot be read", func() {
		broken := NewFileSubjectReader(subjects, failingVaultLister{}, subjectStatePages{dir: vault})

		_, stopped, err := broken.Stopped(ctx, "personal work")

		gomega.Expect(err).NotTo(gomega.BeNil())
		gomega.Expect(stopped).To(gomega.BeFalse())
	})

	ginkgo.It("never reports an empty subject as stopped", func() {
		_, stopped, err := reader.Stopped(ctx, "")

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(stopped).To(gomega.BeFalse())
	})

	ginkgo.It("slugs a subject the way manager-liveness.py writes it", func() {
		// `base_slug` folds every non-alphanumeric run to one hyphen. A different
		// fold would look for a file nobody writes and read a stopped subject as live.
		gomega.Expect(baseSlug("BRO-21389 MDM via REST")).To(gomega.Equal("bro-21389-mdm-via-rest"))
		gomega.Expect(baseSlug("Personal")).To(gomega.Equal("personal"))
	})
})

// countingAllPages serves rows from memory and counts both listing shapes, so a
// spec can prove the stand-down read takes the all-vault goal/topic path.
type countingAllPages struct {
	rows           map[string][]VaultAPIRow
	listAllCalls   int
	listVaultCalls int
}

func (p *countingAllPages) ListAll(_ context.Context, kind string) ([]VaultAPIRow, error) {
	p.listAllCalls++
	return p.rows[kind], nil
}

func (p *countingAllPages) ListVault(
	_ context.Context, kind, vault string,
) ([]VaultAPIRow, error) {
	p.listVaultCalls++
	out := make([]VaultAPIRow, 0, len(p.rows[kind]))
	for _, row := range p.rows[kind] {
		if row.Vault == vault {
			out = append(out, row)
		}
	}
	return out, nil
}

func (p *countingAllPages) Page(
	_ context.Context, _, _, _ string,
) (VaultAPIPage, error) {
	return VaultAPIPage{}, nil
}

var _ = ginkgo.Describe("FileSubjectReader stand-down listing", func() {
	ctx := context.Background()

	ginkgo.It("reads a stopped goal in one all-vault call and never lists per vault", func() {
		pages := &countingAllPages{rows: map[string][]VaultAPIRow{
			OpenKindGoal: {{
				Title: "Personal Work", Path: "24 Goals/Personal Work.md",
				Vault: "v2", Running: false, RunningSet: true,
			}},
		}}
		reader := NewFileSubjectReader(ginkgo.GinkgoT().TempDir(),
			fixedVaultLister{vaults: []Vault{{Name: "v1"}, {Name: "v2"}}}, pages)

		marker, stopped, err := reader.Stopped(ctx, "personal work")

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(stopped).To(gomega.BeTrue())
		gomega.Expect(marker).To(gomega.HaveSuffix("Personal Work.md"))
		gomega.Expect(pages.listAllCalls).To(gomega.Equal(1), "one goal read covers every vault")
		gomega.Expect(pages.listVaultCalls).To(gomega.Equal(0))
	})

	ginkgo.It("falls back to per-vault task reads after the all-vault goal and topic reads", func() {
		pages := &countingAllPages{rows: map[string][]VaultAPIRow{
			OpenKindTask: {{
				Title: "Personal Work", Path: "25 Tasks/Personal Work.md",
				Vault: "v2", Running: false, RunningSet: true,
			}},
		}}
		reader := NewFileSubjectReader(ginkgo.GinkgoT().TempDir(),
			fixedVaultLister{vaults: []Vault{{Name: "v1"}, {Name: "v2"}}}, pages)

		_, stopped, err := reader.Stopped(ctx, "personal work")

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(stopped).To(gomega.BeTrue())
		gomega.Expect(pages.listAllCalls).To(gomega.Equal(2), "one goal and one topic read")
		gomega.Expect(pages.listVaultCalls).To(gomega.Equal(2), "task is listed per vault")
	})
})
