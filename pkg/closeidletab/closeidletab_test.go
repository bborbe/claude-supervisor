// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package closeidletab

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
)

// capturedCase is one `scripts/close-idle-tab.py` invocation captured by
// `testdata/capture_close_idle_tab.py`: the fabricated inputs and the Python's
// own stdout, stderr and exit code.
type capturedCase struct {
	Name     string   `json:"name"`
	Argv     []string `json:"argv"`
	Registry struct {
		Readable bool `json:"readable"`
		Entries  []struct {
			File   string         `json:"file"`
			Record map[string]any `json:"record"`
		} `json:"entries"`
	} `json:"registry"`
	Attention struct {
		Kind    string           `json:"kind"`
		Payload []map[string]any `json:"payload"`
	} `json:"attention"`
	Holds     map[string]any `json:"holds"`
	AlivePIDs []int          `json:"alive_pids"`
	Watchers  map[string]struct {
		Readable bool     `json:"readable"`
		Children []string `json:"children"`
	} `json:"watchers"`
	Worktree struct {
		Verdict string   `json:"verdict"`
		Tracked []string `json:"tracked"`
	} `json:"worktree"`
	OtherOccupants int `json:"other_occupants"`
	Classify       struct {
		Branch string `json:"branch"`
		Closer string `json:"closer"`
	} `json:"classify"`
	Task struct {
		Carried  bool `json:"carried"`
		Complete bool `json:"complete"`
		Open     bool `json:"open"`
	} `json:"task"`
	NowMs  int64 `json:"now_ms"`
	Expect struct {
		Stdout   string `json:"stdout"`
		Stderr   string `json:"stderr"`
		ExitCode int    `json:"exit_code"`
	} `json:"expect"`
}

// fixtureAnchor answers the task gate from the captured case.
type fixtureAnchor struct {
	sessionID string
	carried   bool
	complete  bool
	open      bool
	// others are other session ids the search found, so an unanchored case can
	// still show a non-empty search.
	others []string
}

func (a fixtureAnchor) Sessions(context.Context) (map[string]bool, bool) {
	carried := map[string]bool{}
	for _, sessionID := range a.others {
		carried[sessionID] = true
	}
	if a.carried {
		carried[a.sessionID] = true
	}
	return carried, a.complete
}

func (a fixtureAnchor) Open(context.Context, string) bool { return a.open }

func (a fixtureAnchor) GateUncarded(context.Context, string) bool { return false }

func readCloseIdleTabGolden() []capturedCase {
	file, err := os.Open("testdata/golden.jsonl")
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	defer file.Close()
	var rows []capturedCase
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var row capturedCase
		gomega.Expect(json.Unmarshal([]byte(line), &row)).To(gomega.Succeed())
		rows = append(rows, row)
	}
	gomega.Expect(scanner.Err()).NotTo(gomega.HaveOccurred())
	return rows
}

func readCloseIdleTabHeldOut() []capturedCase {
	data, err := os.ReadFile("testdata/held_out.json")
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var rows []capturedCase
	gomega.Expect(json.Unmarshal(data, &rows)).To(gomega.Succeed())
	return rows
}

// runCaptured replays one captured case through closeidletab.Run with the seams
// pinned to the captured readings.
func runCaptured(c capturedCase) (string, string, int) {
	var out, errBuf bytes.Buffer
	alive := make(map[int]bool, len(c.AlivePIDs))
	for _, pid := range c.AlivePIDs {
		alive[pid] = true
	}
	sessionID := ""
	if len(c.Argv) > 0 {
		sessionID = c.Argv[0]
	}
	holdsPath := filepath.Join(ginkgo.GinkgoT().TempDir(), "session-holds.json")
	holdsData, marshalErr := json.Marshal(c.Holds)
	gomega.Expect(marshalErr).NotTo(gomega.HaveOccurred())
	gomega.Expect(os.WriteFile(holdsPath, holdsData, 0o600)).To(gomega.Succeed())
	deps := Deps{
		AttentionURL: "http://127.0.0.1:1",
		HoldStore:    holdsPath,
		Now:          time.UnixMilli(c.NowMs),
		Anchor: fixtureAnchor{
			sessionID: sessionID,
			carried:   c.Task.Carried,
			complete:  c.Task.Complete,
			open:      c.Task.Open,
		},
		Entries: func(dir string) ([]sessionidentity.Record, bool) {
			if !c.Registry.Readable {
				return nil, false
			}
			records := make([]sessionidentity.Record, 0, len(c.Registry.Entries))
			for _, entry := range c.Registry.Entries {
				records = append(records, sessionidentity.Record{
					Path: filepath.Join(dir, entry.File),
					Data: entry.Record,
				})
			}
			return records, true
		},
		PidAlive: func(pid int) bool { return alive[pid] },
		OpenCards: func(
			ctx context.Context, baseURL, sid string,
		) ([]Card, bool) {
			if c.Attention.Kind != "server" {
				return nil, false
			}
			cards := make([]Card, 0, len(c.Attention.Payload))
			for _, item := range c.Attention.Payload {
				if fmt.Sprint(item["producer_id"]) != sid {
					continue
				}
				if fmt.Sprint(item["state"]) != "open" {
					continue
				}
				cards = append(cards, Card{
					ItemID:     fmt.Sprint(item["item_id"]),
					ProducerID: sid,
					State:      "open",
				})
			}
			return cards, true
		},
		Watchers: func(ctx context.Context, pid int) ([]string, bool) {
			watcher, ok := c.Watchers[strconv.Itoa(pid)]
			if !ok {
				return nil, true
			}
			return watcher.Children, watcher.Readable
		},
		WorktreeProbe: func(ctx context.Context, cwd string) (string, []string) {
			return c.Worktree.Verdict, c.Worktree.Tracked
		},
		OtherOccupants: func(
			records []sessionidentity.Record, cwd, sid string,
		) int {
			return c.OtherOccupants
		},
		Classify: func(
			transcriptPath, entrypoint, sid string, get managerfleet.StoreGetter,
		) (string, string) {
			return c.Classify.Branch, c.Classify.Closer
		},
	}
	code := Run(context.Background(), c.Argv, &out, &errBuf, deps)
	return out.String(), errBuf.String(), code
}

