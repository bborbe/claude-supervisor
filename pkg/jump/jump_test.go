// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package jump_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/jump"
	"github.com/bborbe/claude-supervisor/pkg/wnmsurface"
)

func TestJump(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "jump suite")
}

const goldenRoot = "../../testdata/jump"

func caseDirs(group string) []string {
	entries, err := os.ReadDir(filepath.Join(goldenRoot, group))
	Expect(err).NotTo(HaveOccurred())
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	Expect(names).NotTo(BeEmpty(), "no golden cases under %s", group)
	return names
}

func readJSON(path string, out any) {
	raw, err := os.ReadFile(path)
	Expect(err).NotTo(HaveOccurred(), path)
	Expect(json.Unmarshal(raw, out)).To(Succeed(), path)
}

func paneMapOf(panes []jump.Pane) jump.PaneMap {
	return jump.NewPaneMap(panes...)
}

func tabList(tabs *jump.Tabs) []map[string]any {
	out := make([]map[string]any, 0)
	for _, tid := range tabs.IDs() {
		tab, _ := tabs.Get(tid)
		paneIDs := make([]string, len(tab.PaneIDs))
		copy(paneIDs, tab.PaneIDs)
		var window any
		if tab.WindowID != nil {
			window = *tab.WindowID
		}
		out = append(out, map[string]any{
			"tab_id":    tid,
			"window_id": window,
			"title":     tab.Title,
			"pane_ids":  paneIDs,
		})
	}
	return out
}

var _ = Describe("clean_title", func() {
	It("matches every captured case", func() {
		for _, name := range caseDirs("clean_title") {
			var input struct {
				Title string `json:"title"`
			}
			var want string
			readJSON(filepath.Join(goldenRoot, "clean_title", name, "input.json"), &input)
			readJSON(filepath.Join(goldenRoot, "clean_title", name, "golden.json"), &want)
			Expect(jump.CleanTitle(input.Title)).To(Equal(want), "case %s", name)
		}
	})
})

var _ = Describe("build_tabs", func() {
	It("matches every captured case", func() {
		for _, name := range caseDirs("build_tabs") {
			var input struct {
				Panes []jump.Pane `json:"panes"`
			}
			var want struct {
				Tabs []struct {
					TabID    int      `json:"tab_id"`
					WindowID *int     `json:"window_id"`
					Title    string   `json:"title"`
					PaneIDs  []string `json:"pane_ids"`
				} `json:"tabs"`
			}
			readJSON(filepath.Join(goldenRoot, "build_tabs", name, "input.json"), &input)
			readJSON(filepath.Join(goldenRoot, "build_tabs", name, "golden.json"), &want)
			got := tabList(jump.BuildTabs(paneMapOf(input.Panes)))
			Expect(got).To(HaveLen(len(want.Tabs)), "case %s", name)
			for i, w := range want.Tabs {
				Expect(got[i]["tab_id"]).To(Equal(w.TabID), "case %s tab %d", name, i)
				Expect(got[i]["title"]).To(Equal(w.Title), "case %s tab %d", name, i)
				Expect(got[i]["pane_ids"]).To(Equal(w.PaneIDs), "case %s tab %d", name, i)
				if w.WindowID == nil {
					Expect(got[i]["window_id"]).To(BeNil(), "case %s tab %d", name, i)
				} else {
					Expect(got[i]["window_id"]).To(Equal(*w.WindowID), "case %s tab %d", name, i)
				}
			}
		}
	})
})

var _ = Describe("wrapper_base", func() {
	It("matches every captured case", func() {
		for _, name := range caseDirs("wrapper_base") {
			var input struct {
				Env *string `json:"env"`
			}
			var want string
			readJSON(filepath.Join(goldenRoot, "wrapper_base", name, "input.json"), &input)
			readJSON(filepath.Join(goldenRoot, "wrapper_base", name, "golden.json"), &want)
			getenv := func(key string) string {
				if key == "SUPERVISOR_WRAPPER_URL" && input.Env != nil {
					return *input.Env
				}
				return ""
			}
			Expect(jump.WrapperBase(getenv)).To(Equal(want), "case %s", name)
		}
	})
})

