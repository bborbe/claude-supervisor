// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package jump_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/closerstatus"
	"github.com/bborbe/claude-supervisor/pkg/jump"
	"github.com/bborbe/claude-supervisor/pkg/wnmsurface"
)

func TestJump(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "jump suite")
}

const goldenRoot = "../../testdata/jump"

// fixtureCase is one row of testdata/jump/fixtures.jsonl, captured from the Python
// reference by testdata/jump/capture.py.
type fixtureCase struct {
	Group  string          `json:"group"`
	Case   string          `json:"case"`
	Input  json.RawMessage `json:"input"`
	Golden json.RawMessage `json:"golden"`
}

var fixturesByGroup = loadFixtures()

func loadFixtures() map[string][]fixtureCase {
	file, err := os.Open(filepath.Join(goldenRoot, "fixtures.jsonl"))
	if err != nil {
		panic(err)
	}
	defer func() { _ = file.Close() }()
	out := map[string][]fixtureCase{}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var c fixtureCase
		if err := json.Unmarshal(line, &c); err != nil {
			panic(err)
		}
		out[c.Group] = append(out[c.Group], c)
	}
	if err := scanner.Err(); err != nil {
		panic(err)
	}
	return out
}

func cases(group string) []fixtureCase {
	list := fixturesByGroup[group]
	Expect(list).NotTo(BeEmpty(), "no golden cases for %s", group)
	return list
}

func decode[T any](raw json.RawMessage, what string) T {
	var out T
	Expect(json.Unmarshal(raw, &out)).To(Succeed(), what)
	return out
}

func paneMapOf(panes []jump.Pane) jump.PaneMap {
	return jump.NewPaneMap(panes...)
}

func intp(v int) *int { return &v }

func tabList(tabs *jump.Tabs) []map[string]any {
	out := make([]map[string]any, 0)
	for _, tid := range tabs.IDs() {
		tab, _ := tabs.Get(tid)
		var window any
		if tab.WindowID != nil {
			window = *tab.WindowID
		}
		paneIDs := make([]string, len(tab.PaneIDs))
		copy(paneIDs, tab.PaneIDs)
		out = append(out, map[string]any{
			"tab_id": tid, "window_id": window, "title": tab.Title, "pane_ids": paneIDs,
		})
	}
	return out
}

var _ = Describe("clean_title", func() {
	It("matches every captured case", func() {
		for _, c := range cases("clean_title") {
			in := decode[struct {
				Title string `json:"title"`
			}](c.Input, c.Case)
			Expect(jump.CleanTitle(in.Title)).To(Equal(decode[string](c.Golden, c.Case)), c.Case)
		}
	})
})

var _ = Describe("build_tabs", func() {
	It("matches every captured case", func() {
		for _, c := range cases("build_tabs") {
			in := decode[struct {
				Panes []jump.Pane `json:"panes"`
			}](c.Input, c.Case)
			want := decode[struct {
				Tabs []struct {
					TabID    int      `json:"tab_id"`
					WindowID *int     `json:"window_id"`
					Title    string   `json:"title"`
					PaneIDs  []string `json:"pane_ids"`
				} `json:"tabs"`
			}](c.Golden, c.Case)
			got := tabList(jump.BuildTabs(paneMapOf(in.Panes)))
			Expect(got).To(HaveLen(len(want.Tabs)), c.Case)
			for i, w := range want.Tabs {
				Expect(got[i]["tab_id"]).To(Equal(w.TabID), c.Case)
				Expect(got[i]["title"]).To(Equal(w.Title), c.Case)
				Expect(got[i]["pane_ids"]).To(Equal(w.PaneIDs), c.Case)
				if w.WindowID == nil {
					Expect(got[i]["window_id"]).To(BeNil(), c.Case)
				} else {
					Expect(got[i]["window_id"]).To(Equal(*w.WindowID), c.Case)
				}
			}
		}
	})
})

var _ = Describe("wrapper_base", func() {
	It("matches every captured case", func() {
		for _, c := range cases("wrapper_base") {
			in := decode[struct {
				Env *string `json:"env"`
			}](c.Input, c.Case)
			getenv := func(key string) string {
				if key == "SUPERVISOR_WRAPPER_URL" && in.Env != nil {
					return *in.Env
				}
				return ""
			}
			Expect(jump.WrapperBase(getenv)).To(Equal(decode[string](c.Golden, c.Case)), c.Case)
		}
	})
})

