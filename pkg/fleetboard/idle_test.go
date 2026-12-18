// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard_test

import (
	"context"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
)

// fakeTaskRowClient answers the task projection the closer lookup reads.
type fakeTaskRowClient struct {
	rows   []pkg.VaultAPIRow
	err    error
	calls  int
	fields []string
}

func (f *fakeTaskRowClient) List(context.Context, string) ([]pkg.VaultAPIRow, error) {
	return nil, nil
}

func (f *fakeTaskRowClient) ListAll(context.Context, string) ([]pkg.VaultAPIRow, error) {
	return nil, nil
}

func (f *fakeTaskRowClient) ListFields(
	_ context.Context,
	_ string,
	fields []string,
) ([]pkg.VaultAPIRow, error) {
	f.calls++
	f.fields = fields
	if f.err != nil {
		return nil, f.err
	}
	return f.rows, nil
}

func (f *fakeTaskRowClient) ListRunning(context.Context, string) ([]pkg.VaultAPIRow, error) {
	return nil, nil
}

func (f *fakeTaskRowClient) Page(
	context.Context,
	string,
	string,
	string,
) (pkg.VaultAPIPage, error) {
	return pkg.VaultAPIPage{}, nil
}

var _ = ginkgo.Describe("ReclassifyIdle", func() {
	closer := func(text string) func(fleetboard.FeedRecord) string {
		return func(fleetboard.FeedRecord) string { return text }
	}
	noPost := func(string) string { return "" }

	ginkgo.It("leaves a non-idle record untouched", func() {
		rec := fleetboard.FeedRecord{SessionID: "s1", Kind: "permission"}
		got := fleetboard.ReclassifyIdle(rec, closer("approve: x"), noPost)
		gomega.Expect(got.Kind).To(gomega.Equal("permission"))
	})

	ginkgo.It("leaves an idle record whose closer is absent, nothing or parked", func() {
		idle := fleetboard.FeedRecord{SessionID: "s1", Kind: "idle"}
		for _, text := range []string{"", "nothing", "later (on CI green): merge"} {
			got := fleetboard.ReclassifyIdle(idle, closer(text), noPost)
			gomega.Expect(got.Kind).To(gomega.Equal("idle"), "closer %q", text)
		}
	})

	ginkgo.It("leaves an idle record whose ask was already posted", func() {
		idle := fleetboard.FeedRecord{SessionID: "s1", Kind: "idle"}
		got := fleetboard.ReclassifyIdle(idle, closer("approve: rm"), func(string) string { return "approve: rm" })
		gomega.Expect(got.Kind).To(gomega.Equal("idle"))
	})

	ginkgo.It("promotes an idle record with a new ask to a question", func() {
		idle := fleetboard.FeedRecord{SessionID: "s1", Kind: "idle"}
		got := fleetboard.ReclassifyIdle(idle, closer("approve: rm -rf build"), noPost)
		gomega.Expect(got.Kind).To(gomega.Equal("question"))
		gomega.Expect(got.Detail).To(gomega.Equal("approve: rm -rf build"))
	})

	ginkgo.It("normalizes the closer before the nothing and echo tests", func() {
		idle := fleetboard.FeedRecord{SessionID: "s1", Kind: "idle"}
		got := fleetboard.ReclassifyIdle(idle, closer("   nothing   "), noPost)
		gomega.Expect(got.Kind).To(gomega.Equal("idle"), "whitespace-padded nothing stays idle")

		got = fleetboard.ReclassifyIdle(idle, closer("  approve: rm  "), func(string) string { return "approve: rm" })
		gomega.Expect(got.Kind).To(gomega.Equal("idle"), "padded echo of the posted closer stays idle")
	})
})