var _ = ginkgo.Describe("close-idle-tab parity", func() {
	for _, c := range readCloseIdleTabGolden() {
		captured := c
		ginkgo.It("replays the captured Python output: "+captured.Name, func() {
			stdout, stderr, code := runCaptured(captured)
			gomega.Expect(stdout).To(gomega.Equal(captured.Expect.Stdout))
			gomega.Expect(stderr).To(gomega.Equal(captured.Expect.Stderr))
			gomega.Expect(code).To(gomega.Equal(captured.Expect.ExitCode))
		})
	}
	for _, c := range readCloseIdleTabHeldOut() {
		captured := c
		ginkgo.It("replays the held-out Python output: "+captured.Name, func() {
			stdout, stderr, code := runCaptured(captured)
			gomega.Expect(stdout).To(gomega.Equal(captured.Expect.Stdout))
			gomega.Expect(stderr).To(gomega.Equal(captured.Expect.Stderr))
			gomega.Expect(code).To(gomega.Equal(captured.Expect.ExitCode))
		})
	}
})

// passingDeps returns deps whose guards all pass up to the task gate, so a test
// can drive the task gate directly.
func passingDeps(sid string, anchor managerfleet.AnchorReader) Deps {
	now := time.Unix(2000, 0)
	return Deps{
		Anchor: anchor,
		Now:    now,
		Entries: func(dir string) ([]sessionidentity.Record, bool) {
			return []sessionidentity.Record{{
				Path: filepath.Join(dir, "1.json"),
				Data: map[string]any{
					"sessionId":       sid,
					"pid":             4321,
					"status":          "idle",
					"entrypoint":      "cli",
					"statusUpdatedAt": float64(now.Add(-time.Hour).UnixMilli()),
				},
			}}, true
		},
		PidAlive:      func(pid int) bool { return true },
		OpenCards:     func(ctx context.Context, baseURL, sessionID string) ([]Card, bool) { return nil, true },
		Watchers:      func(ctx context.Context, pid int) ([]string, bool) { return nil, true },
		WorktreeProbe: func(ctx context.Context, cwd string) (string, []string) { return "clean", nil },
		OtherOccupants: func(records []sessionidentity.Record, cwd, sid string) int {
			return 0
		},
		Classify: func(
			transcriptPath, entrypoint, sid string, get managerfleet.StoreGetter,
		) (string, string) {
			return "mid-work", "(none)"
		},
	}
}

var _ = ginkgo.Describe("close-idle-tab task gate", func() {
	ginkgo.It("refuses task-terminal when the session's page is closed", func() {
		var out, errBuf bytes.Buffer
		code := Run(
			context.Background(),
			[]string{"sid-terminal"},
			&out, &errBuf,
			passingDeps("sid-terminal", fixtureAnchor{
				sessionID: "sid-terminal", carried: true, complete: true, open: false,
			}),
		)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("task-terminal"))
	})

	ginkgo.It("refuses task-unresolved when the anchor search was incomplete", func() {
		var out, errBuf bytes.Buffer
		code := Run(
			context.Background(),
			[]string{"sid-incomplete"},
			&out, &errBuf,
			passingDeps("sid-incomplete", fixtureAnchor{
				sessionID: "sid-incomplete", carried: false, complete: false, open: false,
			}),
		)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("task-unresolved"))
	})

	ginkgo.It("refuses task-unresolved when no anchor reader is wired", func() {
		var out, errBuf bytes.Buffer
		code := Run(
			context.Background(),
			[]string{"sid-nowire"},
			&out, &errBuf,
			passingDeps("sid-nowire", nil),
		)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("task-unresolved"))
	})

	ginkgo.It("refuses task-unresolved when the search found no page at all", func() {
		var out, errBuf bytes.Buffer
		code := Run(
			context.Background(),
			[]string{"sid-emptysearch"},
			&out, &errBuf,
			passingDeps("sid-emptysearch", fixtureAnchor{
				sessionID: "sid-emptysearch", carried: false, complete: true, open: true,
			}),
		)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("task-unresolved"))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("no page carries any session id"))
	})
})

