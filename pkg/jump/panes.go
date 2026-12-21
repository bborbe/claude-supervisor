// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package jump

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/jumplink"
)

const (
	// wrapperBaseEnv names the claude-wrapper URL override.
	wrapperBaseEnv = "SUPERVISOR_WRAPPER_URL"
	// wrapperDefaultBase is the local claude-wrapper daemon.
	wrapperDefaultBase = "http://localhost:18090"
	// wrapperTimeout bounds one pane-route call.
	wrapperTimeout = 20 * time.Second
	// wrapperListTimeout bounds the pane list read (the Python's 5 s).
	wrapperListTimeout = 5 * time.Second
)

// WrapperBase is `_wrapper_base()`: the claude-wrapper origin, validated to be
// loopback-only. A remote, malformed or credentialed URL is discarded for the
// default rather than sending a pane action to it.
func WrapperBase(getenv func(string) string) string {
	raw := ""
	if getenv != nil {
		raw = strings.TrimSpace(getenv(wrapperBaseEnv))
	}
	if raw == "" {
		raw = wrapperDefaultBase
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return wrapperDefaultBase
	}
	host := strings.ToLower(parsed.Hostname())
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return wrapperDefaultBase
	}
	if parsed.Host == "" || parsed.User != nil {
		return wrapperDefaultBase
	}
	if host != "localhost" && host != "127.0.0.1" && host != "::1" {
		return wrapperDefaultBase
	}
	return parsed.Scheme + "://" + parsed.Host
}

// defaultWrapperGet is `_wrapper_get`: GET one claude-wrapper pane route. A
// non-2xx answer is returned as its status (the Python's HTTPError arm), never an
// error; err is a transport failure.
func defaultWrapperGet(getenv func(string) string) func(string, time.Duration) (int, string, error) {
	return func(path string, timeout time.Duration) (int, string, error) {
		client := &http.Client{Timeout: timeout}
		resp, err := client.Get(WrapperBase(getenv) + path)
		if err != nil {
			return 0, "", err
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body), nil
	}
}

// defaultWrapperPost is `_wrapper_post`: POST one claude-wrapper pane route.
func defaultWrapperPost(getenv func(string) string) func(string, time.Duration) (int, string, error) {
	return func(path string, timeout time.Duration) (int, string, error) {
		client := &http.Client{Timeout: timeout}
		resp, err := client.Post(WrapperBase(getenv)+path, "application/json", nil)
		if err != nil {
			return 0, "", err
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body), nil
	}
}

// WeztermPanes is `wezterm_panes()`: `{pane_id: pane}` from the claude-wrapper
// pane route (`GET /api/1.0/panes`), or ok=false when the query failed.
//
// ok=false is the Python's None, never an empty map: a failed read cannot prove a
// pane is gone any more than it can prove one is live. An empty map is reserved
// for a wrapper that answered with zero panes — a real empty answer that must
// keep working.
func WeztermPanes(deps Deps) (PaneMap, bool) {
	if deps.ListPanes != nil {
		return deps.ListPanes()
	}
	return DefaultWeztermPanes(deps)
}

// DefaultWeztermPanes reads the pane list from the claude-wrapper route.
func DefaultWeztermPanes(deps Deps) (PaneMap, bool) {
	if deps.WrapperGet == nil {
		return PaneMap{}, false
	}
	status, body, err := deps.WrapperGet("/api/1.0/panes", wrapperListTimeout)
	if err != nil || status != 200 {
		return PaneMap{}, false
	}
	var envelope struct {
		Panes *[]Pane `json:"panes"`
	}
	if err := json.Unmarshal([]byte(body), &envelope); err != nil || envelope.Panes == nil {
		return PaneMap{}, false
	}
	return NewPaneMap(*envelope.Panes...), true
}