var _ = Describe("wezterm_panes", func() {
	It("matches every captured case", func() {
		for _, c := range cases("wezterm_panes") {
			in := decode[struct {
				Status int    `json:"status"`
				Body   string `json:"body"`
			}](c.Input, c.Case)
			want := decode[map[string]jump.Pane](c.Golden, c.Case)
			deps := jump.Deps{WrapperGet: func(string, time.Duration) (int, string, error) {
				return in.Status, in.Body, nil
			}}
			got, ok := jump.WeztermPanes(deps)
			if want == nil {
				Expect(ok).To(BeFalse(), c.Case)
				continue
			}
			Expect(ok).To(BeTrue(), c.Case)
			Expect(got.Len()).To(Equal(len(want)), c.Case)
			for id, pane := range want {
				gotPane, exists := got.Get(id)
				Expect(exists).To(BeTrue(), "%s pane %s", c.Case, id)
				Expect(gotPane).To(Equal(pane), "%s pane %s", c.Case, id)
			}
		}
	})
})

var _ = Describe("current_window", func() {
	It("matches every captured case", func() {
		for _, c := range cases("current_window") {
			in := decode[struct {
				Env    map[string]string `json:"env"`
				Status int               `json:"status"`
				Body   string            `json:"body"`
			}](c.Input, c.Case)
			deps := jump.Deps{
				Getenv: func(key string) string { return in.Env[key] },
				WrapperGet: func(string, time.Duration) (int, string, error) {
					return in.Status, in.Body, nil
				},
			}
			Expect(jump.CurrentWindow(deps)).To(Equal(decode[*int](c.Golden, c.Case)), c.Case)
		}
	})
})

var _ = Describe("raise_pane", func() {
	It("matches every captured case", func() {
		for _, c := range cases("raise_pane") {
			in := decode[struct {
				Panes   []jump.Pane `json:"panes"`
				PaneID  string      `json:"pane_id"`
				WriteOK bool        `json:"write_ok"`
			}](c.Input, c.Case)
			want := decode[struct {
				Raised bool `json:"raised"`
				Writes []struct {
					Path string `json:"path"`
					Data string `json:"data"`
				} `json:"writes"`
				AppCalls [][]string `json:"app_calls"`
			}](c.Golden, c.Case)
			writes := make([]map[string]string, 0)
			appCalls := make([][]string, 0)
			deps := jump.Deps{
				GoOS: "darwin",
				WriteTTY: func(tty string, payload []byte) error {
					if !in.WriteOK {
						return errors.New("write failed")
					}
					writes = append(writes, map[string]string{"path": tty, "data": string(payload)})
					return nil
				},
				RaiseApp: func() { appCalls = append(appCalls, []string{"open", "-a", "WezTerm"}) },
			}
			Expect(jump.RaisePane(in.PaneID, paneMapOf(in.Panes), deps)).To(Equal(want.Raised), c.Case)
			Expect(writes).To(HaveLen(len(want.Writes)), c.Case)
			for i, w := range want.Writes {
				Expect(writes[i]).To(Equal(map[string]string{"path": w.Path, "data": w.Data}), c.Case)
			}
			Expect(appCalls).To(HaveLen(len(want.AppCalls)), c.Case)
		}
	})
})

var _ = Describe("tab_focus_pane", func() {
	It("matches every captured case", func() {
		for _, c := range cases("tab_focus_pane") {
			in := decode[struct {
				Panes []jump.Pane `json:"panes"`
				TabID int         `json:"tab_id"`
			}](c.Input, c.Case)
			pmap := paneMapOf(in.Panes)
			Expect(jump.TabFocusPane(in.TabID, jump.BuildTabs(pmap), pmap)).
				To(Equal(decode[string](c.Golden, c.Case)), c.Case)
		}
	})
})

var _ = Describe("activate_tab", func() {
	It("matches every captured case", func() {
		for _, c := range cases("activate_tab") {
			in := decode[struct {
				Panes   []jump.Pane `json:"panes"`
				TabID   int         `json:"tab_id"`
				DryRun  bool        `json:"dry_run"`
				RaiseOK bool        `json:"raise_ok"`
				Status  int         `json:"status"`
				Raises  bool        `json:"raises"`
			}](c.Input, c.Case)
			want := decode[struct {
				RC    int      `json:"rc"`
				Calls []string `json:"calls"`
			}](c.Golden, c.Case)
			calls := make([]string, 0)
			deps := jump.Deps{
				GoOS: "darwin",
				WriteTTY: func(string, []byte) error {
					if !in.RaiseOK {
						return errors.New("no tty write")
					}
					return nil
				},
				RaiseApp: func() {},
				WrapperPost: func(path string, _ time.Duration) (int, string, error) {
					calls = append(calls, path)
					if in.Raises {
						return 0, "", errors.New("transport failed")
					}
					return in.Status, "", nil
				},
			}
			pmap := paneMapOf(in.Panes)
			rc := jump.ActivateTab(in.TabID, jump.BuildTabs(pmap), in.DryRun, pmap, deps)
			Expect(rc).To(Equal(want.RC), c.Case)
			Expect(calls).To(Equal(want.Calls), c.Case)
		}
	})
})

