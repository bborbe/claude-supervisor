// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// fakeVaultProbePoster records every post attempt, and can be made to fail.
type fakeVaultProbePoster struct {
	posts    []AttentionPostRequest
	attempts int
	err      error
}

func (f *fakeVaultProbePoster) Post(
	_ context.Context, request AttentionPostRequest,
) (string, error) {
	f.attempts++
	if f.err != nil {
		return "", f.err
	}
	f.posts = append(f.posts, request)
	return "card-" + strconv.Itoa(len(f.posts)), nil
}

// fakeVaultProbeCards answers the history lookup and records what it was asked.
type fakeVaultProbeCards struct {
	existing map[string]string
	err      error
	calls    []string
}

func (f *fakeVaultProbeCards) ExistingCard(
	_ context.Context, producerID string, dedupKey string,
) (string, error) {
	f.calls = append(f.calls, producerID+"|"+dedupKey)
	if f.err != nil {
		return "", f.err
	}
	return f.existing[dedupKey], nil
}

// fakeVaultLister returns a fixed set, or a fixed error.
type fakeVaultLister struct {
	vaults []Vault
	err    error
}

func (f *fakeVaultLister) List(_ context.Context) ([]Vault, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.vaults, nil
}

// fakeReadDir denies the paths in `denied` with EACCES and allows the rest.
//
// The seam is used for the job-level specs so the dedupe, recovery and failure
// paths are deterministic: they must not depend on a real chmod, which a root
// process can read anyway.
type fakeReadDir struct {
	denied map[string]bool
	err    error
}

