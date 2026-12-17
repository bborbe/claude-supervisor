// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package panewake_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/panewake"
)

// fixtureCase is one row of `testdata/panewake/fixtures.json`, captured from
// `scripts/pane-wake.py` by `testdata/panewake/capture.py` before the port.
type fixtureCase struct {
	Name          string                `json:"name"`
	Argv          []string              `json:"argv"`
	Records       []panewake.LiveRecord `json:"records"`
	LivenessError string                `json:"liveness_error"`
	Panes         []struct {
		PaneID  json.Number `json:"pane_id"`
		TTYName string      `json:"tty_name"`
	} `json:"panes"`
	PanesError bool                 `json:"panes_error"`
	PS         []string             `json:"ps"`
	PSError    bool                 `json:"ps_error"`
	Screens    map[string][]*string `json:"screens"`
	SendExit   int                  `json:"send_exit"`
	Attention  []struct {
		Name string         `json:"name"`
		Body map[string]any `json:"body"`
	} `json:"attention_files"`
	Poll *struct {
		Stdout string `json:"stdout"`
		Exit   int    `json:"exit"`
	} `json:"poll"`
	WorkerRecord *struct {
		SessionID string `json:"session_id"`
		Subject   string `json:"subject"`
		Branch    string `json:"branch"`
		Vault     string `json:"vault"`
	} `json:"worker_record"`
	State *struct {
		Stdout string `json:"stdout"`
		Exit   int    `json:"exit"`
	} `json:"state"`
	Quiet *struct {
		Stdout string `json:"stdout"`
		Exit   int    `json:"exit"`
	} `json:"quiet"`
	Env struct {
		SelfSession *string `json:"self_session"`
		SelfPane    *string `json:"self_pane"`
	} `json:"env"`
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
	Exit   int    `json:"exit"`
}

func loadFixtureCases() []fixtureCase {
	body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "panewake", "fixtures.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []fixtureCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

// fixtureEffects rebuilds the exact inputs the capture gave the Python.
//
//nolint:gocognit,funlen // one builder per fixture edge; the branches are the captured inputs
func fixtureEffects(test fixtureCase, dir string) panewake.Effects {
	attentionDir := filepath.Join(dir, "attention")
	gomega.Expect(os.MkdirAll(attentionDir, 0o750)).To(gomega.Succeed())
	for _, item := range test.Attention {
		body, err := json.Marshal(item.Body)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(filepath.Join(attentionDir, item.Name), body, 0o600)).
			To(gomega.Succeed())
	}

	counters := map[string]int{}
	readPane := func(_ context.Context, paneID string) *string {
		screens := test.Screens[paneID]
		if len(screens) == 0 {
			return nil
		}
		index := counters[paneID]
		if index >= len(screens) {
			index = len(screens) - 1
		}
		counters[paneID] = counters[paneID] + 1
		return screens[index]
	}

	poll := func(_ context.Context, _ string) *string {
		if test.Poll == nil || test.Poll.Exit != 0 {
			return nil
		}
		lines := panewakeLines(test.Poll.Stdout)
		if len(lines) == 0 {
			return nil
		}
		value := lines[0]
		return &value
	}

	selfSession, selfPane := "", ""
	if test.Env.SelfSession != nil {
		selfSession = *test.Env.SelfSession
	}
	if test.Env.SelfPane != nil {
		selfPane = *test.Env.SelfPane
	}

	return panewake.Effects{
		LiveRecords: func(_ context.Context) ([]panewake.LiveRecord, string) {
			if test.LivenessError != "" {
				return nil, "liveness-oracle.py exited 1: " + test.LivenessError
			}
			return test.Records, ""
		},
		Panes: func(_ context.Context) ([]panewake.Pane, bool) {
			if test.PanesError {
				return nil, false
			}
			panes := make([]panewake.Pane, 0, len(test.Panes))
			for _, pane := range test.Panes {
				panes = append(panes, panewake.Pane{
					ID:  pane.PaneID.String(),
					TTY: pane.TTYName,
				})
			}
			return panes, true
		},
		PIDTTYs: func(_ context.Context, _ []int) (map[int]string, bool) {
			if test.PSError {
				return nil, false
			}
			ttys := map[int]string{}
			for _, line := range test.PS {
				fields := strings.Fields(line)
				if len(fields) != 2 {
					continue
				}
				pid, err := strconv.Atoi(fields[0])
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				ttys[pid] = fields[1]
			}
			return ttys, true
		},
		ReadPane: readPane,
		OpenCard: func(ctx context.Context, sessionID string) *string {
			return panewake.OpenCardFromDir(ctx, sessionID, attentionDir, poll)
		},
		SubjectOf: func(sessionID string) (string, string, string, bool) {
			if test.WorkerRecord == nil || test.WorkerRecord.SessionID != sessionID {
				return "", "", "", false
			}
			return test.WorkerRecord.Subject, test.WorkerRecord.Branch,
				test.WorkerRecord.Vault, true
		},
		ManagerLiveness: func(_ context.Context, _, _, _ string) (string, bool) {
			if test.State == nil {
				return "", false
			}
			return test.State.Stdout, test.State.Exit == 0
		},
		ManagerQuiet: func(_ context.Context, _, _ string) (string, bool) {
			if test.Quiet == nil {
				return "", false
			}
			return test.Quiet.Stdout, test.Quiet.Exit == 0
		},
		SendText: func(_ context.Context, _, _ string) (int, error) {
			if test.SendExit != 0 {
				return test.SendExit, nil
			}
			return 0, nil
		},
		Sleep:       func(_ context.Context, _ time.Duration) {},
		SelfSession: selfSession,
		SelfPane:    selfPane,
	}
}