var _ = Describe("wezterm_panes", func() {
	It("matches every captured case", func() {
		for _, name := range caseDirs("wezterm_panes") {
			var input struct {
				Status int    `json:"status"`
				Body   string `json:"body"`
			}
			var want map[string]jump.Pane
			readJSON(filepath.Join(goldenRoot, "wezterm_panes", name, "input.json"), &input)
			readJSON(filepath.Join(goldenRoot, "wezterm_panes", name, "golden.json"), &want)
			deps := jump.Deps{
				WrapperGet: func(string, time.Duration) (int, string, error) {
					return input.Status, input.Body, nil
				},
			}
			got, ok := jump.WeztermPanes(deps)
			if want == nil {
				Expect(ok).To(BeFalse(), "case %s", name)
				continue
			}
			Expect(ok).To(BeTrue(), "case %s", name)
			for id, pane := range want {
				gotPane, exists := got.Get(id)
				Expect(exists).To(BeTrue(), "case %s pane %s", name, id)
				Expect(gotPane).To(Equal(pane), "case %s pane %s", name, id)
			}
			Expect(got.Len()).To(Equal(len(want)), "case %s", name)
		}
	})
})

var _ = Describe("current_window", func() {
	It("matches every captured case", func() {
		for _, name := range caseDirs("current_window") {
			var input struct {
				Env    map[string]string `json:"env"`
				Status int               `json:"status"`
				Body   string            `json:"body"`
			}
			var want *int
			readJSON(filepath.Join(goldenRoot, "current_window", name, "input.json"), &input)
			readJSON(filepath.Join(goldenRoot, "current_window", name, "golden.json"), &want)
			deps := jump.Deps{
				Getenv: func(key string) string { return input.Env[key] },
				WrapperGet: func(string, time.Duration) (int, string, error) {
					return input.Status, input.Body, nil
				},
			}
			Expect(jump.CurrentWindow(deps)).To(Equal(want), "case %s", name)
		}
	})
})

var _ = Describe("raise_pane", func() {
	It("matches every captured case", func() {
		for _, name := range caseDirs("raise_pane") {
			var input struct {
				Panes   []jump.Pane `json:"panes"`
				PaneID  string      `json:"pane_id"`
				WriteOK bool        `json:"write_ok"`
			}
			var want struct {
				Raised bool `json:"raised"`
				Writes []struct {
					Path string `json:"path"`
					Data string `json:"data"`
				} `json:"writes"`
				AppCalls [][]string `json:"app_calls"`
			}
			readJSON(filepath.Join(goldenRoot, "raise_pane", name, "input.json"), &input)
			readJSON(filepath.Join(goldenRoot, "raise_pane", name, "golden.json"), &want)
			writes := make([]map[string]string, 0)
			appCalls := make([][]string, 0)
			deps := jump.Deps{
				GoOS: "darwin",
				WriteTTY: func(tty string, payload []byte) error {
					if !input.WriteOK {
						return errors.New("write failed")
					}
					writes = append(writes, map[string]string{"path": tty, "data": string(payload)})
					return nil
				},
				RaiseApp: func() { appCalls = append(appCalls, []string{"open", "-a", "WezTerm"}) },
			}
			raised := jump.RaisePane(input.PaneID, paneMapOf(input.Panes), deps)
			Expect(raised).To(Equal(want.Raised), "case %s", name)
			Expect(writes).To(HaveLen(len(want.Writes)), "case %s writes", name)
			for i, w := range want.Writes {
				Expect(writes[i]).To(Equal(map[string]string{"path": w.Path, "data": w.Data}), "case %s write %d", name, i)
			}
			Expect(len(appCalls)).To(Equal(len(want.AppCalls)), "case %s app calls", name)
		}
	})
})

