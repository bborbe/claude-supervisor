// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package regressionrepair_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/regressionrepair"
)

func TestRegressionRepair(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "regressionrepair suite")
}

// fakeVaultAPI serves the task rows and subject body the filer reads through
// vault-api, and an outage on demand.
type fakeVaultAPI struct {
	rows    []pkg.VaultAPIRow
	bodies  map[string]string
	rowsErr error
	pageErr error
}

func (f *fakeVaultAPI) ListFields(
	_ context.Context, _ string, _ []string,
) ([]pkg.VaultAPIRow, error) {
	if f.rowsErr != nil {
		return nil, f.rowsErr
	}
	return f.rows, nil
}

func (f *fakeVaultAPI) Page(
	_ context.Context, _ string, id, _ string,
) (pkg.VaultAPIPage, error) {
	if f.pageErr != nil {
		return pkg.VaultAPIPage{}, f.pageErr
	}
	body, ok := f.bodies[id]
	if !ok {
		return pkg.VaultAPIPage{}, errors.New("no such page")
	}
	return pkg.VaultAPIPage{Body: body}, nil
}

type fakeVaultLister struct{ vaults []pkg.Vault }

func (l fakeVaultLister) List(context.Context) ([]pkg.Vault, error) {
	return l.vaults, nil
}

var _ = Describe("regressionrepair", func() {
	It("strips wikilinks to bare names", func() {
		Expect(regressionrepair.StripWikilinks("see [[Other Row]] now")).To(Equal("see Other Row now"))
	})

	It("recognises a repair stem", func() {
		Expect(regressionrepair.IsRepairStem("Repair the Missing Regression Metric on X")).To(BeTrue())
		Expect(regressionrepair.IsRepairStem("Some Task")).To(BeFalse())
	})

	It("emits the Go sweep command and the required sections", func() {
		body := regressionrepair.Build(
			"Row One", "The Goal", "The Topic", "2026-12-17", "", "", "/vault", "without",
			"11111111-2222-4333-8444-555555555555",
		)
		Expect(body).To(ContainSubstring("task_identifier: 11111111-2222-4333-8444-555555555555"))
		Expect(body).To(ContainSubstring("claude-wrapper regression-sweep --topic \"The Topic\""))
		Expect(body).NotTo(ContainSubstring("python3"))
		Expect(body).To(ContainSubstring("# Out of Scope"))
		Expect(body).To(ContainSubstring("# Definition of Done"))
		Expect(body).To(ContainSubstring("counted under `without`"))
	})

	It("derives the symptom from the subject body and truncates at 220 runes", func() {
		long := "A" + string(bytes.Repeat([]byte("b"), 260)) + " sentence."
		body := regressionrepair.Build(
			"Row Two", "Goal", "Topic", "2026-12-17",
			"Tags: [[Task]]\n\n---\n\n"+long+"\n",
			"", "/vault", "without", "11111111-2222-4333-8444-555555555555",
		)
		Expect(body).To(ContainSubstring("this row names «A"))
		Expect(body).To(ContainSubstring("»…"))
	})

	It("reads the subject body from the client even when an on-disk page says otherwise", func() {
		root := GinkgoT().TempDir()
		tasks := filepath.Join(root, "25 Tasks")
		Expect(os.MkdirAll(tasks, 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(tasks, "Row Two.md"), []byte(
			"---\ncreated_date: \"2026-11-01\"\n---\n\nThe disk sentence.\n",
		), 0o644)).To(Succeed())
		reading := filepath.Join(root, "reading.json")
		Expect(os.WriteFile(reading, []byte(`{"uncaught":["Row Two"],"without":[]}`), 0o644)).To(Succeed())
		api := &fakeVaultAPI{
			rows: []pkg.VaultAPIRow{{
				ID: "row-two", Title: "Row Two", Path: "25 Tasks/Row Two.md", Vault: "v",
			}},
			bodies: map[string]string{"row-two": "\nTags: [[Task]]\n\n---\n\nThe client sentence.\n"},
		}
		var out, errOut bytes.Buffer
		code := regressionrepair.Main([]string{
			"--reading", reading, "--vault", root, "--topic", "T", "--goal", "G",
		}, regressionrepair.Config{
			Env:      func(string) string { return "" },
			HomeDir:  func() (string, error) { return root, nil },
			Now:      func() time.Time { return time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC) },
			NewUUID:  func() string { return "11111111-2222-4333-8444-555555555555" },
			Stdout:   &out,
			Stderr:   &errOut,
			VaultAPI: api,
			Vaults:   fakeVaultLister{vaults: []pkg.Vault{{Name: "v", Path: root}}},
		})
		Expect(code).To(Equal(0))
		Expect(out.String()).To(ContainSubstring("filed 1"))
		filed, err := os.ReadFile(filepath.Join(tasks, "Repair the Missing Regression Metric on Row Two.md"))
		Expect(err).NotTo(HaveOccurred())
		Expect(string(filed)).To(ContainSubstring("The client sentence."))
		Expect(string(filed)).NotTo(ContainSubstring("The disk sentence."))
	})

	It("fails closed on a vault-api outage: exits 0 with stderr and files nothing", func() {
		root := GinkgoT().TempDir()
		tasks := filepath.Join(root, "25 Tasks")
		Expect(os.MkdirAll(tasks, 0o755)).To(Succeed())
		reading := filepath.Join(root, "reading.json")
		Expect(os.WriteFile(reading, []byte(`{"uncaught":["Row Two"],"without":[]}`), 0o644)).To(Succeed())
		var out, errOut bytes.Buffer
		code := regressionrepair.Main([]string{
			"--reading", reading, "--vault", root, "--topic", "T", "--goal", "G",
		}, regressionrepair.Config{
			Env:      func(string) string { return "" },
			HomeDir:  func() (string, error) { return root, nil },
			Now:      func() time.Time { return time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC) },
			NewUUID:  func() string { return "11111111-2222-4333-8444-555555555555" },
			Stdout:   &out,
			Stderr:   &errOut,
			VaultAPI: &fakeVaultAPI{rowsErr: pkg.ErrVaultAPIUnavailable},
			Vaults:   fakeVaultLister{vaults: []pkg.Vault{{Name: "v", Path: root}}},
		})
		Expect(code).To(Equal(0))
		Expect(errOut.String()).To(ContainSubstring("vault-api unavailable"))
		entries, err := os.ReadDir(tasks)
		Expect(err).NotTo(HaveOccurred())
		Expect(entries).To(BeEmpty())
	})

	It("fails open: a missing reading exits 0 with stderr and writes nothing", func() {
		var out, errOut bytes.Buffer
		root := GinkgoT().TempDir()
		code := regressionrepair.Main([]string{
			"--reading", filepath.Join(root, "missing.json"),
			"--vault", root, "--topic", "T", "--goal", "G",
		}, regressionrepair.Config{
			Env:     func(string) string { return "" },
			HomeDir: func() (string, error) { return root, nil },
			Now:     func() time.Time { return time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC) },
			Stdout:  &out,
			Stderr:  &errOut,
		})
		Expect(code).To(Equal(0))
		Expect(errOut.String()).To(ContainSubstring("regression-repair-file:"))
	})

	It("refuses missing required arguments with exit 2", func() {
		var out, errOut bytes.Buffer
		code := regressionrepair.Main([]string{"--reading", "x"}, regressionrepair.Config{
			Stdout: &out, Stderr: &errOut,
		})
		Expect(code).To(Equal(2))
	})
})