func (f *fakeReadDir) Read(path string) ([]os.DirEntry, error) {
	if f.err != nil {
		return nil, f.err
	}
	if f.denied[path] {
		return nil, &fs.PathError{Op: "open", Path: path, Err: syscall.EACCES}
	}
	return nil, nil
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
		if os.Geteuid() == 0 {
			ginkgo.Skip("chmod 0o000 does not deny root")
		}
		vault := chmodDenied()

		failures := (&VaultReadProbe{Vaults: []Vault{vault}}).Probe(ctx)

		gomega.Expect(failures).To(gomega.HaveLen(1))
		gomega.Expect(failures[0].Vault).To(gomega.Equal("private-personal"))
		gomega.Expect(failures[0].PermissionDenied).To(gomega.BeTrue())
		gomega.Expect(errors.Is(failures[0].Err, fs.ErrPermission)).To(gomega.BeTrue())
	})

	ginkgo.It("reports nothing for a readable vault", func() {
		root := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.MkdirAll(filepath.Join(root, "25 Tasks"), 0o755)).To(gomega.Succeed())
		vault := Vault{Name: "private-personal", Path: root, TasksDir: "25 Tasks"}

		failures := (&VaultReadProbe{Vaults: []Vault{vault}}).Probe(ctx)

		gomega.Expect(failures).To(gomega.BeEmpty())
	})

	ginkgo.It("skips a vault whose tasks directory does not exist", func() {
		vault := Vault{
			Name:     "private-personal",
			Path:     filepath.Join(ginkgo.GinkgoT().TempDir(), "gone"),
			TasksDir: "25 Tasks",
		}

		// Asserted on Probe, not ProbeResult, so the same spec is meaningful
		// against the old implementation: there it returned one failure, which is
		// the behaviour this change reverses.
		gomega.Expect((&VaultReadProbe{Vaults: []Vault{vault}}).Probe(ctx)).To(gomega.BeEmpty())
		gomega.Expect((&VaultReadProbe{Vaults: []Vault{vault}}).ProbeResult(ctx).Skipped).
			To(gomega.Equal([]string{"private-personal"}))
	})

	ginkgo.It("skips exactly the absent vaults and still reads the others", func() {
		root := ginkgo.GinkgoT().TempDir()
		readable := filepath.Join(root, "personal")
		gomega.Expect(os.MkdirAll(filepath.Join(readable, "25 Tasks"), 0o755)).To(gomega.Succeed())

		vaults := []Vault{
			{Name: "assistant-brogrammers", Path: filepath.Join(root, "brogrammers"), TasksDir: "Tasks"},
			{Name: "assistant-personal", Path: filepath.Join(root, "assistant"), TasksDir: "Tasks"},
			{Name: "private-gaming", Path: filepath.Join(root, "gaming"), TasksDir: "Tasks"},
			{Name: "private-trading", Path: filepath.Join(root, "trading"), TasksDir: "Tasks"},
			{Name: "private-personal", Path: readable, TasksDir: "25 Tasks"},
		}
		read := make([]string, 0)
		probe := &VaultReadProbe{
			Vaults: vaults,
			ReadDir: func(path string) ([]os.DirEntry, error) {
				read = append(read, path)
				return os.ReadDir(path)
			},
		}

		result := probe.ProbeResult(ctx)

		gomega.Expect(result.Failures).To(gomega.BeEmpty())
		gomega.Expect(result.Skipped).To(gomega.Equal([]string{
			"assistant-brogrammers",
			"assistant-personal",
			"private-gaming",
			"private-trading",
		}))
		gomega.Expect(read).To(gomega.ContainElement(filepath.Join(readable, "25 Tasks")))
	})

	ginkgo.It("reads the vault root when no TasksDir is configured, and skips an empty Path", func() {
		root := ginkgo.GinkgoT().TempDir()
		probe := &VaultReadProbe{
			Vaults: []Vault{
				{Name: "no-tasks-dir", Path: root},
				{Name: "no-path"},
			},
			ReadDir: func(path string) ([]os.DirEntry, error) {
				gomega.Expect(path).To(gomega.Equal(root))
				return nil, nil
			},
		}

		gomega.Expect(probe.Probe(ctx)).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("vault probe job", func() {
	var ctx context.Context
	var now time.Time

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		now = time.Date(2026, 12, 6, 12, 0, 0, 0, time.Local)
	})

	// deniedJob builds a job whose single vault is denied, with the fake seams.
	deniedJob := func(
		poster *fakeVaultProbePoster, cards *fakeVaultProbeCards, lines *[]string,
	) *VaultProbeJob {
		return &VaultProbeJob{
			Vaults:  []Vault{{Name: "private-personal", Path: "/vault", TasksDir: "25 Tasks"}},
			ReadDir: (&fakeReadDir{denied: map[string]bool{"/vault/25 Tasks": true}}).Read,
			Poster:  poster,
			Cards:   cards,
			Now:     func() time.Time { return now },
			Logf:    func(line string) { *lines = append(*lines, line) },
		}
	}

	ginkgo.It("cards a permission outage exactly once across two ticks", func() {
		poster := &fakeVaultProbePoster{}
		cards := &fakeVaultProbeCards{existing: map[string]string{}}
		var lines []string
		job := deniedJob(poster, cards, &lines)

		job.TickAndLog(ctx)
		job.TickAndLog(ctx)

		gomega.Expect(poster.posts).To(gomega.HaveLen(1))
		gomega.Expect(poster.posts[0].ProducerID).To(gomega.Equal(VaultProbeProducerID))
		gomega.Expect(poster.posts[0].DedupKey).To(gomega.ContainSubstring("private-personal"))
		gomega.Expect(strings.Join(lines, "\n")).To(gomega.ContainSubstring("card=card-1"))
	})

	ginkgo.It("posts no card for a clean probe", func() {
		poster := &fakeVaultProbePoster{}
		job := &VaultProbeJob{
			Vaults:  []Vault{{Name: "private-personal", Path: "/vault", TasksDir: "25 Tasks"}},
			ReadDir: (&fakeReadDir{denied: map[string]bool{}}).Read,
			Poster:  poster,
			Cards:   &fakeVaultProbeCards{existing: map[string]string{}},
			Logf:    func(string) {},
		}

		job.TickAndLog(ctx)

		gomega.Expect(poster.posts).To(gomega.BeEmpty())
		gomega.Expect(poster.attempts).To(gomega.Equal(0))
	})

	ginkgo.It("does not re-post when the history already holds the card", func() {
		key := vaultProbeDedupKey(now, []VaultProbeFailure{
			{Vault: "private-personal", Path: "/vault/25 Tasks", Err: syscall.EACCES, PermissionDenied: true},
		})
		poster := &fakeVaultProbePoster{}
		cards := &fakeVaultProbeCards{existing: map[string]string{key: "old-card"}}
		var lines []string
		job := deniedJob(poster, cards, &lines)

		job.TickAndLog(ctx)

		gomega.Expect(poster.posts).To(gomega.BeEmpty())
		// Positive control: the lookup really ran with this producer and key, so the
		// empty result is the dedupe working rather than the job never asking.
		gomega.Expect(cards.calls).To(gomega.HaveLen(1))
		gomega.Expect(cards.calls[0]).To(gomega.Equal(VaultProbeProducerID + "|" + key))
		gomega.Expect(strings.Join(lines, "\n")).To(gomega.ContainSubstring("result=denied"))
	})

	ginkgo.It("posts nothing and logs lookup-failed when the history cannot be read", func() {
		poster := &fakeVaultProbePoster{}
		cards := &fakeVaultProbeCards{err: errors.New("store down")}
		var lines []string
		job := deniedJob(poster, cards, &lines)

		job.TickAndLog(ctx)

		gomega.Expect(poster.posts).To(gomega.BeEmpty())
		gomega.Expect(strings.Join(lines, "\n")).To(gomega.ContainSubstring("result=lookup-failed"))
	})

	ginkgo.It("retries the post on the next tick after a post failure", func() {
		poster := &fakeVaultProbePoster{err: errors.New("board down")}
		cards := &fakeVaultProbeCards{existing: map[string]string{}}
		var lines []string
		job := deniedJob(poster, cards, &lines)

		job.TickAndLog(ctx)
		gomega.Expect(poster.attempts).To(gomega.Equal(1))
		gomega.Expect(poster.posts).To(gomega.BeEmpty())
		gomega.Expect(strings.Join(lines, "\n")).To(gomega.ContainSubstring("result=post-failed"))

		poster.err = nil
		job.TickAndLog(ctx)
		gomega.Expect(poster.attempts).To(gomega.Equal(2))
		gomega.Expect(poster.posts).To(gomega.HaveLen(1))
	})

	ginkgo.It("logs a recovery once and re-cards a later outage", func() {
		denied := &fakeReadDir{denied: map[string]bool{"/vault/25 Tasks": true}}
		poster := &fakeVaultProbePoster{}
		cards := &fakeVaultProbeCards{existing: map[string]string{}}
		var lines []string
		job := &VaultProbeJob{
			Vaults:  []Vault{{Name: "private-personal", Path: "/vault", TasksDir: "25 Tasks"}},
			ReadDir: denied.Read,
			Poster:  poster,
			Cards:   cards,
			Now:     func() time.Time { return now },
			Logf:    func(line string) { lines = append(lines, line) },
		}

		job.TickAndLog(ctx) // denied → card 1
		denied.denied = map[string]bool{}
		job.TickAndLog(ctx) // recovered
		job.TickAndLog(ctx) // quiet, no second recovery line
		denied.denied = map[string]bool{"/vault/25 Tasks": true}
		job.TickAndLog(ctx) // denied again → card 2

		gomega.Expect(poster.posts).To(gomega.HaveLen(2))
		gomega.Expect(strings.Count(strings.Join(lines, "\n"), "result=recovered")).To(gomega.Equal(1))
	})

	ginkgo.It("cards only the denied vault when the set is mixed", func() {
		poster := &fakeVaultProbePoster{}
		cards := &fakeVaultProbeCards{existing: map[string]string{}}
		var lines []string
		job := &VaultProbeJob{
			Vaults: []Vault{
				{Name: "allowed", Path: "/a", TasksDir: "tasks"},
				{Name: "denied", Path: "/b", TasksDir: "tasks"},
			},
			ReadDir: (&fakeReadDir{denied: map[string]bool{"/b/tasks": true}}).Read,
			Poster:  poster,
			Cards:   cards,
			Now:     func() time.Time { return now },
			Logf:    func(line string) { lines = append(lines, line) },
		}

		job.TickAndLog(ctx)

		gomega.Expect(poster.posts).To(gomega.HaveLen(1))
		gomega.Expect(poster.posts[0].Payload).To(gomega.ContainSubstring("denied"))
		gomega.Expect(poster.posts[0].Payload).NotTo(gomega.ContainSubstring("allowed"))
	})

	ginkgo.It("cards again on a later day", func() {
		poster := &fakeVaultProbePoster{}
		cards := &fakeVaultProbeCards{existing: map[string]string{}}
		var lines []string
		job := deniedJob(poster, cards, &lines)

		job.TickAndLog(ctx)
		now = now.AddDate(0, 0, 1)
		job.TickAndLog(ctx)

		gomega.Expect(poster.posts).To(gomega.HaveLen(2))
		gomega.Expect(poster.posts[0].DedupKey).NotTo(gomega.Equal(poster.posts[1].DedupKey))
	})

	ginkgo.It("logs list-failed and posts nothing when the vault list cannot be read", func() {
		poster := &fakeVaultProbePoster{}
		var lines []string
		job := &VaultProbeJob{
			Lister: &fakeVaultLister{err: errors.New("vault-cli failed")},
			Poster: poster,
			Cards:  &fakeVaultProbeCards{existing: map[string]string{}},
			Logf:   func(line string) { lines = append(lines, line) },
		}

		job.TickAndLog(ctx)

		gomega.Expect(poster.posts).To(gomega.BeEmpty())
		gomega.Expect(strings.Join(lines, "\n")).To(gomega.ContainSubstring("result=list-failed"))
	})

	ginkgo.It("probes the lister's vaults each tick", func() {
		lister := &fakeVaultLister{
			vaults: []Vault{{Name: "private-personal", Path: "/vault", TasksDir: "25 Tasks"}},
		}
		var lines []string
		job := &VaultProbeJob{
			Lister:  lister,
			ReadDir: (&fakeReadDir{denied: map[string]bool{}}).Read,
			Logf:    func(line string) { lines = append(lines, line) },
		}

		job.TickAndLog(ctx)
		lister.vaults = append(lister.vaults,
			Vault{Name: "seibert-personal", Path: "/vault2", TasksDir: "25 Tasks"})
		job.TickAndLog(ctx)

		gomega.Expect(strings.Join(lines, "\n")).To(gomega.ContainSubstring("vaults=1"))
		gomega.Expect(strings.Join(lines, "\n")).To(gomega.ContainSubstring("vaults=2"))
	})
})