var _ = Describe("pane_sessions", func() {
	It("matches every captured case", func() {
		for _, c := range cases("pane_sessions") {
			in := decode[struct {
				Panes    []jump.Pane               `json:"panes"`
				Registry map[string]map[string]any `json:"registry"`
				PSStdout *string                   `json:"ps_stdout"`
			}](c.Input, c.Case)
			want := decode[struct {
				Map     map[string]string `json:"map"`
				PSCalls int               `json:"ps_calls"`
			}](c.Golden, c.Case)
			dir := GinkgoT().TempDir()
			for filename, content := range in.Registry {
				raw, err := json.Marshal(content)
				Expect(err).NotTo(HaveOccurred())
				Expect(os.WriteFile(filepath.Join(dir, filename), raw, 0o600)).To(Succeed())
			}
			psCalls := 0
			deps := jump.Deps{
				SessionsDir: dir,
				PS: func() (string, bool) {
					psCalls++
					if in.PSStdout == nil {
						return "", false
					}
					return *in.PSStdout, true
				},
			}
			got, ok := jump.PaneSessions(paneMapOf(in.Panes), deps)
			Expect(psCalls).To(Equal(want.PSCalls), c.Case)
			if want.Map == nil {
				Expect(ok).To(BeFalse(), c.Case)
				continue
			}
			Expect(ok).To(BeTrue(), c.Case)
			Expect(got).To(Equal(want.Map), c.Case)
		}
	})
})

var _ = Describe("pane_join", func() {
	It("returns the same pane→session map as the scripts/jump.py golden output", func() {
		for _, c := range cases("pane_sessions") {
			in := decode[struct {
				Panes    []jump.Pane               `json:"panes"`
				Registry map[string]map[string]any `json:"registry"`
				PSStdout *string                   `json:"ps_stdout"`
			}](c.Input, c.Case)
			want := decode[struct {
				Map map[string]string `json:"map"`
			}](c.Golden, c.Case)
			dir := GinkgoT().TempDir()
			for filename, content := range in.Registry {
				raw, err := json.Marshal(content)
				Expect(err).NotTo(HaveOccurred())
				Expect(os.WriteFile(filepath.Join(dir, filename), raw, 0o600)).To(Succeed())
			}
			pmap := paneMapOf(in.Panes)
			deps := jump.Deps{
				SessionsDir: dir,
				ListPanes:   func() (jump.PaneMap, bool) { return pmap, true },
				PS: func() (string, bool) {
					if in.PSStdout == nil {
						return "", false
					}
					return *in.PSStdout, true
				},
			}
			for pane, sid := range want.Map {
				join := jump.PaneJoinFor(sid, deps)
				Expect(join.WeztermOK).To(BeTrue(), c.Case)
				Expect(join.PSOK).To(BeTrue(), c.Case)
				Expect(join.Pane).NotTo(BeNil(), "%s session %s", c.Case, sid)
				Expect(*join.Pane).To(Equal(pane), "%s session %s", c.Case, sid)
			}
			unknown := jump.PaneJoinFor("no-such-session", deps)
			Expect(unknown.Pane).To(BeNil(), c.Case)
			if in.PSStdout == nil {
				Expect(unknown.PSOK).To(BeFalse(), c.Case)
				Expect(unknown.WeztermOK).To(BeTrue(), c.Case)
			}
		}
	})
})

var _ = Describe("main --pane-join", func() {
	It("prints the JSON join close-worker.py consumes", func() {
		dir := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(dir, "101.json"),
			[]byte(`{"pid": 101, "sessionId": "sid-101"}`), 0o600)).To(Succeed())
		deps := jump.Deps{
			Getenv:      func(string) string { return "" },
			SessionsDir: dir,
			ListPanes: func() (jump.PaneMap, bool) {
				return jump.NewPaneMap(jump.Pane{PaneID: 238, TTYName: "/dev/ttys042"}), true
			},
			PS: func() (string, bool) { return "101 1 ttys042 claude\n", true },
		}
		var out, errOut bytes.Buffer
		Expect(jump.Main([]string{"--pane-join", "sid-101"}, &out, &errOut, deps)).To(Equal(0))
		Expect(out.String()).To(Equal("{\"wezterm_ok\":true,\"ps_ok\":true,\"pane\":\"238\"}\n"))
		deps.ListPanes = func() (jump.PaneMap, bool) { return jump.PaneMap{}, false }
		out.Reset()
		Expect(jump.Main([]string{"--pane-join", "sid-101"}, &out, &errOut, deps)).To(Equal(0))
		Expect(out.String()).To(Equal("{\"wezterm_ok\":false,\"ps_ok\":false,\"pane\":null}\n"))
	})
})

