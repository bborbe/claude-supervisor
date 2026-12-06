// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// fakeVaultProbePoster records every card the job posts.
type fakeVaultProbePoster struct {
	posts []AttentionPostRequest
}

func (f *fakeVaultProbePoster) Post(_ context.Context, request AttentionPostRequest) (string, error) {
	f.posts = append(f.posts, request)
	return "card-" + strconv.Itoa(len(f.posts)), nil
}

// fakeVaultProbeCards answers the history lookup from a fixed map.
type fakeVaultProbeCards struct {
	existing map[string]string
	err      error
}

func (f *fakeVaultProbeCards) ExistingCard(
	_ context.Context, _ string, dedupKey string,
) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	return f.existing[dedupKey], nil
}

// chmodDenied creates a vault whose TasksDir exists but cannot be read, and
// restores the mode on cleanup so the temp dir can be removed.
func chmodDenied() Vault {
	root := ginkgo.GinkgoT().TempDir()
	tasks := filepath.Join(root, "25 Tasks")
	gomega.Expect(os.MkdirAll(tasks, 0o755)).To(gomega.Succeed())
	gomega.Expect(os.Chmod(tasks, 0o000)).To(gomega.Succeed())
	ginkgo.DeferCleanup(func() { _ = os.Chmod(tasks, 0o755) })
	return Vault{Name: "private-personal", Path: root, TasksDir: "25 Tasks"}
}

var _ = ginkgo.Describe("vault read probe", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
	})

	ginkgo.It("reports a real permission failure from a chmod 0o000 directory", func() {
		vault := chmodDenied()

		failures := (&VaultReadProbe{Vaults: []Vault{vault}}).Probe(ctx)

		gomega.Expect(failures).To(gomega.HaveLen(1))
		gomega.Expect(failures[0].Vault).To(gomega.Equal("private-personal"))
		gomega.Expect(failures[0].PermissionDenied).To(gomega.BeTrue())
		gomega.Expect(failures[0].Err.Error()).To(gomega.ContainSubstring("permission denied"))
	})

	ginkgo.It("reports nothing for a readable vault", func() {
		root := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.MkdirAll(filepath.Join(root, "25 Tasks"), 0o755)).To(gomega.Succeed())
		vault := Vault{Name: "private-personal", Path: root, TasksDir: "25 Tasks"}

		failures := (&VaultReadProbe{Vaults: []Vault{vault}}).Probe(ctx)

		gomega.Expect(failures).To(gomega.BeEmpty())
	})

	ginkgo.It("classifies a missing directory as non-permission", func() {
		vault := Vault{
			Name:     "private-personal",
			Path:     filepath.Join(ginkgo.GinkgoT().TempDir(), "gone"),
			TasksDir: "25 Tasks",
		}

		failures := (&VaultReadProbe{Vaults: []Vault{vault}}).Probe(ctx)

		gomega.Expect(failures).To(gomega.HaveLen(1))
		gomega.Expect(failures[0].PermissionDenied).To(gomega.BeFalse())
	})

	ginkgo.It("cards a permission outage exactly once across two ticks", func() {
		vault := chmodDenied()
		poster := &fakeVaultProbePoster{}
		cards := &fakeVaultProbeCards{existing: map[string]string{}}
		var lines []string
		job := &VaultProbeJob{
			Vaults: []Vault{vault},
			Poster: poster,
			Cards:  cards,
			Now:    func() time.Time { return time.Date(2026, 12, 6, 12, 0, 0, 0, time.Local) },
			Logf:   func(line string) { lines = append(lines, line) },
		}

		job.TickAndLog(ctx)
		job.TickAndLog(ctx)

		gomega.Expect(poster.posts).To(gomega.HaveLen(1))
		gomega.Expect(poster.posts[0].ProducerID).To(gomega.Equal(VaultProbeProducerID))
		gomega.Expect(poster.posts[0].DedupKey).To(gomega.ContainSubstring("private-personal"))
		gomega.Expect(strings.Join(lines, "\n")).To(gomega.ContainSubstring("card=card-1"))
	})

	ginkgo.It("posts no card for a clean probe", func() {
		root := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.MkdirAll(filepath.Join(root, "25 Tasks"), 0o755)).To(gomega.Succeed())
		poster := &fakeVaultProbePoster{}
		job := &VaultProbeJob{
			Vaults: []Vault{{Name: "private-personal", Path: root, TasksDir: "25 Tasks"}},
			Poster: poster,
			Cards:  &fakeVaultProbeCards{existing: map[string]string{}},
			Logf:   func(string) {},
		}

		job.TickAndLog(ctx)

		gomega.Expect(poster.posts).To(gomega.BeEmpty())
	})

	ginkgo.It("does not re-post when the history already holds the card", func() {
		vault := chmodDenied()
		now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.Local)
		key := vaultProbeDedupKey(now, []VaultProbeFailure{
			{Vault: "private-personal", Path: "x", Err: os.ErrPermission, PermissionDenied: true},
		})
		poster := &fakeVaultProbePoster{}
		job := &VaultProbeJob{
			Vaults: []Vault{vault},
			Poster: poster,
			Cards:  &fakeVaultProbeCards{existing: map[string]string{key: "old-card"}},
			Now:    func() time.Time { return now },
			Logf:   func(string) {},
		}

		job.TickAndLog(ctx)

		gomega.Expect(poster.posts).To(gomega.BeEmpty())
	})
})
