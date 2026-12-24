// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

// The detached-dtach close branch: a session whose WezTerm pane is gone has no
// pane to kill, so close-worker closes it through its dtach socket instead
// (closeDtachSession, reached when PaneFor resolves no pane). This fixture
// drives the production RunClose path against a real detached `dtach -n`
// session. The ps parsing is local on purpose: pkg/dtach.go did not exist at
// the pre-fix revision a441e2ebf, so the fixture must compile there and fail on
// behaviour (the pane-only `pane-close-unported` refusal), not on a missing
// symbol.

var _ = ginkgo.Describe("closing a detached dtach-held session", func() {
	var (
		root        string
		socket      string
		serverPID   int
		childPID    int
		sessionID   string
		registryDir string
	)

	ginkgo.BeforeEach(func() {
		if _, err := exec.LookPath("dtach"); err != nil {
			ginkgo.Skip("dtach is not installed")
		}
		root = ginkgo.GinkgoT().TempDir()
		socket = filepath.Join(root, "cc-test.sock")
		serverPID, childPID = startDetachedDtach(socket)
		ginkgo.DeferCleanup(func() { stopDetachedDtach(socket, serverPID, childPID) })

		sessionID = "0f6c2f1a-0000-4000-8000-000000000001"
		registryDir = filepath.Join(root, "registry")
		gomega.Expect(os.MkdirAll(registryDir, 0o755)).To(gomega.Succeed())
		record, err := json.Marshal(map[string]any{
			"sessionId":  sessionID,
			"pid":        childPID,
			"kind":       "interactive",
			"entrypoint": "cli",
			"status":     "idle",
			"name":       "dtach-worker",
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(filepath.Join(registryDir, "a.json"), record, 0o600)).To(gomega.Succeed())
	})

	ginkgo.It("closes a finished detached dtach session through its dtach socket", func() {
		pane := &detachedPane{}
		verdict := managerfleet.RunClose(
			context.Background(),
			detachedCloseDeps(root, registryDir, sessionID, pane, false),
			sessionID, false, false,
		)

		gomega.Expect(verdict.ExitCode).To(gomega.Equal(0),
			"token=%q detail=%q lines=%v", verdict.Token, verdict.Detail, verdict.Lines)
		gomega.Expect(verdict.Token).To(gomega.BeEmpty())
		gomega.Expect(pane.asked).To(gomega.ContainElement(childPID),
			"the pane lookup must be tried before the dtach fallback")
		gomega.Eventually(func() bool {
			_, err := os.Stat(socket)
			return os.IsNotExist(err)
		}, 10*time.Second).Should(gomega.BeTrue(), "the dtach socket must be gone after the close")
		gomega.Eventually(func() error {
			return syscall.Kill(childPID, 0)
		}, 10*time.Second).Should(gomega.Equal(syscall.ESRCH), "the dtach child must be gone after the close")
	})

	ginkgo.DescribeTable("a finished detached session that last asked the operator for something",
		func(closer, pane, wantToken string) {
			projects := filepath.Join(root, "projects", "p")
			gomega.Expect(os.MkdirAll(projects, 0o755)).To(gomega.Succeed())
			writeTranscript(projects, sessionID+".jsonl", closer)
			deps := detachedCloseDeps(root, registryDir, sessionID, &detachedPane{}, false)
			deps.Pane = &detachedPane{id: pane}

			verdict := managerfleet.RunClose(context.Background(), deps, sessionID, true, false)

			gomega.Expect(verdict.Token).To(gomega.Equal(wantToken), verdict.Detail)
		},
		ginkgo.Entry("/exit", "👤 You: you run: `/exit`", "", ""),
		ginkgo.Entry("/exit with a period", "👤 You: you run: `/exit`.", "", ""),
		ginkgo.Entry("/exit with a reason", "👤 You: you run: `/exit` — the pane cannot close itself", "", ""),
		ginkgo.Entry("/exit, but it has a pane", "👤 You: you run: `/exit`", "137", managerfleet.TokenGateHeld),
		ginkgo.Entry("another command", "👤 You: you run: `gh auth login`", "", managerfleet.TokenGateHeld),
		ginkgo.Entry("/exit and more", "👤 You: you run: `/exit` and restart the host", "", managerfleet.TokenGateHeld),
		ginkgo.Entry("/exit then another command", "👤 You: you run: `/exit` — then `/clear`", "", managerfleet.TokenGateHeld),
		ginkgo.Entry("/exit then an instruction after a dash", "👤 You: you run: `/exit` — then restart the host", "", managerfleet.TokenGateHeld),
		ginkgo.Entry("/exit then a question after a dash", "👤 You: you run: `/exit` — or should I wait?", "", managerfleet.TokenGateHeld),
		ginkgo.Entry("/exit then an instruction after a period", "👤 You: you run: `/exit`. Also run make deploy", "", managerfleet.TokenGateHeld),
		ginkgo.Entry("/exit then an instruction in parentheses", "👤 You: you run: `/exit` (then restart the daemon)", "", managerfleet.TokenGateHeld),
		ginkgo.Entry("/exit with a reason and a second sentence", "👤 You: you run: `/exit` — the pane cannot close itself. Also run make deploy", "", managerfleet.TokenGateHeld),
		ginkgo.Entry("/exit with a reason and a semicolon question", "👤 You: you run: `/exit` — the pane cannot close itself; should I wait", "", managerfleet.TokenGateHeld),
		ginkgo.Entry("/exit with a reason and a comma instruction", "👤 You: you run: `/exit` — the pane is gone, restart the daemon", "", managerfleet.TokenGateHeld),
		ginkgo.Entry("/exit with a reason joined by and", "👤 You: you run: `/exit` — the pane cannot close itself and the tab is gone", "", managerfleet.TokenGateHeld),
		ginkgo.Entry("a question", "👤 You: pick — 1. ship · 2. wait", "", managerfleet.TokenGateHeld),
	)

	ginkgo.It("closes a detached dtach session whose last closer was /exit", func() {
		projects := filepath.Join(root, "projects", "p")
		gomega.Expect(os.MkdirAll(projects, 0o755)).To(gomega.Succeed())
		writeTranscript(projects, sessionID+".jsonl", "👤 You: you run: `/exit` — the pane cannot close itself")
		verdict := managerfleet.RunClose(
			context.Background(),
			detachedCloseDeps(root, registryDir, sessionID, &detachedPane{}, false),
			sessionID, false, false,
		)
		gomega.Expect(verdict.ExitCode).To(gomega.Equal(0), "token=%q detail=%q", verdict.Token, verdict.Detail)
		gomega.Eventually(func() bool {
			_, err := os.Stat(socket)
			return os.IsNotExist(err)
		}, 10*time.Second).Should(gomega.BeTrue(), "the dtach socket must be gone after the close")
		gomega.Eventually(func() error {
			return syscall.Kill(childPID, 0)
		}, 10*time.Second).Should(gomega.Equal(syscall.ESRCH), "the dtach child must be gone after the close")
	})

	ginkgo.It("keeps gate-held when the pane lookup fails or is unwired", func() {
		projects := filepath.Join(root, "projects", "p")
		gomega.Expect(os.MkdirAll(projects, 0o755)).To(gomega.Succeed())
		writeTranscript(projects, sessionID+".jsonl", "👤 You: you run: `/exit`")
		deps := detachedCloseDeps(root, registryDir, sessionID, &detachedPane{}, false)
		deps.Pane = failingPane{}
		verdict := managerfleet.RunClose(context.Background(), deps, sessionID, true, false)
		gomega.Expect(verdict.Token).To(gomega.Equal(managerfleet.TokenGateHeld), verdict.Detail)
		deps.Pane = nil
		verdict = managerfleet.RunClose(context.Background(), deps, sessionID, true, false)
		gomega.Expect(verdict.Token).To(gomega.Equal(managerfleet.TokenGateHeld), verdict.Detail)
	})

	ginkgo.It("refuses a detached dtach session whose task is still in progress, leaving it alive", func() {
		pane := &detachedPane{}
		verdict := managerfleet.RunClose(
			context.Background(),
			detachedCloseDeps(root, registryDir, sessionID, pane, true),
			sessionID, false, false,
		)

		gomega.Expect(verdict.ExitCode).To(gomega.Equal(1))
		gomega.Expect(verdict.Token).To(gomega.Equal(managerfleet.TokenTaskNotTerminal))
		gomega.Expect(syscall.Kill(childPID, 0)).To(gomega.Succeed(),
			"a refused close must leave the session alive")
		_, err := os.Stat(socket)
		gomega.Expect(err).NotTo(gomega.HaveOccurred(), "the dtach socket must survive a refused close")
	})
})

// detachedCloseDeps wires the production close path with a fake anchor, a
// liveness reader with no workers and a pane resolver that finds no pane —
// the detached dtach shape.
func detachedCloseDeps(
	root, registryDir, sessionID string,
	pane *detachedPane,
	open bool,
) managerfleet.CloseDeps {
	return managerfleet.CloseDeps{
		RegistryDir: registryDir,
		ProjectsDir: filepath.Join(root, "projects"),
		Store:       managerfleet.StoreGetter(func(string) (any, error) { return []any{}, nil }),
		Lister:      detachedLister{},
		Anchor: detachedAnchor{
			carried: map[string]bool{sessionID: true},
			open:    map[string]bool{sessionID: open},
		},
		Pane: pane,
	}
}

// detachedAnchor answers the task guards from fixed maps.
type detachedAnchor struct {
	carried map[string]bool
	open    map[string]bool
}

func (a detachedAnchor) Sessions(context.Context) (map[string]bool, bool) {
	return a.carried, true
}

func (a detachedAnchor) Open(_ context.Context, sessionID string) bool {
	return a.open[sessionID]
}

func (a detachedAnchor) GateUncarded(context.Context, string) bool { return false }

// detachedLister reports no live workers for the session.
type detachedLister struct{}

func (detachedLister) LiveWorkers(context.Context, string) ([]string, bool) {
	return nil, true
}

// detachedPane resolves every pid to one pane id — none for a detached session.
type detachedPane struct {
	id    string // "" when it has none
	asked []int
}

func (p *detachedPane) PaneFor(_ context.Context, pid int) (string, error) {
	p.asked = append(p.asked, pid)
	return p.id, nil
}

// failingPane reports an unreadable pane list, which must keep the gate held.
type failingPane struct{}

func (failingPane) PaneFor(context.Context, int) (string, error) {
	return "", errors.New("wezterm down")
}

// startDetachedDtach starts `dtach -n <socket> sleep 300` — a detached session
// with no attach client and no pane — and returns the dtach server pid and its
// child pid read from the process table.
func startDetachedDtach(socket string) (serverPID, childPID int) {
	gomega.Expect(exec.Command("dtach", "-n", socket, "sleep", "300").Run()).To(gomega.Succeed())
	gomega.Eventually(func() int { return dtachServerPID(socket) }, 5*time.Second).
		ShouldNot(gomega.BeZero(), "no dtach server for %s", socket)
	serverPID = dtachServerPID(socket)
	gomega.Eventually(func() int { return dtachChildPID(serverPID) }, 5*time.Second).
		ShouldNot(gomega.BeZero(), "no child under dtach server %d", serverPID)
	childPID = dtachChildPID(serverPID)
	return serverPID, childPID
}

// stopDetachedDtach ends the dtach session a failed or partial fixture left
// behind: SIGTERM the child, wait for the socket to disappear, then the server.
func stopDetachedDtach(socket string, serverPID, childPID int) {
	_ = syscall.Kill(childPID, syscall.SIGTERM)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(socket); os.IsNotExist(err) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = syscall.Kill(serverPID, syscall.SIGTERM)
}

type detachedProc struct {
	pid  int
	ppid int
	args string
}

func detachedProcs() []detachedProc {
	out, err := exec.Command("ps", "-axww", "-o", "pid=,ppid=,args=").Output()
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	procs := make([]detachedProc, 0)
	for line := range strings.SplitSeq(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		pid, pidErr := strconv.Atoi(fields[0])
		ppid, ppidErr := strconv.Atoi(fields[1])
		if pidErr != nil || ppidErr != nil {
			continue
		}
		procs = append(procs, detachedProc{
			pid:  pid,
			ppid: ppid,
			args: strings.Join(fields[2:], " "),
		})
	}
	return procs
}

func dtachServerPID(socket string) int {
	for _, proc := range detachedProcs() {
		if strings.Contains(proc.args, "dtach") && strings.Contains(proc.args, socket) {
			return proc.pid
		}
	}
	return 0
}

func dtachChildPID(serverPID int) int {
	for _, proc := range detachedProcs() {
		if proc.ppid == serverPID && !strings.Contains(proc.args, "dtach") {
			return proc.pid
		}
	}
	return 0
}