var _ = Describe("attention_queue", func() {
	It("matches every captured case", func() {
		for _, c := range cases("attention_queue") {
			in := decode[struct {
				Records    []wnmsurface.Record `json:"records"`
				Panes      []jump.Pane         `json:"panes"`
				LiveIDs    []string            `json:"live_ids"`
				Ages       map[string]float64  `json:"ages"`
				TaskStatus map[string]string   `json:"task_status"`
				Me         *string             `json:"me"`
				Owners     map[string]string   `json:"owners"`
			}](c.Input, c.Case)
			want := decode[struct {
				Records []struct {
					SessionID string  `json:"session_id"`
					Pane      string  `json:"pane"`
					Kind      string  `json:"kind"`
					Detail    string  `json:"detail"`
					TS        float64 `json:"ts"`
				} `json:"records"`
				Stderr string `json:"stderr"`
			}](c.Golden, c.Case)
			deps := jump.Deps{
				Getenv: func(key string) string {
					if key == "WEZTERM_PANE" && in.Me != nil {
						return *in.Me
					}
					return ""
				},
				ProjectsDir: GinkgoT().TempDir(),
				LoadNeeds:   func() []wnmsurface.Record { return in.Records },
				LiveSessionIDs: func() (map[string]struct{}, bool) {
					if in.LiveIDs == nil {
						return nil, false
					}
					set := make(map[string]struct{}, len(in.LiveIDs))
					for _, id := range in.LiveIDs {
						set[id] = struct{}{}
					}
					return set, true
				},
				TranscriptAge: func(sid string) time.Duration {
					return time.Duration(in.Ages[sid] * float64(time.Second))
				},
				PostedCloser: func(string) string { return "" },
				TaskStatus: func(rec wnmsurface.Record) string {
					return in.TaskStatus[rec.Pane]
				},
				PaneSessionsFn: func(jump.PaneMap) (map[string]string, bool) {
					if in.Owners == nil {
						return nil, false
					}
					return in.Owners, true
				},
			}
			var errOut bytes.Buffer
			got := jump.AttentionQueue(context.Background(), paneMapOf(in.Panes), deps, &errOut)
			Expect(errOut.String()).To(Equal(want.Stderr), c.Case)
			Expect(got).To(HaveLen(len(want.Records)), c.Case)
			for i, rec := range got {
				Expect(rec.SessionID).To(Equal(want.Records[i].SessionID), c.Case)
				Expect(rec.Pane).To(Equal(want.Records[i].Pane), c.Case)
				Expect(rec.Kind).To(Equal(want.Records[i].Kind), c.Case)
				Expect(rec.Detail).To(Equal(want.Records[i].Detail), c.Case)
				Expect(rec.TS).To(Equal(want.Records[i].TS), c.Case)
			}
		}
	})
})

var _ = Describe("load_visited", func() {
	It("matches every captured case", func() {
		for _, c := range cases("load_visited") {
			in := decode[struct {
				File any `json:"file"`
			}](c.Input, c.Case)
			path := filepath.Join(GinkgoT().TempDir(), "visited.json")
			switch value := in.File.(type) {
			case nil:
			case string:
				Expect(os.WriteFile(path, []byte(value), 0o600)).To(Succeed())
			default:
				raw, err := json.Marshal(value)
				Expect(err).NotTo(HaveOccurred())
				Expect(os.WriteFile(path, raw, 0o600)).To(Succeed())
			}
			Expect(jump.LoadVisited(jump.Deps{VisitedPath: path})).
				To(Equal(decode[map[string]float64](c.Golden, c.Case)), c.Case)
		}
	})
})

var _ = Describe("record_visit", func() {
	It("matches every captured case", func() {
		for _, c := range cases("record_visit") {
			in := decode[struct {
				Visited map[string]float64 `json:"visited"`
				Sid     *string            `json:"sid"`
				Now     float64            `json:"now"`
			}](c.Input, c.Case)
			want := decode[struct {
				Visited map[string]float64 `json:"visited"`
				File    map[string]float64 `json:"file"`
			}](c.Golden, c.Case)
			path := filepath.Join(GinkgoT().TempDir(), "visited.json")
			deps := jump.Deps{
				VisitedPath: path,
				Now:         func() time.Time { return time.Unix(0, int64(in.Now*1e9)) },
			}
			visited := map[string]float64{}
			for k, v := range in.Visited {
				visited[k] = v
			}
			sid := ""
			if in.Sid != nil {
				sid = *in.Sid
			}
			jump.RecordVisit(sid, visited, deps)
			Expect(visited).To(Equal(want.Visited), c.Case)
			if want.File == nil {
				_, err := os.Stat(path)
				Expect(os.IsNotExist(err)).To(BeTrue(), c.Case)
				continue
			}
			raw, err := os.ReadFile(path)
			Expect(err).NotTo(HaveOccurred())
			var stored map[string]float64
			Expect(json.Unmarshal(raw, &stored)).To(Succeed())
			Expect(stored).To(Equal(want.File), c.Case)
		}
	})
})