// BuildTabs is `build_tabs(pmap)`: one tab per tab_id with its window id, the
// first non-empty title among its panes, and its pane ids in listing order.
func BuildTabs(pmap PaneMap) *Tabs {
	tabs := NewTabs()
	for _, pid := range pmap.IDs() {
		pane, ok := pmap.Get(pid)
		if !ok || pane.TabID == nil {
			continue
		}
		tid := *pane.TabID
		tab, exists := tabs.byID[tid]
		if !exists {
			tab = &Tab{WindowID: pane.WindowID}
			tabs.byID[tid] = tab
			tabs.order = append(tabs.order, tid)
		}
		tab.PaneIDs = append(tab.PaneIDs, pid)
		// Tab title is carried on every pane of the tab; prefer a non-empty one.
		if tab.Title == "" && pane.Title != "" {
			tab.Title = pane.Title
		}
	}
	return tabs
}

// CleanTitle is `clean_title(title)`: strip the leading status glyph and trim; an
// empty title becomes "(untitled)".
func CleanTitle(title string) string {
	return jumplink.CleanTitle(title)
}

// CurrentWindow is `current_window()`: the window id of the calling pane
// (WEZTERM_PANE), or nil outside WezTerm or when the read fails.
func CurrentWindow(deps Deps) *int {
	pane := ""
	if deps.Getenv != nil {
		pane = deps.Getenv("WEZTERM_PANE")
	}
	if pane == "" {
		return nil
	}
	if deps.WrapperGet == nil {
		return nil
	}
	status, body, err := deps.WrapperGet("/api/1.0/panes", wrapperListTimeout)
	if err != nil || status != 200 {
		return nil
	}
	var envelope struct {
		Panes *[]Pane `json:"panes"`
	}
	if err := json.Unmarshal([]byte(body), &envelope); err != nil || envelope.Panes == nil {
		return nil
	}
	for _, p := range *envelope.Panes {
		if strconv.Itoa(p.PaneID) == pane {
			return p.WindowID
		}
	}
	return nil
}

// RaisePane is `raise_pane(pane_id, pmap)`: focus a pane AND raise its OS window.
//
// WezTerm's own `activate-tab` / `activate-pane` cannot cross OS windows, so the
// raise happens inside WezTerm: writing an OSC 1337 SetUserVar to the pane's tty
// fires the `user-var-changed` hook in wezterm.lua, which runs `pane:activate()` +
// `window:focus()` with the real window object in hand. Returns true when the
// escape was written; the caller falls back otherwise. On macOS the app is then
// activated with `open -a WezTerm`, best effort.
func RaisePane(paneID string, pmap PaneMap, deps Deps) bool {
	pane, ok := pmap.Get(paneID)
	if !ok || pane.TTYName == "" {
		return false
	}
	payload := base64.StdEncoding.EncodeToString([]byte("1"))
	escape := []byte("\033]1337;SetUserVar=raise=" + payload + "\007")
	if deps.WriteTTY == nil {
		return false
	}
	if err := deps.WriteTTY(pane.TTYName, escape); err != nil {
		return false
	}
	if deps.GoOS == "darwin" && deps.RaiseApp != nil {
		deps.RaiseApp()
	}
	return true
}

// TabFocusPane is `tab_focus_pane(tab_id, tabs, pmap)`: the pane to raise for a
// tab — its active pane, else its first.
func TabFocusPane(tabID int, tabs *Tabs, pmap PaneMap) string {
	tab, ok := tabs.Get(tabID)
	if !ok || len(tab.PaneIDs) == 0 {
		return ""
	}
	for _, pid := range tab.PaneIDs {
		if pane, exists := pmap.Get(pid); exists && pane.IsActive {
			return pid
		}
	}
	return tab.PaneIDs[0]
}