var _ = Describe("tab_focus_pane", func() {
	It("matches every captured case", func() {
		for _, name := range caseDirs("tab_focus_pane") {
			var input struct {
				Panes []jump.Pane `json:"panes"`
				TabID int         `json:"tab_id"`
			}
			var want string
			readJSON(filepath.Join(goldenRoot, "tab_focus_pane", name, "input.json"), &input)
			readJSON(filepath.Join(goldenRoot, "tab_focus_pane", name, "golden.json"), &want)
			pmap := paneMapOf(input.Panes)
			Expect(jump.TabFocusPane(input.TabID, jump.BuildTabs(pmap), pmap)).To(Equal(want), "case %s", name)
		}
	})
})

var _ = Describe("activate_tab", func() {
	It("matches every captured case", func() {
		for _, name := range caseDirs("activate_tab") {
			var input struct {
				Panes   []jump.Pane `json:"panes"`
				TabID   int         `json:"tab_id"`
				DryRun  bool        `json:"dry_run"`
				RaiseOK bool        `json:"raise_ok"`
				Status  int         `json:"status"`
				Raises  bool        `json:"raises"`
			}
			var want struct {
				RC    int      `json:"rc"`
				Calls []string `json:"calls"`
			}
			readJSON(filepath.Join(goldenRoot, "activate_tab", name, "input.json"), &input)
			readJSON(filepath.Join(goldenRoot, "activate_tab", name, "golden.json"), &want)
			calls := make([]string, 0)
			deps := jump.Deps{
				GoOS: "darwin",
				WriteTTY: func(string, []byte) error {
					if !input.RaiseOK {
						return errors.New("no tty write")
					}
					return nil
				},
				RaiseApp: func() {},
				WrapperPost: func(path string, _ time.Duration) (int, string, error) {
					calls = append(calls, path)
					if input.Raises {
						return 0, "", errors.New("transport failed")
					}
					return input.Status, "", nil
				},
			}
			pmap := paneMapOf(input.Panes)
			rc := jump.ActivateTab(input.TabID, jump.BuildTabs(pmap), input.DryRun, pmap, deps)
			Expect(rc).To(Equal(want.RC), "case %s", name)
			Expect(calls).To(Equal(want.Calls), "case %s calls", name)
		}
	})
})

var _ = Describe("pane_sessions", func() {
	It("matches every captured case", func() {
		for _, name := range caseDirs("pane_sessions") {
			var input struct {
				Panes    []jump.Pane               `json:"panes"`
				Registry map[string]map[string]any `json:"registry"`
				PSStdout *string                   `json:"ps_stdout"`
			}
			var want struct {
				Map     map[string]string `json:"map"`
				PSCalls int               `json:"ps_calls"`
			}
			readJSON(filepath.Join(goldenRoot, "pane_sessions", name, "input.json"), &input)
			readJSON(filepath.Join(goldenRoot, "pane_sessions", name, "golden.json"), &want)
			dir := GinkgoT().TempDir()
			for filename, content := range input.Registry {
				raw, err := json.Marshal(content)
				Expect(err).NotTo(HaveOccurred())
				Expect(os.WriteFile(filepath.Join(dir, filename), raw, 0o600)).To(Succeed())
			}
			psCalls := 0
			deps := jump.Deps{
				SessionsDir: dir,
				PS: func() (string, bool) {
					psCalls++
					if input.PSStdout == nil {
						return "", false
					}
					return *input.PSStdout, true
				},
			}
			got, ok := jump.PaneSessions(paneMapOf(input.Panes), deps)
			Expect(psCalls).To(Equal(want.PSCalls), "case %s ps calls", name)
			if want.Map == nil {
				Expect(ok).To(BeFalse(), "case %s", name)
				continue
			}
			Expect(ok).To(BeTrue(), "case %s", name)
			Expect(got).To(Equal(want.Map), "case %s", name)
		}
	})
})