var _ = Describe("is_fresh", func() {
	It("matches every captured case", func() {
		for _, c := range cases("is_fresh") {
			in := decode[struct {
				Rec       wnmsurface.Record  `json:"rec"`
				Visited   map[string]float64 `json:"visited"`
				CooldownS float64            `json:"cooldown_s"`
				Now       float64            `json:"now"`
			}](c.Input, c.Case)
			got := jump.IsFresh(
				in.Rec, in.Visited,
				time.Duration(in.CooldownS*float64(time.Second)),
				time.Unix(0, int64(in.Now*1e9)),
			)
			Expect(got).To(Equal(decode[bool](c.Golden, c.Case)), c.Case)
		}
	})
})

var _ = Describe("pick_next", func() {
	It("matches every captured case", func() {
		for _, c := range cases("pick_next") {
			in := decode[struct {
				Queue     []wnmsurface.Record `json:"queue"`
				Visited   map[string]float64  `json:"visited"`
				CooldownS float64             `json:"cooldown_s"`
				Now       float64             `json:"now"`
			}](c.Input, c.Case)
			want := decode[struct {
				Picked  *string `json:"picked"`
				Skipped int     `json:"skipped"`
			}](c.Golden, c.Case)
			if len(in.Queue) == 0 {
				Expect(want.Picked).To(BeNil(), c.Case)
				continue
			}
			rec, skipped := jump.PickNext(
				in.Queue, in.Visited,
				time.Duration(in.CooldownS*float64(time.Second)),
				time.Unix(0, int64(in.Now*1e9)),
			)
			Expect(skipped).To(Equal(want.Skipped), c.Case)
			Expect(rec.SessionID).To(Equal(*want.Picked), c.Case)
		}
	})
})

var _ = Describe("resolve_number", func() {
	It("matches every captured case", func() {
		for _, c := range cases("resolve_number") {
			in := decode[struct {
				N     int         `json:"n"`
				Panes []jump.Pane `json:"panes"`
			}](c.Input, c.Case)
			want := decode[struct {
				Kind  *string `json:"kind"`
				ID    *int    `json:"id"`
				Error *string `json:"error"`
			}](c.Golden, c.Case)
			pmap := paneMapOf(in.Panes)
			kind, id, errMsg := jump.ResolveNumber(in.N, jump.BuildTabs(pmap), pmap)
			if want.Kind == nil {
				Expect(kind).To(BeEmpty(), c.Case)
				Expect(errMsg).To(Equal(*want.Error), c.Case)
				continue
			}
			Expect(kind).To(Equal(*want.Kind), c.Case)
			Expect(id).To(Equal(*want.ID), c.Case)
			Expect(errMsg).To(BeEmpty(), c.Case)
		}
	})
})

var _ = Describe("activate_pane_by_id", func() {
	It("matches every captured case", func() {
		for _, c := range cases("activate_pane_by_id") {
			in := decode[struct {
				Panes      []jump.Pane `json:"panes"`
				Pane       string      `json:"pane"`
				DryRun     bool        `json:"dry_run"`
				RaiseOK    bool        `json:"raise_ok"`
				PostRaises bool        `json:"post_raises"`
			}](c.Input, c.Case)
			want := decode[struct {
				RC     int      `json:"rc"`
				Stdout string   `json:"stdout"`
				Calls  []string `json:"calls"`
			}](c.Golden, c.Case)
			calls := make([]string, 0)
			deps := jump.Deps{
				GoOS: "darwin",
				WriteTTY: func(string, []byte) error {
					if !in.RaiseOK {
						return errors.New("no tty write")
					}
					return nil
				},
				RaiseApp: func() {},
				WrapperPost: func(path string, _ time.Duration) (int, string, error) {
					calls = append(calls, path)
					if in.PostRaises {
						return 0, "", errors.New("transport failed")
					}
					return 200, "", nil
				},
			}
			pmap := paneMapOf(in.Panes)
			var out bytes.Buffer
			rc := jump.ActivatePaneByID(in.Pane, jump.BuildTabs(pmap), pmap, in.DryRun, &out, deps)
			Expect(rc).To(Equal(want.RC), c.Case)
			Expect(out.String()).To(Equal(want.Stdout), c.Case)
			Expect(calls).To(Equal(want.Calls), c.Case)
		}
	})
})