// ActivateTab is `activate_tab(tab_id, tabs, dry_run, pmap)`: raise the tab's
// focused pane, falling back to `POST /api/1.0/tabs/<id>/activate` (same window
// only). Returns the exit code.
func ActivateTab(tabID int, tabs *Tabs, dryRun bool, pmap PaneMap, deps Deps) int {
	if dryRun {
		return 0
	}
	if pmap.Len() > 0 {
		if RaisePane(TabFocusPane(tabID, tabs, pmap), pmap, deps) {
			return 0
		}
	}
	// Fallback — same-window only; the report() warning covers the cross-window case.
	if deps.WrapperPost == nil {
		return 1
	}
	status, _, err := deps.WrapperPost("/api/1.0/tabs/"+strconv.Itoa(tabID)+"/activate", wrapperTimeout)
	if err != nil {
		return 1
	}
	if status >= 200 && status < 300 {
		return 0
	}
	return 1
}

// Report is `report(tab_id, tabs, dry_run, raised)`: print the jump line, plus
// the cross-window warning when the raise hook was unavailable and the target
// window differs from the caller's.
func Report(tabID int, tabs *Tabs, dryRun, raised bool, out io.Writer, deps Deps) {
	tab, ok := tabs.Get(tabID)
	if !ok {
		return
	}
	win := tab.WindowID
	cur := CurrentWindow(deps)
	name := CleanTitle(tab.Title)
	verb := "↪️ jumped to"
	if dryRun {
		verb = "would jump to"
	}
	line := fmt.Sprintf("%s %s — tab %d, window %s", verb, name, tabID, optInt(win))
	if !raised && cur != nil && win != nil && *cur != *win {
		line += fmt.Sprintf("\n   ⚠️  target is in window %d, you are in %d — raise hook unavailable and activate-tab cannot cross windows; switch window yourself to see it", *win, *cur)
	}
	_, _ = fmt.Fprintln(out, line)
}

// PaneSessions is `pane_sessions(pmap)`: `{pane_id: session_id}` for panes whose
// running Claude session can be identified.
//
// Built from `~/.claude/sessions/<pid>.json` (pid -> sessionId), joined to panes
// through the tty (`ps` gives pid -> tty, wezterm gives pane -> tty_name). A
// dtach-wrapped session's `claude` runs on the pty the dtach server allocated,
// not on the pane's tty, so the tty join misses it; the dtach socket is the join
// key there (claude pid -> parent dtach server argv -> socket; pane tty -> dtach
// attach client argv -> socket).
//
// ok=false is the Python's None: the `ps` read failed — distinct from an empty
// map, which means the join ran and identified nothing (or the registry held no
// entries, in which case `ps` is never called). The caller's ownership filter
// fails open either way, but only None means the filter never ran.
func PaneSessions(pmap PaneMap, deps Deps) (map[string]string, bool) {
	type regEntry struct {
		pidKey string
		pid    int
		sid    string
	}
	sidByPID := map[string]string{}
	ordered := make([]regEntry, 0)
	paths, _ := filepath.Glob(filepath.Join(deps.SessionsDir, "*.json"))
	for _, path := range paths {
		raw, err := readFile(path)
		if err != nil {
			continue
		}
		var d map[string]any
		if err := json.Unmarshal(raw, &d); err != nil {
			continue
		}
		pidRaw, hasPID := d["pid"]
		sidRaw, hasSID := d["sessionId"]
		if !hasPID || !hasSID {
			continue
		}
		sidText, ok := sidRaw.(string)
		if !ok {
			continue
		}
		pidKey := pyStr(pidRaw)
		pid, _ := pidRaw.(float64)
		sidByPID[pidKey] = sidText
		ordered = append(ordered, regEntry{pidKey: pidKey, pid: int(pid), sid: sidText})
	}
	if len(sidByPID) == 0 {
		return map[string]string{}, true
	}
	if deps.PS == nil {
		return nil, false
	}
	ps, ok := deps.PS()
	if !ok {
		return nil, false
	}
	snap := pkg.ParseDtachProcs(ps)
	ttyByPID := map[int]string{}
	for _, proc := range snap {
		if proc.TTY != "" && proc.TTY != "??" {
			ttyByPID[proc.PID] = proc.TTY
		}
	}
	sidByTTY := map[string]string{}
	sidBySocket := map[string]string{}
	for _, entry := range ordered {
		if tty, exists := ttyByPID[entry.pid]; exists && tty != "" {
			sidByTTY[tty] = entry.sid
		}
		if socket := snap.SocketForPID(entry.pid); socket != "" {
			sidBySocket[socket] = entry.sid
		}
	}
	out := map[string]string{}
	for _, pane := range pmap.IDs() {
		p, _ := pmap.Get(pane)
		tty := strings.ReplaceAll(p.TTYName, "/dev/", "")
		if tty == "" {
			continue
		}
		if sid, exists := sidByTTY[tty]; exists {
			out[pane] = sid
			continue
		}
		if socket := snap.SocketForTTY(tty); socket != "" {
			if sid, exists := sidBySocket[socket]; exists {
				out[pane] = sid
			}
		}
	}
	return out, true
}