// panewakeLines mirrors Python's `(text or "").strip().splitlines()`.
func panewakeLines(text string) []string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "\n")
}

var _ = ginkgo.Describe("panewake parity", func() {
	ginkgo.It("replays every captured case byte-identically on stdout, stderr and exit code", func() {
		for _, test := range loadFixtureCases() {
			dir := ginkgo.GinkgoT().TempDir()
			fx := fixtureEffects(test, dir)
			var out, errOut bytes.Buffer
			code := panewake.Run(context.Background(), test.Argv, &out, &errOut, fx)
			gomega.Expect(out.String()).To(gomega.Equal(test.Stdout), "case %q stdout", test.Name)
			gomega.Expect(errOut.String()).To(gomega.Equal(test.Stderr), "case %q stderr", test.Name)
			gomega.Expect(code).To(gomega.Equal(test.Exit), "case %q exit", test.Name)
		}
	})

	ginkgo.It("covers every exit-code class and every skip class", func() {
		cases := loadFixtureCases()
		gomega.Expect(len(cases)).To(gomega.BeNumerically(">=", 10))
		exits := map[int]bool{}
		text := strings.Builder{}
		for _, test := range cases {
			exits[test.Exit] = true
			text.WriteString(test.Stdout)
		}
		gomega.Expect(exits).To(gomega.HaveKey(0))
		gomega.Expect(exits).To(gomega.HaveKey(1))
		gomega.Expect(exits).To(gomega.HaveKey(2))
		for _, verdict := range []string{
			"skip:self", "skip:fleet-manager", "skip:pusher", "skip:not-live",
			"skip:no-pane", "skip:open-card", "skip:sleeping", "skip:blocked",
			"skip:spinner", "delivered",
		} {
			gomega.Expect(text.String()).To(gomega.ContainSubstring(`"`+verdict+`"`), verdict)
		}
	})
})

var _ = ginkgo.Describe("vault root and subject record", func() {
	ginkgo.It("resolves a bare vault name under the Obsidian root", func() {
		gomega.Expect(panewake.VaultRoot("private-personal", "/tmp/obs")).
			To(gomega.Equal("/tmp/obs/private-personal"))
		gomega.Expect(panewake.VaultRoot("/vaults/x", "/tmp/obs")).To(gomega.Equal("/vaults/x"))
		gomega.Expect(panewake.VaultRoot("", "/tmp/obs")).To(gomega.Equal(""))
	})

	ginkgo.It("reads the worker-manager record and refuses one without subject or branch", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.WriteFile(filepath.Join(dir, "a.json"),
			[]byte(`{"subject":"Goal X","branch":"goal","vault":"private-personal"}`), 0o600)).
			To(gomega.Succeed())
		subject, branch, vault, ok := panewake.SubjectOf(dir, "a")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(subject).To(gomega.Equal("Goal X"))
		gomega.Expect(branch).To(gomega.Equal("goal"))
		gomega.Expect(vault).To(gomega.Equal("private-personal"))

		gomega.Expect(os.WriteFile(filepath.Join(dir, "b.json"),
			[]byte(`{"subject":"Goal X"}`), 0o600)).To(gomega.Succeed())
		_, _, _, ok = panewake.SubjectOf(dir, "b")
		gomega.Expect(ok).To(gomega.BeFalse())

		_, _, _, ok = panewake.SubjectOf(dir, "missing")
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("treats a cleared card as no card and an unreadable poll as open", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.WriteFile(filepath.Join(dir, "s1-0.open.json"),
			[]byte(`{"item_id":"x","cleared_by":{"event":"UserPromptSubmit"}}`), 0o600)).
			To(gomega.Succeed())
		open := func(context.Context, string) *string { value := "OPEN"; return &value }
		gomega.Expect(panewake.OpenCardFromDir(context.Background(), "s1", dir, open)).
			To(gomega.BeNil())

		dir2 := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.WriteFile(filepath.Join(dir2, "s1-0.open.json"),
			[]byte(`{"item_id":"x"}`), 0o600)).To(gomega.Succeed())
		card := panewake.OpenCardFromDir(context.Background(), "s1", dir2,
			func(context.Context, string) *string { return nil })
		gomega.Expect(card).NotTo(gomega.BeNil())
		gomega.Expect(*card).To(gomega.Equal("x"))
	})
})