var _ = Describe("resolve_name", func() {
	It("matches every captured case", func() {
		for _, c := range cases("resolve_name") {
			in := decode[struct {
				Panes []jump.Pane `json:"panes"`
				Name  string      `json:"name"`
			}](c.Input, c.Case)
			want := decode[struct {
				TID   *int    `json:"tid"`
				Error *string `json:"error"`
			}](c.Golden, c.Case)
			pmap := paneMapOf(in.Panes)
			tid, errMsg := jump.ResolveName(in.Name, jump.BuildTabs(pmap))
			if want.TID == nil {
				Expect(tid).To(BeNil(), c.Case)
				Expect(errMsg).To(Equal(*want.Error), c.Case)
				continue
			}
			Expect(tid).NotTo(BeNil(), c.Case)
			Expect(*tid).To(Equal(*want.TID), c.Case)
		}
	})
})

var _ = Describe("looks_like_session_ref", func() {
	It("matches every captured case", func() {
		for _, c := range cases("looks_like_session_ref") {
			in := decode[struct {
				Target string `json:"target"`
			}](c.Input, c.Case)
			Expect(jump.LooksLikeSessionRef(in.Target)).To(Equal(decode[bool](c.Golden, c.Case)), c.Case)
		}
	})
})

var _ = Describe("resolve_session_ref", func() {
	It("matches every captured case", func() {
		for _, c := range cases("resolve_session_ref") {
			in := decode[struct {
				Sessions map[string]map[string]any `json:"sessions"`
				Panes    []jump.Pane               `json:"panes"`
				Ref      string                    `json:"ref"`
			}](c.Input, c.Case)
			want := decode[struct {
				TID   *int    `json:"tid"`
				Error *string `json:"error"`
			}](c.Golden, c.Case)
			dir := GinkgoT().TempDir()
			for filename, content := range in.Sessions {
				raw, err := json.Marshal(content)
				Expect(err).NotTo(HaveOccurred())
				Expect(os.WriteFile(filepath.Join(dir, filename), raw, 0o600)).To(Succeed())
			}
			pmap := paneMapOf(in.Panes)
			tid, errMsg := jump.ResolveSessionRef(in.Ref, jump.BuildTabs(pmap), jump.Deps{SessionsDir: dir})
			if want.TID == nil {
				Expect(tid).To(BeNil(), c.Case)
				Expect(errMsg).To(Equal(*want.Error), c.Case)
				continue
			}
			Expect(tid).NotTo(BeNil(), c.Case)
			Expect(*tid).To(Equal(*want.TID), c.Case)
		}
	})
})

var _ = Describe("report", func() {
	It("matches every captured case", func() {
		for _, c := range cases("report") {
			in := decode[struct {
				Panes         []jump.Pane `json:"panes"`
				TabID         int         `json:"tab_id"`
				DryRun        bool        `json:"dry_run"`
				Raised        bool        `json:"raised"`
				CurrentWindow *int        `json:"current_window"`
			}](c.Input, c.Case)
			env := map[string]string{}
			body := "{}"
			if in.CurrentWindow != nil {
				probe := map[string]any{"pane_id": 999, "window_id": *in.CurrentWindow}
				raw, err := json.Marshal(map[string]any{"panes": []any{probe}})
				Expect(err).NotTo(HaveOccurred())
				body = string(raw)
				env["WEZTERM_PANE"] = "999"
			}
			deps := jump.Deps{
				Getenv: func(key string) string { return env[key] },
				WrapperGet: func(string, time.Duration) (int, string, error) {
					return 200, body, nil
				},
			}
			pmap := paneMapOf(in.Panes)
			var out bytes.Buffer
			jump.Report(in.TabID, jump.BuildTabs(pmap), in.DryRun, in.Raised, &out, deps)
			Expect(out.String()).To(Equal(decode[string](c.Golden, c.Case)), c.Case)
		}
	})
})

var _ = Describe("VisitedPathFromEnv", func() {
	It("resolves JUMP_VISITED_PATH, XDG_STATE_HOME and the home default", func() {
		env := func(m map[string]string) func(string) string {
			return func(k string) string { return m[k] }
		}
		Expect(jump.VisitedPathFromEnv(env(map[string]string{"JUMP_VISITED_PATH": "~/x.json"}), "/home/op")).
			To(Equal("/home/op/x.json"))
		Expect(jump.VisitedPathFromEnv(env(map[string]string{"JUMP_VISITED_PATH": "/abs/v.json"}), "/home/op")).
			To(Equal("/abs/v.json"))
		Expect(jump.VisitedPathFromEnv(env(map[string]string{"XDG_STATE_HOME": "/xdg"}), "/home/op")).
			To(Equal("/xdg/claude-supervisor/jump-visited.json"))
		Expect(jump.VisitedPathFromEnv(env(map[string]string{}), "/home/op")).
			To(Equal("/home/op/.local/state/claude-supervisor/jump-visited.json"))
	})
})