// fakePane resolves every pid to the next scripted pane id; the last one repeats.
type fakePane struct {
	panes []string
	calls int
}

func (p *fakePane) PaneFor(context.Context, int) (string, error) {
	index := p.calls
	if index >= len(p.panes) {
		index = len(p.panes) - 1
	}
	p.calls++
	return p.panes[index], nil
}

// successDeps is passingDeps plus a resolvable pane, a KillPane recorder and a
// transcript lookup that finds one.
func successDeps(
	sid string, anchor managerfleet.AnchorReader, panes ...string,
) (Deps, *[]string) {
	killed := &[]string{}
	deps := passingDeps(sid, anchor)
	deps.Pane = &fakePane{panes: panes}
	deps.KillPane = func(ctx context.Context, paneID string) error {
		*killed = append(*killed, paneID)
		return nil
	}
	deps.ResolveTranscript = func(cwd, sessionID string) string {
		return filepath.Join("/tmp/transcripts", sessionID+".jsonl")
	}
	return deps, killed
}

var _ = ginkgo.Describe("close-idle-tab success path", func() {
	ginkgo.It("dry-run names the pane and signals nothing", func() {
		deps, killed := successDeps("sid-ok", fixtureAnchor{
			sessionID: "sid-ok", carried: true, complete: true, open: true,
		}, "pane-7")
		var out, errBuf bytes.Buffer
		code := Run(context.Background(), []string{"sid-ok", "--dry-run"}, &out, &errBuf, deps)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.Equal("✅ would close pane pane-7 (session sid-ok)\n"))
		gomega.Expect(*killed).To(gomega.BeEmpty())
	})

	ginkgo.It("closes the pane and keeps the task", func() {
		deps, killed := successDeps("sid-7", fixtureAnchor{
			sessionID: "sid-7", carried: true, complete: true, open: true,
		}, "pane-7")
		var out, errBuf bytes.Buffer
		code := Run(context.Background(), []string{"sid-7"}, &out, &errBuf, deps)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(*killed).To(gomega.Equal([]string{"pane-7"}))
		gomega.Expect(out.String()).To(gomega.Equal(
			"✅ closed pane pane-7 (session sid-7); task stays in_progress, " +
				"claude_session_id kept, transcript sid-7.jsonl intact\n",
		))
	})

	ginkgo.It("closes an unanchored session and names unanchored-closed", func() {
		deps, killed := successDeps("sid-un", fixtureAnchor{
			sessionID: "sid-un", carried: false, complete: true, open: true,
			others: []string{"sid-other"},
		}, "pane-7")
		var out, errBuf bytes.Buffer
		code := Run(context.Background(), []string{"sid-un"}, &out, &errBuf, deps)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(*killed).To(gomega.Equal([]string{"pane-7"}))
		gomega.Expect(out.String()).To(gomega.Equal(
			"unanchored-closed\n" +
				"✅ closed pane pane-7 (session sid-un); no page owned it, so there is " +
				"no task state to preserve; transcript sid-un.jsonl intact\n",
		))
	})

	ginkgo.It("aborts when the pane changed before the kill", func() {
		deps, killed := successDeps("sid-7", fixtureAnchor{
			sessionID: "sid-7", carried: true, complete: true, open: true,
		}, "pane-7", "pane-9")
		var out, errBuf bytes.Buffer
		code := Run(context.Background(), []string{"sid-7"}, &out, &errBuf, deps)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(*killed).To(gomega.BeEmpty())
		gomega.Expect(out.String()).To(gomega.ContainSubstring(
			"the pane for sid-7 changed before the kill (pane pane-7 → pane-9",
		))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("nothing was signalled"))
	})

	ginkgo.It("reports a missing transcript after the pane closed", func() {
		deps, killed := successDeps("sid-7", fixtureAnchor{
			sessionID: "sid-7", carried: true, complete: true, open: true,
		}, "pane-7")
		deps.ResolveTranscript = func(cwd, sessionID string) string { return "" }
		var out, errBuf bytes.Buffer
		code := Run(context.Background(), []string{"sid-7"}, &out, &errBuf, deps)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(*killed).To(gomega.Equal([]string{"pane-7"}))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("no transcript was found for sid-7"))
	})
})
