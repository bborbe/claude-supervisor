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
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

const deliberateEndSessionID = "abababab-7777-4777-8777-777777777777"

// deliberateEndFixture is the writer→resolver seam: the close path writes the
// stop record and clears the subject page's `running` field, and the ownership
// resolver reads that page back through `manager-liveness --state`.
type deliberateEndFixture struct {
	root       string
	stateDir   string
	managerDir string
	vaultDir   string
	pagePath   string
	registry   string
}

func newDeliberateEndFixture() *deliberateEndFixture {
	root := ginkgo.GinkgoT().TempDir()
	fixture := &deliberateEndFixture{
		root:       root,
		stateDir:   filepath.Join(root, "sweep-gate"),
		managerDir: filepath.Join(root, "worker-manager"),
		vaultDir:   filepath.Join(root, "private-personal"),
		registry:   filepath.Join(root, "registry"),
	}
	fixture.pagePath = filepath.Join(fixture.vaultDir, "24 Goals", "Some Goal.md")
	for _, dir := range []string{
		fixture.stateDir, fixture.managerDir, fixture.registry,
		filepath.Join(fixture.vaultDir, "24 Goals"),
	} {
		gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
	}
	gomega.Expect(os.WriteFile(fixture.pagePath, []byte("---\nrunning: true\n---\n"), 0o600)).
		To(gomega.Succeed())
	return fixture
}

func (f *deliberateEndFixture) writeRegistration() {
	raw, err := json.Marshal(map[string]any{
		"subject": "Some Goal", "branch": "goal", "vault": f.vaultDir,
	})
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(os.WriteFile(
		filepath.Join(f.managerDir, deliberateEndSessionID+".json"), raw, 0o600,
	)).To(gomega.Succeed())
}

func (f *deliberateEndFixture) writeVaultCLI(body string) string {
	path := filepath.Join(f.root, "vault-cli")
	gomega.Expect(os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755)).
		To(gomega.Succeed())
	return path
}

func (f *deliberateEndFixture) startSession() {
	child := exec.Command("sleep", "300")
	gomega.Expect(child.Start()).To(gomega.Succeed())
	waited := make(chan struct{})
	go func() {
		defer ginkgo.GinkgoRecover()
		_ = child.Wait()
		close(waited)
	}()
	ginkgo.DeferCleanup(func() {
		_ = child.Process.Kill()
		<-waited
	})
	raw, err := json.Marshal(map[string]any{
		"sessionId": deliberateEndSessionID, "pid": child.Process.Pid,
		"kind": "interactive", "entrypoint": "sdk-cli", "status": "idle", "name": "m1",
	})
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(os.WriteFile(filepath.Join(f.registry, "a.json"), raw, 0o600)).
		To(gomega.Succeed())
}

func (f *deliberateEndFixture) deps(clearer managerfleet.RunningClearer) managerfleet.CloseDeps {
	return managerfleet.CloseDeps{
		RegistryDir:      f.registry,
		ProjectsDir:      filepath.Join(f.root, "projects"),
		Store:            emptyStore,
		Lister:           fixtureLister{known: true},
		WorkerManagerDir: f.managerDir,
		Marker:           pkg.NewStanddownMarkerWriter(),
		RunningClearer:   clearer,
		Anchor: &managerfleet.VaultAnchor{Client: fakeVault{
			rows: map[string][]pkg.VaultAPIRow{
				"goal": {{ID: "g1", SessionID: deliberateEndSessionID, Status: "completed"}},
			},
		}},
	}
}

func (f *deliberateEndFixture) ownership() pkg.Ownership {
	probes := pkg.OwnershipProbes{
		SessionVerdict: func(context.Context, string) (string, error) {
			return pkg.SessionVerdictAbsent, nil
		},
		LoopState: pkg.NewLoopStateProbe(pkg.NewInProcessManagerLiveness()),
		Registration: func(sessionID string) (string, string, string) {
			return pkg.ManagerRegistrationIn(f.managerDir, sessionID)
		},
		RegistrationVault: func(sessionID string) string {
			return pkg.ManagerRegistrationVaultIn(f.managerDir, sessionID)
		},
	}
	return pkg.OfSession(context.Background(), probes, deliberateEndSessionID, "", "")
}

func (f *deliberateEndFixture) pageText() string {
	raw, err := os.ReadFile(f.pagePath)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return string(raw)
}

func (f *deliberateEndFixture) stoppedMarker() string {
	return filepath.Join(f.stateDir, "goal--some-goal.stopped")
}

// jsonStopped is `manager-liveness --json`'s `stopped` field for the fixture subject.
func (f *deliberateEndFixture) jsonStopped() bool {
	out, _, code, err := pkg.NewInProcessManagerLiveness()(
		context.Background(), "--json", "--subject", "Some Goal", "--branch", "goal",
		"--vault", f.vaultDir,
	)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(code).To(gomega.Equal(0), out)
	var view struct {
		Stopped bool `json:"stopped"`
	}
	gomega.Expect(json.Unmarshal([]byte(strings.TrimSpace(out)), &view)).To(gomega.Succeed())
	return view.Stopped
}