var _ = Describe("NameOf", func() {
	It("prefers the session name, then the pane title, then the cwd basename", func() {
		pmap := jump.NewPaneMap(jump.Pane{PaneID: 5, Title: "✳ Fleet Manager"})
		Expect(jump.NameOf(wnmsurface.Record{SessionID: "s1", Pane: "5", SessionName: "Named"}, pmap, nil)).
			To(Equal("Named"))
		Expect(jump.NameOf(wnmsurface.Record{SessionID: "s2", Pane: "5"}, pmap, nil)).
			To(Equal("Fleet Manager"))
		Expect(jump.NameOf(wnmsurface.Record{SessionID: "s3", Pane: "9", Cwd: "/a/b/proj"}, pmap, nil)).
			To(Equal("proj (pane gone)"))
	})
})

var _ = Describe("Age", func() {
	It("renders minutes and hours the way who-needs-me does", func() {
		now := time.Unix(1700000000, 0)
		Expect(jump.Age(float64(now.Unix()-300), now)).To(Equal("5m"))
		Expect(jump.Age(float64(now.Unix()-3900), now)).To(Equal("1h05m"))
	})
})

var _ = Describe("main --cooldown", func() {
	It("treats --cooldown as minutes, not seconds", func() {
		now := time.Unix(1700000000, 0)
		panes := jump.NewPaneMap(
			jump.Pane{PaneID: 5, TabID: intp(5), WindowID: intp(3), Title: "Five", TTYName: "/dev/ttys001"},
			jump.Pane{PaneID: 6, TabID: intp(7), WindowID: intp(3), Title: "Six"},
		)
		queue := []wnmsurface.Record{
			{SessionID: "sess-5", Pane: "5", Kind: "question", Detail: "pick — 1. x", State: "open", TS: 1000},
			{SessionID: "sess-6", Pane: "6", Kind: "question", Detail: "pick — 1. x", State: "open", TS: 900},
		}
		visitedPath := filepath.Join(GinkgoT().TempDir(), "visited.json")
		// sess-5 was visited 30 s ago: inside the 15-minute cooldown, outside 15 s.
		Expect(os.WriteFile(visitedPath,
			[]byte(fmt.Sprintf(`{"sess-5": %d}`, now.Unix()-30)), 0o600)).To(Succeed())
		deps := jump.Deps{
			Getenv:      func(string) string { return "" },
			Now:         func() time.Time { return now },
			VisitedPath: visitedPath,
			ProjectsDir: GinkgoT().TempDir(),
			SessionsDir: GinkgoT().TempDir(),
			ListPanes:   func() (jump.PaneMap, bool) { return panes, true },
			WrapperGet: func(string, time.Duration) (int, string, error) {
				return 200, `{"panes": []}`, nil
			},
			WriteTTY:       func(string, []byte) error { return nil },
			RaiseApp:       func() {},
			LoadNeeds:      func() []wnmsurface.Record { return queue },
			LiveSessionIDs: func() (map[string]struct{}, bool) { return map[string]struct{}{}, true },
			TranscriptAge:  func(string) time.Duration { return 0 },
			PostedCloser:   func(string) string { return "" },
		}
		var out, errOut bytes.Buffer
		Expect(jump.Main([]string{"--dry-run"}, &out, &errOut, deps)).To(Equal(0))
		Expect(out.String()).To(ContainSubstring("would jump to Six"))
		Expect(out.String()).To(ContainSubstring("skipped 1 of 2"))
	})
})

