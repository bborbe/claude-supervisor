// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet_test

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

// nonTerminalFixture is one live, idle, headless session whose task page is still
// `in_progress` — the exact shape a Stop is clicked on. The pid is a throwaway
// `sleep`, so a close runs for real and a refusal leaves it running.
type nonTerminalFixture struct {
	deps      managerfleet.CloseDeps
	sessionID string
	child     *exec.Cmd
	waited    chan struct{}
}

func newNonTerminalFixture(status string, anchorErr error) *nonTerminalFixture {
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

	sessionID := "77777777-0000-0000-0000-00000000000c"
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

	rows := map[string][]pkg.VaultAPIRow{}
	if anchorErr == nil {
		rows["task"] = []pkg.VaultAPIRow{{ID: "t1", SessionID: sessionID, Status: status}}
	}
	return &nonTerminalFixture{
		sessionID: sessionID,
		child:     child,
		waited:    waited,
		deps: managerfleet.CloseDeps{
			RegistryDir: registryDir,
			ProjectsDir: filepath.Join(root, "projects"),
			Store:       emptyStore,
			Lister:      fixtureLister{known: true},
			Anchor:      &managerfleet.VaultAnchor{Client: fakeVault{rows: rows, err: anchorErr}},
		},
	}
}

// stopOnSuccess reaps the child and fails the spec when it outlived the close.
func (f *nonTerminalFixture) stopOnSuccess() {
	f.child.Process.Kill() //nolint:errcheck // already gone after a real close
	<-f.waited
}

var _ = ginkgo.Describe("the operator-stop closer", func() {
	// The plain closer is what the park, `/supervisor:close` and the flagged tick's
	// auto-close run, and a live task is exactly what it must refuse.
	ginkgo.It("still refuses a non-terminal row through the plain closer", func() {
		fixture := newNonTerminalFixture("in_progress", nil)

		refusal, detail, err := managerfleet.NewInProcessCloser(fixture.deps).
			Close(context.Background(), fixture.sessionID)

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(refusal).To(gomega.Equal(managerfleet.TokenTaskNotTerminal))
		gomega.Expect(detail).To(gomega.ContainSubstring("non-terminal task"))
		fixture.stopOnSuccess()
	})

	// The Stop click is the one close that ends a live session on a live row: a
	// flagged row is reopened by the next tick, an unflagged one stays closed.
	ginkgo.It("closes a non-terminal row through the stop closer", func() {
		fixture := newNonTerminalFixture("in_progress", nil)

		refusal, detail, err := managerfleet.NewInProcessStopCloser(fixture.deps).
			Close(context.Background(), fixture.sessionID)

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(refusal).To(gomega.BeEmpty(), "detail: %s", detail)
		fixture.stopOnSuccess()
	})

	// An unreadable page search is `task-unresolved` for every other close; a Stop
	// is the operator's own act and does not depend on our ability to read the vault.
	ginkgo.It("closes through the stop closer even when the page search failed", func() {
		fixture := newNonTerminalFixture("in_progress", stderrors.New("vault-api unreachable"))

		refusal, detail, err := managerfleet.NewInProcessStopCloser(fixture.deps).
			Close(context.Background(), fixture.sessionID)

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(refusal).To(gomega.BeEmpty(), "detail: %s", detail)
		fixture.stopOnSuccess()
	})
})

// recordingSessionCloser records every session it was asked to close, so a spec
// can tell which closer a caller reached.
type recordingSessionCloser struct {
	refusal string
	detail  string
	seen    []string
}

func (c *recordingSessionCloser) Close(_ context.Context, sessionID string) (string, string, error) {
	c.seen = append(c.seen, sessionID)
	if c.refusal != "" {
		return c.refusal, c.detail, nil
	}
	return "", "", nil
}

var _ = ginkgo.Describe("the Stopper's two closers", func() {
	// The boundary this change draws: Stop is permissive, and the tick's auto-close
	// is not. A wiring that sent both to the same closer would read as fixed and
	// close held goal and topic rows that another row owns.
	ginkgo.It("sends Stop to the operator-stop closer and CloseGuarded to the plain one", func() {
		vault := &stopVaultCLI{sessionID: "sid-stop"}
		plain := &recordingSessionCloser{
			refusal: managerfleet.TokenTaskNotTerminal,
			detail:  "session sid-tick still holds a non-terminal task",
		}
		permissive := &recordingSessionCloser{}
		stopper := &managerfleet.Stopper{
			Driver:             &managerfleet.Driver{},
			VaultCLI:           vault,
			Closer:             plain,
			OperatorStopCloser: permissive,
		}

		result, err := stopper.Stop(context.Background(), "v", "task", "T")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(result.Result).To(gomega.Equal(managerfleet.StopClosed))
		gomega.Expect(permissive.seen).To(gomega.Equal([]string{"sid-stop"}))
		gomega.Expect(plain.seen).To(gomega.BeEmpty())

		token, _ := stopper.CloseGuarded(context.Background(), "task", "sid-tick")
		gomega.Expect(token).To(gomega.Equal("refused:" + managerfleet.TokenTaskNotTerminal))
		gomega.Expect(plain.seen).To(gomega.Equal([]string{"sid-tick"}))
		gomega.Expect(permissive.seen).To(gomega.Equal([]string{"sid-stop"}))
	})

	// A Stopper wired without the permissive closer keeps the old, guarded
	// behaviour rather than silently skipping the task gate.
	ginkgo.It("falls back to the plain closer when no operator-stop closer is wired", func() {
		vault := &stopVaultCLI{sessionID: "sid-stop"}
		plain := &recordingSessionCloser{
			refusal: managerfleet.TokenTaskNotTerminal,
			detail:  "session sid-stop still holds a non-terminal task",
		}
		stopper := &managerfleet.Stopper{
			Driver:   &managerfleet.Driver{},
			VaultCLI: vault,
			Closer:   plain,
		}

		result, err := stopper.Stop(context.Background(), "v", "task", "T")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(result.Result).To(gomega.Equal("refused:" + managerfleet.TokenTaskNotTerminal))
		gomega.Expect(plain.seen).To(gomega.Equal([]string{"sid-stop"}))
	})
})
