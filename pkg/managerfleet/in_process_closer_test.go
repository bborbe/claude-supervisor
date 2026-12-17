// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

var _ = ginkgo.Describe("the in-process closer", func() {
	// The contract SessionCloser sets: a refusal is a token plus a sentence and a
	// nil error; only a closer that could not RUN returns an error.
	ginkgo.It("reports an unwired close as a refusal, not an error", func() {
		closer := managerfleet.NewInProcessCloser(managerfleet.CloseDeps{})

		refusal, detail, err := closer.Close(context.Background(), "sid")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(refusal).To(gomega.Equal(managerfleet.TokenNotWired))
		gomega.Expect(detail).NotTo(gomega.BeEmpty())
	})

	// `is_subject_stopped`'s stand-down branch, reached through the entry point
	// main_jobs.go calls. The page is still `in_progress`, so the status arm alone
	// would refuse `task-not-terminal`; only the stop permits the close. The pid is
	// a throwaway child, so the close itself runs for real.
	ginkgo.It("closes a stood-down task through the production constructor", func() {
		child := exec.Command("sleep", "300")
		gomega.Expect(child.Start()).To(gomega.Succeed())
		// Reaped concurrently: an unreaped child stays visible to kill(pid, 0) and
		// would read as "survived SIGTERM".
		waited := make(chan struct{})
		go func() {
			defer ginkgo.GinkgoRecover()
			_ = child.Wait()
			close(waited)
		}()

		sessionID := "55555555-0000-0000-0000-00000000000a"
		root := ginkgo.GinkgoT().TempDir()
		registryDir := filepath.Join(root, "registry")
		gomega.Expect(os.MkdirAll(registryDir, 0o755)).To(gomega.Succeed())
		record, err := json.Marshal(map[string]any{
			"sessionId":  sessionID,
			"pid":        child.Process.Pid,
			"kind":       "interactive",
			"entrypoint": "sdk-cli",
			"status":     "idle",
			"name":       "w1",
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(filepath.Join(registryDir, "a.json"), record, 0o600)).To(gomega.Succeed())

		deps := managerfleet.CloseDeps{
			RegistryDir: registryDir,
			ProjectsDir: filepath.Join(root, "projects"),
			Store:       emptyStore,
			Lister:      fixtureLister{known: true},
			Anchor: &managerfleet.VaultAnchor{Client: fakeVault{
				rows: map[string][]pkg.VaultAPIRow{
					"task": {{ID: "t1", SessionID: sessionID, Status: "in_progress"}},
				},
				pages: map[string]pkg.VaultAPIPage{
					"t1": {Frontmatter: map[string]any{"running": false}},
				},
			}},
		}

		refusal, detail, closeErr := managerfleet.NewInProcessCloser(deps).Close(context.Background(), sessionID)

		gomega.Expect(closeErr).To(gomega.BeNil())
		gomega.Expect(refusal).To(gomega.BeEmpty(), "detail: %s", detail)
		<-waited
	})

	// `write_standdown_marker`'s branch, reached through the close entry point: a
	// manager that is closed deliberately must leave a marker, or the next round
	// reads it as a crash. The registration supplies the subject and branch, so the
	// marker is keyed exactly as the resolver reads it.
	ginkgo.It("writes the deliberate-end marker for a registered manager", func() {
		child := exec.Command("sleep", "300")
		gomega.Expect(child.Start()).To(gomega.Succeed())
		waited := make(chan struct{})
		go func() {
			defer ginkgo.GinkgoRecover()
			_ = child.Wait()
			close(waited)
		}()

		sessionID := "66666666-0000-0000-0000-00000000000b"
		root := ginkgo.GinkgoT().TempDir()
		registryDir := filepath.Join(root, "registry")
		gomega.Expect(os.MkdirAll(registryDir, 0o755)).To(gomega.Succeed())
		record, err := json.Marshal(map[string]any{
			"sessionId": sessionID, "pid": child.Process.Pid, "kind": "interactive",
			"entrypoint": "sdk-cli", "status": "idle", "name": "m1",
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(filepath.Join(registryDir, "a.json"), record, 0o600)).To(gomega.Succeed())

		managerDir := filepath.Join(root, "worker-manager")
		gomega.Expect(os.MkdirAll(managerDir, 0o755)).To(gomega.Succeed())
		registration, err := json.Marshal(map[string]any{
			"subject": "Waiting Goal", "branch": "goal",
			"vault": "/Users/x/Documents/Obsidian/Private-Personal",
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(filepath.Join(managerDir, sessionID+".json"), registration, 0o600)).To(gomega.Succeed())

		marker := &fakeMarker{slug: "waiting-goal--goal"}
		clearer := &fakeRunningClearer{}
		deps := managerfleet.CloseDeps{
			RegistryDir:      registryDir,
			ProjectsDir:      filepath.Join(root, "projects"),
			Store:            emptyStore,
			Lister:           fixtureLister{known: true},
			WorkerManagerDir: managerDir,
			Marker:           marker,
			RunningClearer:   clearer,
			Anchor: &managerfleet.VaultAnchor{Client: fakeVault{
				rows: map[string][]pkg.VaultAPIRow{
					"goal": {{ID: "g1", SessionID: sessionID, Status: "completed"}},
				},
			}},
		}

		refusal, detail, closeErr := managerfleet.NewInProcessCloser(deps).Close(context.Background(), sessionID)

		gomega.Expect(closeErr).To(gomega.BeNil())
		gomega.Expect(refusal).To(gomega.BeEmpty(), "detail: %s", detail)
		gomega.Expect(marker.written).To(gomega.Equal([]string{"Waiting Goal/goal"}))
		gomega.Expect(clearer.calls).To(gomega.Equal([]string{"goal/private-personal/Waiting Goal"}))
		<-waited
	})

	// A worker owns no loop, so a fabricated marker would suppress a legitimate
	// restart of the task it was working.
	ginkgo.It("writes no marker for a session with no registration", func() {
		child := exec.Command("sleep", "300")
		gomega.Expect(child.Start()).To(gomega.Succeed())
		waited := make(chan struct{})
		go func() {
			defer ginkgo.GinkgoRecover()
			_ = child.Wait()
			close(waited)
		}()

		sessionID := "77777777-0000-0000-0000-00000000000c"
		root := ginkgo.GinkgoT().TempDir()
		registryDir := filepath.Join(root, "registry")
		gomega.Expect(os.MkdirAll(registryDir, 0o755)).To(gomega.Succeed())
		record, err := json.Marshal(map[string]any{
			"sessionId": sessionID, "pid": child.Process.Pid, "kind": "interactive",
			"entrypoint": "sdk-cli", "status": "idle", "name": "w9",
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(filepath.Join(registryDir, "a.json"), record, 0o600)).To(gomega.Succeed())

		marker := &fakeMarker{slug: "should-not-happen"}
		deps := managerfleet.CloseDeps{
			RegistryDir:      registryDir,
			ProjectsDir:      filepath.Join(root, "projects"),
			Store:            emptyStore,
			Lister:           fixtureLister{known: true},
			WorkerManagerDir: filepath.Join(root, "worker-manager"),
			Marker:           marker,
			Anchor: &managerfleet.VaultAnchor{Client: fakeVault{
				rows: map[string][]pkg.VaultAPIRow{
					"task": {{ID: "t1", SessionID: sessionID, Status: "completed"}},
				},
			}},
		}

		refusal, _, closeErr := managerfleet.NewInProcessCloser(deps).Close(context.Background(), sessionID)

		gomega.Expect(closeErr).To(gomega.BeNil())
		gomega.Expect(refusal).To(gomega.BeEmpty())
		gomega.Expect(marker.written).To(gomega.BeEmpty())
		<-waited
	})
})

// fakeMarker records the stand-down markers the close path wrote.
type fakeMarker struct {
	slug    string
	written []string
}

func (f *fakeMarker) WriteStanddown(_ context.Context, subject, branch string) (string, error) {
	f.written = append(f.written, subject+"/"+branch)
	return f.slug, nil
}

// fakeRunningClearer records the page clears the close path asked for.
type fakeRunningClearer struct {
	calls []string
}

func (f *fakeRunningClearer) ClearRunning(_ context.Context, kind, vault, subject string) error {
	f.calls = append(f.calls, kind+"/"+vault+"/"+subject)
	return nil
}