var _ = Describe("pane_join", func() {
	It("returns the same pane→session map as the scripts/jump.py golden output", func() {
		for _, name := range caseDirs("pane_sessions") {
			var input struct {
				Panes    []jump.Pane               `json:"panes"`
				Registry map[string]map[string]any `json:"registry"`
				PSStdout *string                   `json:"ps_stdout"`
			}
			var want struct {
				Map map[string]string `json:"map"`
			}
			readJSON(filepath.Join(goldenRoot, "pane_sessions", name, "input.json"), &input)
			readJSON(filepath.Join(goldenRoot, "pane_sessions", name, "golden.json"), &want)
			dir := GinkgoT().TempDir()
			for filename, content := range input.Registry {
				raw, err := json.Marshal(content)
				Expect(err).NotTo(HaveOccurred())
				Expect(os.WriteFile(filepath.Join(dir, filename), raw, 0o600)).To(Succeed())
			}
			pmap := paneMapOf(input.Panes)
			deps := jump.Deps{
				SessionsDir: dir,
				ListPanes:   func() (jump.PaneMap, bool) { return pmap, true },
				PS: func() (string, bool) {
					if input.PSStdout == nil {
						return "", false
					}
					return *input.PSStdout, true
				},
			}
			// Every session in the golden map resolves to its pane through PaneJoinFor.
			for pane, sid := range want.Map {
				join := jump.PaneJoinFor(sid, deps)
				Expect(join.WeztermOK).To(BeTrue(), "case %s", name)
				Expect(join.PSOK).To(BeTrue(), "case %s", name)
				Expect(join.Pane).NotTo(BeNil(), "case %s session %s", name, sid)
				Expect(*join.Pane).To(Equal(pane), "case %s session %s", name, sid)
			}
			// An unknown session resolves to no pane (nil, not a wrong one).
			unknown := jump.PaneJoinFor("no-such-session", deps)
			Expect(unknown.Pane).To(BeNil(), "case %s unknown session", name)
			// The unreadable states keep their flags.
			if input.PSStdout == nil {
				Expect(unknown.PSOK).To(BeFalse(), "case %s ps flag", name)
				Expect(unknown.WeztermOK).To(BeTrue(), "case %s wezterm flag", name)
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
		rc := jump.Main([]string{"--pane-join", "sid-101"}, &out, &errOut, deps)
		Expect(rc).To(Equal(0))
		Expect(out.String()).To(Equal("{\"wezterm_ok\":true,\"ps_ok\":true,\"pane\":\"238\"}\n"))

		// An unreadable pane list keeps wezterm_ok false.
		deps.ListPanes = func() (jump.PaneMap, bool) { return jump.PaneMap{}, false }
		out.Reset()
		rc = jump.Main([]string{"--pane-join", "sid-101"}, &out, &errOut, deps)
		Expect(rc).To(Equal(0))
		Expect(out.String()).To(Equal("{\"wezterm_ok\":false,\"ps_ok\":false,\"pane\":null}\n"))
	})
})

var _ = Describe("attention_queue", func() {
	It("matches every captured case", func() {
		for _, name := range caseDirs("attention_queue") {
			var input struct {
				Records    []wnmsurface.Record `json:"records"`
				Panes      []jump.Pane         `json:"panes"`
				LiveIDs    []string            `json:"live_ids"`
				Ages       map[string]float64  `json:"ages"`
				TaskStatus map[string]string   `json:"task_status"`
				Me         *string             `json:"me"`
				Owners     map[string]string   `json:"owners"`
			}
			var want struct {
				Records []struct {
					SessionID string  `json:"session_id"`
					Pane      string  `json:"pane"`
					Kind      string  `json:"kind"`
					Detail    string  `json:"detail"`
					TS        float64 `json:"ts"`
				} `json:"records"`
				Stderr string `json:"stderr"`
			}
			readJSON(filepath.Join(goldenRoot, "attention_queue", name, "input.json"), &input)
			readJSON(filepath.Join(goldenRoot, "attention_queue", name, "golden.json"), &want)

			deps := jump.Deps{
				Getenv: func(key string) string {
					if key == "WEZTERM_PANE" && input.Me != nil {
						return *input.Me
					}
					return ""
				},
				ProjectsDir: GinkgoT().TempDir(),
				LoadNeeds:   func() []wnmsurface.Record { return input.Records },
				LiveSessionIDs: func() (map[string]struct{}, bool) {
					if input.LiveIDs == nil {
						return nil, false
					}
					set := make(map[string]struct{}, len(input.LiveIDs))
					for _, id := range input.LiveIDs {
						set[id] = struct{}{}
					}
					return set, true
				},
				TranscriptAge: func(sid string) time.Duration {
					return time.Duration(input.Ages[sid] * float64(time.Second))
				},
				PostedCloser: func(string) string { return "" },
				TaskStatus: func(rec wnmsurface.Record) string {
					return input.TaskStatus[rec.Pane]
				},
				PaneSessionsFn: func(jump.PaneMap) (map[string]string, bool) {
					if input.Owners == nil {
						return nil, false
					}
					return input.Owners, true
				},
			}
			var errOut bytes.Buffer
			got := jump.AttentionQueue(context.Background(), paneMapOf(input.Panes), deps, &errOut)
			Expect(errOut.String()).To(Equal(want.Stderr), "case %s stderr", name)
			Expect(got).To(HaveLen(len(want.Records)), "case %s", name)
			for i, rec := range got {
				Expect(rec.SessionID).To(Equal(want.Records[i].SessionID), "case %s rec %d", name, i)
				Expect(rec.Pane).To(Equal(want.Records[i].Pane), "case %s rec %d", name, i)
				Expect(rec.Kind).To(Equal(want.Records[i].Kind), "case %s rec %d", name, i)
				Expect(rec.Detail).To(Equal(want.Records[i].Detail), "case %s rec %d", name, i)
				Expect(rec.TS).To(Equal(want.Records[i].TS), "case %s rec %d", name, i)
			}
		}
	})
})

var _ = Describe("load_visited", func() {
	It("matches every captured case", func() {
		for _, name := range caseDirs("load_visited") {
			var input struct {
				File any `json:"file"`
			}
			var want map[string]float64
			readJSON(filepath.Join(goldenRoot, "load_visited", name, "input.json"), &input)
			readJSON(filepath.Join(goldenRoot, "load_visited", name, "golden.json"), &want)
			path := filepath.Join(GinkgoT().TempDir(), "visited.json")
			switch value := input.File.(type) {
			case nil:
			case string:
				Expect(os.WriteFile(path, []byte(value), 0o600)).To(Succeed())
			default:
				raw, err := json.Marshal(value)
				Expect(err).NotTo(HaveOccurred())
				Expect(os.WriteFile(path, raw, 0o600)).To(Succeed())
			}
			Expect(jump.LoadVisited(jump.Deps{VisitedPath: path})).To(Equal(want), "case %s", name)
		}
	})
})

var _ = Describe("record_visit", func() {
	It("matches every captured case", func() {
		for _, name := range caseDirs("record_visit") {
			var input struct {
				Visited map[string]float64 `json:"visited"`
				Sid     *string            `json:"sid"`
				Now     float64            `json:"now"`
			}
			var want struct {
				Visited map[string]float64 `json:"visited"`
				File    map[string]float64 `json:"file"`
			}
			readJSON(filepath.Join(goldenRoot, "record_visit", name, "input.json"), &input)
			readJSON(filepath.Join(goldenRoot, "record_visit", name, "golden.json"), &want)
			path := filepath.Join(GinkgoT().TempDir(), "visited.json")
			deps := jump.Deps{
				VisitedPath: path,
				Now:         func() time.Time { return time.Unix(0, int64(input.Now*1e9)) },
			}
			visited := map[string]float64{}
			for k, v := range input.Visited {
				visited[k] = v
			}
			sid := ""
			if input.Sid != nil {
				sid = *input.Sid
			}
			jump.RecordVisit(sid, visited, deps)
			Expect(visited).To(Equal(want.Visited), "case %s visited", name)
			if want.File == nil {
				_, err := os.Stat(path)
				Expect(os.IsNotExist(err)).To(BeTrue(), "case %s file should not exist", name)
				continue
			}
			var stored map[string]float64
			raw, err := os.ReadFile(path)
			Expect(err).NotTo(HaveOccurred())
			Expect(json.Unmarshal(raw, &stored)).To(Succeed())
			Expect(stored).To(Equal(want.File), "case %s file", name)
		}
	})
})

var _ = Describe("is_fresh", func() {
	It("matches every captured case", func() {
		for _, name := range caseDirs("is_fresh") {
			var input struct {
				Rec       wnmsurface.Record  `json:"rec"`
				Visited   map[string]float64 `json:"visited"`
				CooldownS float64            `json:"cooldown_s"`
				Now       float64            `json:"now"`
			}
			var want bool
			readJSON(filepath.Join(goldenRoot, "is_fresh", name, "input.json"), &input)
			readJSON(filepath.Join(goldenRoot, "is_fresh", name, "golden.json"), &want)
			got := jump.IsFresh(
				input.Rec, input.Visited,
				time.Duration(input.CooldownS*float64(time.Second)),
				time.Unix(0, int64(input.Now*1e9)),
			)
			Expect(got).To(Equal(want), "case %s", name)
		}
	})
})

var _ = Describe("pick_next", func() {
	It("matches every captured case", func() {
		for _, name := range caseDirs("pick_next") {
			var input struct {
				Queue     []wnmsurface.Record `json:"queue"`
				Visited   map[string]float64  `json:"visited"`
				CooldownS float64             `json:"cooldown_s"`
				Now       float64             `json:"now"`
			}
			var want struct {
				Picked  *string `json:"picked"`
				Skipped int     `json:"skipped"`
			}
			readJSON(filepath.Join(goldenRoot, "pick_next", name, "input.json"), &input)
			readJSON(filepath.Join(goldenRoot, "pick_next", name, "golden.json"), &want)
			if len(input.Queue) == 0 {
				Expect(want.Picked).To(BeNil(), "case %s", name)
				continue
			}
			rec, skipped := jump.PickNext(
				input.Queue, input.Visited,
				time.Duration(input.CooldownS*float64(time.Second)),
				time.Unix(0, int64(input.Now*1e9)),
			)
			Expect(skipped).To(Equal(want.Skipped), "case %s", name)
			Expect(rec.SessionID).To(Equal(*want.Picked), "case %s", name)
		}
	})
})

var _ = Describe("resolve_number", func() {
	It("matches every captured case", func() {
		for _, name := range caseDirs("resolve_number") {
			var input struct {
				N     int         `json:"n"`
				Panes []jump.Pane `json:"panes"`
			}
			var want struct {
				Kind  *string `json:"kind"`
				ID    *int    `json:"id"`
				Error *string `json:"error"`
			}
			readJSON(filepath.Join(goldenRoot, "resolve_number", name, "input.json"), &input)
			readJSON(filepath.Join(goldenRoot, "resolve_number", name, "golden.json"), &want)
			pmap := paneMapOf(input.Panes)
			kind, id, errMsg := jump.ResolveNumber(input.N, jump.BuildTabs(pmap), pmap)
			if want.Kind == nil {
				Expect(kind).To(BeEmpty(), "case %s", name)
				Expect(want.Error).NotTo(BeNil())
				Expect(errMsg).To(Equal(*want.Error), "case %s", name)
				continue
			}
			Expect(kind).To(Equal(*want.Kind), "case %s", name)
			Expect(id).To(Equal(*want.ID), "case %s", name)
			Expect(errMsg).To(BeEmpty(), "case %s", name)
		}
	})
})

var _ = Describe("activate_pane_by_id", func() {
	It("matches every captured case", func() {
		for _, name := range caseDirs("activate_pane_by_id") {
			var input struct {
				Panes      []jump.Pane `json:"panes"`
				Pane       string      `json:"pane"`
				DryRun     bool        `json:"dry_run"`
				RaiseOK    bool        `json:"raise_ok"`
				PostRaises bool        `json:"post_raises"`
			}
			var want struct {
				RC     int      `json:"rc"`
				Stdout string   `json:"stdout"`
				Calls  []string `json:"calls"`
			}
			readJSON(filepath.Join(goldenRoot, "activate_pane_by_id", name, "input.json"), &input)
			readJSON(filepath.Join(goldenRoot, "activate_pane_by_id", name, "golden.json"), &want)
			calls := make([]string, 0)
			deps := jump.Deps{
				GoOS: "darwin",
				WriteTTY: func(string, []byte) error {
					if !input.RaiseOK {
						return errors.New("no tty write")
					}
					return nil
				},
				RaiseApp: func() {},
				WrapperPost: func(path string, _ time.Duration) (int, string, error) {
					calls = append(calls, path)
					if input.PostRaises {
						return 0, "", errors.New("transport failed")
					}
					return 200, "", nil
				},
			}
			pmap := paneMapOf(input.Panes)
			var out bytes.Buffer
			rc := jump.ActivatePaneByID(input.Pane, jump.BuildTabs(pmap), pmap, input.DryRun, &out, deps)
			Expect(rc).To(Equal(want.RC), "case %s", name)
			Expect(out.String()).To(Equal(want.Stdout), "case %s stdout", name)
			Expect(calls).To(Equal(want.Calls), "case %s calls", name)
		}
	})
})

var _ = Describe("resolve_name", func() {
	It("matches every captured case", func() {
		for _, name := range caseDirs("resolve_name") {
			var input struct {
				Panes []jump.Pane `json:"panes"`
				Name  string      `json:"name"`
			}
			var want struct {
				TID   *int    `json:"tid"`
				Error *string `json:"error"`
			}
			readJSON(filepath.Join(goldenRoot, "resolve_name", name, "input.json"), &input)
			readJSON(filepath.Join(goldenRoot, "resolve_name", name, "golden.json"), &want)
			pmap := paneMapOf(input.Panes)
			tid, errMsg := jump.ResolveName(input.Name, jump.BuildTabs(pmap))
			if want.TID == nil {
				Expect(tid).To(BeNil(), "case %s", name)
				Expect(want.Error).NotTo(BeNil())
				Expect(errMsg).To(Equal(*want.Error), "case %s", name)
				continue
			}
			Expect(tid).NotTo(BeNil(), "case %s", name)
			Expect(*tid).To(Equal(*want.TID), "case %s", name)
		}
	})
})

var _ = Describe("looks_like_session_ref", func() {
	It("matches every captured case", func() {
		for _, name := range caseDirs("looks_like_session_ref") {
			var input struct {
				Target string `json:"target"`
			}
			var want bool
			readJSON(filepath.Join(goldenRoot, "looks_like_session_ref", name, "input.json"), &input)
			readJSON(filepath.Join(goldenRoot, "looks_like_session_ref", name, "golden.json"), &want)
			Expect(jump.LooksLikeSessionRef(input.Target)).To(Equal(want), "case %s", name)
		}
	})
})

var _ = Describe("resolve_session_ref", func() {
	It("matches every captured case", func() {
		for _, name := range caseDirs("resolve_session_ref") {
			var input struct {
				Sessions map[string]map[string]any `json:"sessions"`
				Panes    []jump.Pane               `json:"panes"`
				Ref      string                    `json:"ref"`
			}
			var want struct {
				TID   *int    `json:"tid"`
				Error *string `json:"error"`
			}
			readJSON(filepath.Join(goldenRoot, "resolve_session_ref", name, "input.json"), &input)
			readJSON(filepath.Join(goldenRoot, "resolve_session_ref", name, "golden.json"), &want)
			dir := GinkgoT().TempDir()
			for filename, content := range input.Sessions {
				raw, err := json.Marshal(content)
				Expect(err).NotTo(HaveOccurred())
				Expect(os.WriteFile(filepath.Join(dir, filename), raw, 0o600)).To(Succeed())
			}
			pmap := paneMapOf(input.Panes)
			tid, errMsg := jump.ResolveSessionRef(input.Ref, jump.BuildTabs(pmap), jump.Deps{SessionsDir: dir})
			if want.TID == nil {
				Expect(tid).To(BeNil(), "case %s", name)
				Expect(want.Error).NotTo(BeNil())
				Expect(errMsg).To(Equal(*want.Error), "case %s", name)
				continue
			}
			Expect(tid).NotTo(BeNil(), "case %s", name)
			Expect(*tid).To(Equal(*want.TID), "case %s", name)
		}
	})
})

var _ = Describe("report", func() {
	It("matches every captured case", func() {
		for _, name := range caseDirs("report") {
			var input struct {
				Panes         []jump.Pane `json:"panes"`
				TabID         int         `json:"tab_id"`
				DryRun        bool        `json:"dry_run"`
				Raised        bool        `json:"raised"`
				CurrentWindow *int        `json:"current_window"`
			}
			var want string
			readJSON(filepath.Join(goldenRoot, "report", name, "input.json"), &input)
			readJSON(filepath.Join(goldenRoot, "report", name, "golden.json"), &want)

			env := map[string]string{}
			body := "{}"
			if input.CurrentWindow != nil {
				// Make the calling pane (999) sit in the captured current window.
				probe := map[string]any{"pane_id": 999, "window_id": *input.CurrentWindow}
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
			pmap := paneMapOf(input.Panes)
			var out bytes.Buffer
			jump.Report(input.TabID, jump.BuildTabs(pmap), input.DryRun, input.Raised, &out, deps)
			Expect(out.String()).To(Equal(want), "case %s", name)
		}
	})
})

var _ = Describe("main", func() {
	It("matches every captured case", func() {
		for _, name := range caseDirs("main") {
			var input struct {
				Argv          []string            `json:"argv"`
				Panes         []jump.Pane         `json:"panes"`
				Pmap          map[string]any      `json:"pmap"`
				Queue         []wnmsurface.Record `json:"queue"`
				VisitedExists *bool               `json:"visited_exists"`
			}
			var want struct {
				RC      int      `json:"rc"`
				Stdout  string   `json:"stdout"`
				Stderr  string   `json:"stderr"`
				Posts   []string `json:"posts"`
				Removed *bool    `json:"removed"`
			}
			readJSON(filepath.Join(goldenRoot, "main", name, "input.json"), &input)
			readJSON(filepath.Join(goldenRoot, "main", name, "golden.json"), &want)

			dir := GinkgoT().TempDir()
			visitedPath := filepath.Join(dir, "jump-visited.json")
			if input.VisitedExists != nil {
				if *input.VisitedExists {
					Expect(os.WriteFile(visitedPath, []byte(`{"sid": 1.0}`), 0o600)).To(Succeed())
				}
				deps := jump.Deps{
					Getenv:      func(string) string { return "" },
					VisitedPath: visitedPath,
					Now:         func() time.Time { return time.Unix(1700000000, 0) },
				}
				var out, errOut bytes.Buffer
				rc := jump.Main(input.Argv, &out, &errOut, deps)
				Expect(rc).To(Equal(want.RC), "case %s", name)
				Expect(out.String()).To(Equal(want.Stdout), "case %s stdout", name)
				Expect(errOut.String()).To(Equal(want.Stderr), "case %s stderr", name)
				_, statErr := os.Stat(visitedPath)
				Expect(os.IsNotExist(statErr)).To(BeTrue(), "case %s removed", name)
				continue
			}

			posts := make([]string, 0)
			var listOK bool
			var listPanes jump.PaneMap
			if input.Pmap != nil {
				listPanes = paneMapOf(input.Panes)
				listOK = true
			}
			projectsDir := GinkgoT().TempDir()
			deps := jump.Deps{
				Getenv:      func(key string) string { return "" },
				Now:         func() time.Time { return time.Unix(1700000000, 0) },
				VisitedPath: visitedPath,
				ProjectsDir: projectsDir,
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
				LoadNeeds:      func() []wnmsurface.Record { return input.Queue },
				LiveSessionIDs: func() (map[string]struct{}, bool) { return map[string]struct{}{}, true },
				TranscriptAge:  func(string) time.Duration { return 0 },
				PostedCloser:   func(string) string { return "" },
			}
			var out, errOut bytes.Buffer
			rc := jump.Main(input.Argv, &out, &errOut, deps)
			Expect(rc).To(Equal(want.RC), "case %s", name)
			Expect(out.String()).To(Equal(want.Stdout), "case %s stdout", name)
			Expect(errOut.String()).To(Equal(want.Stderr), "case %s stderr", name)
			Expect(posts).To(Equal(want.Posts), "case %s posts", name)
		}
	})
})