var _ = ginkgo.Describe("the deliberate-end stop seam", func() {
	var fixture *deliberateEndFixture

	ginkgo.BeforeEach(func() {
		fixture = newDeliberateEndFixture()
		ginkgo.GinkgoT().Setenv("MANAGER_LIVENESS_STATE_DIR", fixture.stateDir)
		// The stop verb refuses while its caller holds live workers; a test process
		// has no workers to lose, so it names no caller.
		ginkgo.GinkgoT().Setenv("CLAUDE_CODE_SESSION_ID", "")
		ginkgo.GinkgoT().Setenv("CLAUDE_SESSION_ID", "")
	})

	ginkgo.It("resolves a closed manager as not-owner/loop-stopped", func() {
		fixture.writeRegistration()
		fixture.startSession()
		vaultCLI := fixture.writeVaultCLI(
			"printf '%s\\n' '---' 'running: false' '---' > '" + fixture.pagePath + "'",
		)
		deps := fixture.deps(managerfleet.VaultCLIRunningClearer{Binary: vaultCLI})

		verdict := managerfleet.RunClose(context.Background(), deps, deliberateEndSessionID, false, false)

		gomega.Expect(verdict.ExitCode).To(gomega.Equal(0), strings.Join(verdict.Lines, "\n"))
		gomega.Expect(verdict.Lines).To(gomega.ContainElement("   🛑 stop reset epoch: goal--some-goal"))
		gomega.Expect(fixture.stoppedMarker()).NotTo(gomega.BeAnExistingFile())
		gomega.Expect(fixture.pageText()).To(gomega.ContainSubstring("running: false"))

		ownership := fixture.ownership()
		gomega.Expect(ownership.Verdict).To(gomega.Equal(pkg.OwnershipNotOwner))
		gomega.Expect(ownership.Reason).To(gomega.Equal("loop-stopped"))
	})

	ginkgo.It("reports a failed running clear and still returns the slug", func() {
		fixture.writeRegistration()
		fixture.startSession()
		vaultCLI := fixture.writeVaultCLI("echo 'vault not found' >&2\nexit 1")
		deps := fixture.deps(managerfleet.VaultCLIRunningClearer{Binary: vaultCLI})

		verdict := managerfleet.RunClose(context.Background(), deps, deliberateEndSessionID, false, false)

		output := strings.Join(verdict.Lines, "\n")
		gomega.Expect(verdict.ExitCode).To(gomega.Equal(0), output)
		gomega.Expect(verdict.Lines).To(gomega.ContainElement("   🛑 stop reset epoch: goal--some-goal"))
		gomega.Expect(output).To(gomega.ContainSubstring("running not cleared"))
		gomega.Expect(output).To(gomega.ContainSubstring("vault not found"))
		gomega.Expect(fixture.pageText()).To(gomega.ContainSubstring("running: true"))
	})

	ginkgo.It("still resolves a crash as session-absent", func() {
		fixture.writeRegistration()

		ownership := fixture.ownership()

		gomega.Expect(ownership.Verdict).To(gomega.Equal(pkg.OwnershipNotOwner))
		gomega.Expect(ownership.Reason).To(gomega.Equal("session-absent"))
		gomega.Expect(ownership.Reason).NotTo(gomega.Equal("loop-stopped"))
	})

	ginkgo.It("records no deliberate end for a session with no registration", func() {
		fixture.startSession()
		clearer := &fakeRunningClearer{}
		deps := fixture.deps(clearer)

		verdict := managerfleet.RunClose(context.Background(), deps, deliberateEndSessionID, false, false)

		gomega.Expect(verdict.ExitCode).To(gomega.Equal(0), strings.Join(verdict.Lines, "\n"))
		gomega.Expect(clearer.calls).To(gomega.BeEmpty())
		gomega.Expect(fixture.stoppedMarker()).NotTo(gomega.BeAnExistingFile())
		entries, err := os.ReadDir(fixture.stateDir)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(entries).To(gomega.BeEmpty())
		gomega.Expect(fixture.jsonStopped()).To(gomega.BeFalse())
	})

	ginkgo.It("does not treat an unreadable legacy marker as a deliberate end", func() {
		// The stop path writes the page's `running: false`; a leftover `.stopped`
		// marker is not read, so an unreadable one does not stand the subject down.
		marker := fixture.stoppedMarker()
		gomega.Expect(os.WriteFile(marker, []byte("garbage"), 0o600)).To(gomega.Succeed())
		gomega.Expect(os.Chmod(marker, 0o000)).To(gomega.Succeed())
		ginkgo.DeferCleanup(func() {
			_ = os.Chmod(marker, 0o600)
		})

		gomega.Expect(fixture.jsonStopped()).To(gomega.BeFalse())
	})
})