// ActivatePaneByID is `activate_pane_by_id(pane, tabs, pmap, dry_run)`. The caller
// has already checked `pane in pmap`.
func ActivatePaneByID(pane string, tabs *Tabs, pmap PaneMap, dryRun bool, out io.Writer, deps Deps) int {
	p, _ := pmap.Get(pane)
	tid := p.TabID
	if dryRun {
		_, _ = fmt.Fprintf(out, "would activate pane %s (tab %s, window %s)\n", pane, optInt(tid), optInt(p.WindowID))
		return 0
	}
	raised := RaisePane(pane, pmap, deps)
	if !raised && deps.WrapperPost != nil {
		_, _, _ = deps.WrapperPost("/api/1.0/panes/"+pane+"/activate", wrapperTimeout)
	}
	if tid != nil {
		Report(*tid, tabs, false, raised, out, deps)
	}
	return 0
}

// PaneJoin is the result of `--pane-join <session-id>`: the Go pane→session join
// for one session, consumed by `scripts/close-worker.py` through
// `claude-wrapper jump --pane-join`.
type PaneJoin struct {
	WeztermOK bool    `json:"wezterm_ok"`
	PSOK      bool    `json:"ps_ok"`
	Pane      *string `json:"pane"`
}

// PaneJoinFor resolves the single pane that maps to sessionID, preserving the
// Python's three unreadable states: WeztermOK=false is an unreadable pane list,
// PSOK=false an unreadable `ps`, and Pane=nil no single live pane match.
func PaneJoinFor(sessionID string, deps Deps) PaneJoin {
	pmap, ok := WeztermPanes(deps)
	if !ok {
		return PaneJoin{WeztermOK: false}
	}
	byPane, psOK := PaneSessions(pmap, deps)
	if !psOK {
		return PaneJoin{WeztermOK: true, PSOK: false}
	}
	matches := make([]string, 0, 1)
	for _, pane := range pmap.IDs() {
		if sid, exists := byPane[pane]; exists && sid == sessionID {
			matches = append(matches, pane)
		}
	}
	result := PaneJoin{WeztermOK: true, PSOK: true}
	if len(matches) == 1 {
		result.Pane = &matches[0]
	}
	return result
}

func paneJoinJSON(sessionID string, deps Deps) string {
	raw, _ := json.Marshal(PaneJoinFor(sessionID, deps))
	return string(raw)
}

// optInt renders an optional int the way the Python's f-string renders None.
func optInt(v *int) string {
	if v == nil {
		return "None"
	}
	return strconv.Itoa(*v)
}

// writeTTY writes payload to the tty path, the OSC escape raise path.
func writeTTY(tty string, payload []byte) error {
	// #nosec G304 -- the pane's tty_name from the live pane list.
	fh, err := os.OpenFile(tty, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	if _, err := fh.Write(payload); err != nil {
		_ = fh.Close()
		return err
	}
	return fh.Close()
}