var _ = Describe("attention_queue task status", func() {
	It("reaps a completed close gate through the wired TaskStatusFetcher", func() {
		sid := "sess-230"
		projects := GinkgoT().TempDir()
		block := "👤 You: approve: /vault-cli:session-close\n" +
			"📌 Task: [Done](obsidian://open?vault=personal&file=25%20Tasks%2FDone.md)"
		line, err := json.Marshal(map[string]any{
			"type":    "assistant",
			"message": map[string]any{"content": []map[string]string{{"type": "text", "text": block}}},
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(os.MkdirAll(filepath.Join(projects, "proj"), 0o750)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(projects, "proj", sid+".jsonl"), append(line, '\n'), 0o600)).To(Succeed())
		panes := paneMapOf([]jump.Pane{{PaneID: 230, TabID: intp(1), Title: "t"}})
		rec := wnmsurface.Record{
			SessionID: sid, Pane: "230", Kind: "question", State: "open",
			Detail: "approve: /vault-cli:session-close", TS: 1000,
		}
		deps := jump.Deps{
			Getenv:      func(string) string { return "" },
			ProjectsDir: projects,
			LoadNeeds:   func() []wnmsurface.Record { return []wnmsurface.Record{rec} },
			LiveSessionIDs: func() (map[string]struct{}, bool) {
				return map[string]struct{}{sid: {}}, true
			},
			TranscriptAge:  func(string) time.Duration { return 0 },
			PostedCloser:   func(string) string { return "" },
			PaneSessionsFn: func(jump.PaneMap) (map[string]string, bool) { return map[string]string{}, true },
			TaskStatusFetcher: func(context.Context, []string) ([]closerstatus.Row, error) {
				return []closerstatus.Row{{Vault: "personal", Path: "25 Tasks/Done.md", Status: "completed"}}, nil
			},
		}
		var errOut bytes.Buffer
		Expect(jump.AttentionQueue(context.Background(), panes, deps, &errOut)).To(BeEmpty())
		// Without the fetcher the same gate stays open (fail-closed).
		deps.TaskStatusFetcher = nil
		Expect(jump.AttentionQueue(context.Background(), panes, deps, &errOut)).To(HaveLen(1))
	})
})

var _ = Describe("main", func() {
	It("matches every captured case", func() {
		for _, c := range cases("main") {
			in := decode[struct {
				Argv          []string            `json:"argv"`
				Panes         []jump.Pane         `json:"panes"`
				Pmap          map[string]any      `json:"pmap"`
				Queue         []wnmsurface.Record `json:"queue"`
				VisitedExists *bool               `json:"visited_exists"`
			}](c.Input, c.Case)
			want := decode[struct {
				RC      int      `json:"rc"`
				Stdout  string   `json:"stdout"`
				Stderr  string   `json:"stderr"`
				Posts   []string `json:"posts"`
				Removed *bool    `json:"removed"`
			}](c.Golden, c.Case)
			visitedPath := filepath.Join(GinkgoT().TempDir(), "jump-visited.json")
			if in.VisitedExists != nil {
				if *in.VisitedExists {
					Expect(os.WriteFile(visitedPath, []byte(`{"sid": 1.0}`), 0o600)).To(Succeed())
				}
				deps := jump.Deps{
					Getenv:      func(string) string { return "" },
					VisitedPath: visitedPath,
					Now:         func() time.Time { return time.Unix(1700000000, 0) },
				}
				var out, errOut bytes.Buffer
				Expect(jump.Main(in.Argv, &out, &errOut, deps)).To(Equal(want.RC), c.Case)
				Expect(out.String()).To(Equal(want.Stdout), c.Case)
				Expect(errOut.String()).To(Equal(want.Stderr), c.Case)
				_, statErr := os.Stat(visitedPath)
				Expect(os.IsNotExist(statErr)).To(BeTrue(), c.Case)
				continue
			}
			posts := make([]string, 0)
			listPanes := paneMapOf(in.Panes)
			listOK := in.Pmap != nil
			deps := jump.Deps{
				Getenv:      func(string) string { return "" },
				Now:         func() time.Time { return time.Unix(1700000000, 0) },
				VisitedPath: visitedPath,
				ProjectsDir: GinkgoT().TempDir(),
				SessionsDir: GinkgoT().TempDir(),
				ListPanes:   func() (jump.PaneMap, bool) { return listPanes, listOK },
				WrapperGet: func(string, time.Duration) (int, string, error) {
					return 200, `{"panes": []}`, nil
				},
				WrapperPost: func(path string, _ time.Duration) (int, string, error) {
					posts = append(posts, path)
					return 200, "", nil
				},
				WriteTTY:       func(string, []byte) error { return nil },
				RaiseApp:       func() {},
				LoadNeeds:      func() []wnmsurface.Record { return in.Queue },
				LiveSessionIDs: func() (map[string]struct{}, bool) { return map[string]struct{}{}, true },
				TranscriptAge:  func(string) time.Duration { return 0 },
				PostedCloser:   func(string) string { return "" },
			}
			var out, errOut bytes.Buffer
			Expect(jump.Main(in.Argv, &out, &errOut, deps)).To(Equal(want.RC), c.Case)
			Expect(out.String()).To(Equal(want.Stdout), c.Case)
			Expect(errOut.String()).To(Equal(want.Stderr), c.Case)
			Expect(posts).To(Equal(want.Posts), c.Case)
		}
	})
})