var _ = ginkgo.Describe("TaskStatusFromCloser", func() {
	text := func(s string) func(fleetboard.FeedRecord) string {
		return func(fleetboard.FeedRecord) string { return s }
	}
	rows := []pkg.VaultAPIRow{
		{Vault: "V", Path: "25 Tasks/Some Task.md", Title: "Some Task", Status: "completed"},
		{Vault: "V", Path: "25 Tasks/A+B Task.md", Title: "A+B Task", Status: "in_progress"},
	}

	ginkgo.It("reads the anchored task's status from the vault-api rows", func() {
		closer := "📌 Task: [Some Task](obsidian://open?vault=V&file=25%20Tasks%2FSome%20Task)"
		got := fleetboard.TaskStatusFromCloser(fleetboard.FeedRecord{}, text(closer), rows)
		gomega.Expect(got).To(gomega.Equal("completed"))
	})

	ginkgo.It("matches the linked folder path, not only a duplicate file name", func() {
		withDuplicate := append([]pkg.VaultAPIRow{
			{Vault: "V", Path: "24 Tasks/Some Task.md", Title: "Some Task", Status: "in_progress"},
		}, rows...)
		in25 := "📌 Task: [Some Task](obsidian://open?vault=V&file=25%20Tasks%2FSome%20Task)"
		gomega.Expect(fleetboard.TaskStatusFromCloser(fleetboard.FeedRecord{}, text(in25), withDuplicate)).
			To(gomega.Equal("completed"))
		in24 := "📌 Task: [Some Task](obsidian://open?vault=V&file=24%20Tasks%2FSome%20Task)"
		gomega.Expect(fleetboard.TaskStatusFromCloser(fleetboard.FeedRecord{}, text(in24), withDuplicate)).
			To(gomega.Equal("in_progress"))
	})

	ginkgo.It("takes the client's row over a disagreeing page on disk", func() {
		// The page on disk says in_progress while the index row says completed; the
		// reader must never open the page, so the client's answer wins.
		vault, err := os.MkdirTemp("", "fleetboard-vault")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		defer func() { _ = os.RemoveAll(vault) }()
		gomega.Expect(os.MkdirAll(filepath.Join(vault, "25 Tasks"), 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(
			filepath.Join(vault, "25 Tasks", "Some Task.md"),
			[]byte("---\nstatus: in_progress\n---\nbody"), 0o644,
		)).To(gomega.Succeed())
		client := &fakeTaskRowClient{rows: rows}
		loaded := fleetboard.TaskStatusRows(context.Background(), client)
		closer := "📌 Task: [Some Task](obsidian://open?vault=V&file=25%20Tasks%2FSome%20Task)"
		gomega.Expect(fleetboard.TaskStatusFromCloser(fleetboard.FeedRecord{}, text(closer), loaded)).
			To(gomega.Equal("completed"))
		gomega.Expect(client.calls).To(gomega.Equal(1))
		gomega.Expect(client.fields).To(gomega.ContainElement("status"))
	})

	ginkgo.It("returns empty when there is no link or no row matches", func() {
		gomega.Expect(fleetboard.TaskStatusFromCloser(
			fleetboard.FeedRecord{}, text("no link here"), rows)).To(gomega.BeEmpty())

		missing := "📌 Task: [X](obsidian://open?vault=V&file=25%20Tasks%2FMissing)"
		gomega.Expect(fleetboard.TaskStatusFromCloser(
			fleetboard.FeedRecord{}, text(missing), rows)).To(gomega.BeEmpty())
		gomega.Expect(fleetboard.TaskStatusFromCloser(
			fleetboard.FeedRecord{}, text(missing), nil)).To(gomega.BeEmpty())
	})

	ginkgo.It("keeps the gate open when vault-api is unavailable", func() {
		client := &fakeTaskRowClient{err: pkg.ErrVaultAPIUnavailable}
		loaded := fleetboard.TaskStatusRows(context.Background(), client)
		gomega.Expect(loaded).To(gomega.BeNil())
		closer := "📌 Task: [Some Task](obsidian://open?vault=V&file=25%20Tasks%2FSome%20Task)"
		status := fleetboard.TaskStatusFromCloser(fleetboard.FeedRecord{}, text(closer), loaded)
		gomega.Expect(status).To(gomega.BeEmpty())
		rec := fleetboard.FeedRecord{SessionID: "s1", Kind: "question"}
		gomega.Expect(fleetboard.IsReapable(
			rec, nil, func(fleetboard.FeedRecord) string { return status })).To(gomega.BeFalse())
	})

	ginkgo.It("refuses a link that escapes the vault", func() {
		escape := "📌 Task: [X](obsidian://open?vault=V&file=../outside)"
		// A row named outside exists — otherwise the assertion passes on a missing
		// name and proves nothing.
		withOutside := append([]pkg.VaultAPIRow{
			{Vault: "V", Path: "outside.md", Title: "outside", Status: "completed"},
		}, rows...)
		gomega.Expect(fleetboard.TaskStatusFromCloser(
			fleetboard.FeedRecord{}, text(escape), withOutside)).To(gomega.BeEmpty())
	})

	ginkgo.It("decodes a path like the Python: + stays a plus", func() {
		plus := "📌 Task: [X](obsidian://open?vault=V&file=25%20Tasks%2FA+B%20Task)"
		gomega.Expect(fleetboard.TaskStatusFromCloser(
			fleetboard.FeedRecord{}, text(plus), rows)).To(gomega.Equal("in_progress"))
	})
})
