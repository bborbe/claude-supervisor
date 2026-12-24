// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package jump is the Go port of `scripts/jump.py` — the executor behind
// `/supervisor:jump`.
//
// Same arguments, stdout and exit codes as the Python: bare `jump` jumps to the
// newest session needing attention (rotating through them), `jump <N>` activates
// tab N or pane N (refusing only when both exist and disagree), `jump tab:<N>`,
// `jump pane:<N>`, `jump <name>` matches a tab title, `jump <session-id>` resolves
// a session id prefix, `--list` prints the attention queue, `--reset` clears the
// rotation state and `--dry-run` activates nothing.
//
// The attention queue is classified through `pkg/wnmsurface`, the Go port of the
// `who-needs-me.py` predicates the Python borrowed, so the two surfaces cannot
// disagree about who needs the operator.
package jump

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	rootpkg "github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/closerstatus"
	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
	"github.com/bborbe/claude-supervisor/pkg/transcriptage"
	"github.com/bborbe/claude-supervisor/pkg/wnmsurface"
)

const (
	// CooldownDefaultMin is the default minutes a skipped session stays out of the
	// bare-jump rotation.
	CooldownDefaultMin = 15
	// liveWindow is who-needs-me's LIVE_WINDOW: a transcript older than this with no
	// registry entry is provably finished.
	liveWindow = 5 * time.Minute
	// listTimeout bounds one wezterm / ps subprocess, matching the Python's 5 s.
	listTimeout = 5 * time.Second
)

// Pane is one WezTerm pane from `wezterm cli list --format json`.
type Pane struct {
	PaneID   int    `json:"pane_id"`
	TabID    *int   `json:"tab_id"`
	WindowID *int   `json:"window_id"`
	Title    string `json:"title"`
	TTYName  string `json:"tty_name"`
	IsActive bool   `json:"is_active"`
}

// PaneMap is the Python's `{str(pane_id): pane}` dict: keyed by pane id text and
// iterated in listing order (the Python dict preserves the JSON array order, and
// the order decides a tab's first title and first pane).
type PaneMap struct {
	order []string
	byID  map[string]Pane
}

// NewPaneMap builds a pane map in listing order. A duplicate pane id overwrites
// the value while keeping its first position, as the Python dict comprehension
// does.
func NewPaneMap(panes ...Pane) PaneMap {
	m := PaneMap{byID: make(map[string]Pane, len(panes))}
	for _, pane := range panes {
		id := strconv.Itoa(pane.PaneID)
		if _, seen := m.byID[id]; !seen {
			m.order = append(m.order, id)
		}
		m.byID[id] = pane
	}
	return m
}

// Get returns the pane for id, and whether it exists.
func (m PaneMap) Get(id string) (Pane, bool) {
	pane, ok := m.byID[id]
	return pane, ok
}

// Has reports whether id names a pane in the map.
func (m PaneMap) Has(id string) bool {
	_, ok := m.byID[id]
	return ok
}

// IDs returns the pane ids in listing order.
func (m PaneMap) IDs() []string {
	out := make([]string, len(m.order))
	copy(out, m.order)
	return out
}

// Len returns the number of panes.
func (m PaneMap) Len() int { return len(m.order) }

// Tab is one WezTerm tab built from its panes.
type Tab struct {
	WindowID *int
	Title    string
	PaneIDs  []string
}

// Tabs is the Python's `{tab_id(int): Tab}` dict, in first-appearance order.
type Tabs struct {
	order []int
	byID  map[int]*Tab
}

// NewTabs returns an empty tab map.
func NewTabs() *Tabs {
	return &Tabs{byID: map[int]*Tab{}}
}

// Get returns the tab for id, and whether it exists.
func (t *Tabs) Get(id int) (*Tab, bool) {
	tab, ok := t.byID[id]
	return tab, ok
}

// Has reports whether id names a tab.
func (t *Tabs) Has(id int) bool {
	_, ok := t.byID[id]
	return ok
}

// IDs returns the tab ids in first-appearance order.
func (t *Tabs) IDs() []int {
	out := make([]int, len(t.order))
	copy(out, t.order)
	return out
}

// Len returns the number of tabs.
func (t *Tabs) Len() int { return len(t.order) }

// Deps are every external input the command reads, injected so the rules are
// testable without a live WezTerm, session registry or attention store.
type Deps struct {
	Getenv func(string) string
	Now    func() time.Time
	// GoOS decides whether the macOS `open -a WezTerm` app raise runs.
	GoOS string

	SessionsDir  string
	VisitedPath  string
	StateDir     string
	ProjectsDir  string
	ObsidianRoot string

	// WrapperGet is the Python's `_wrapper_get`: GET one claude-wrapper pane route,
	// returning (status, body). err is a transport failure (the Python's exception
	// out of urlopen — HTTPError is returned as its status instead).
	WrapperGet func(path string, timeout time.Duration) (int, string, error)
	// WrapperPost is the Python's `_wrapper_post`: POST one claude-wrapper pane
	// route, returning (status, body).
	WrapperPost func(path string, timeout time.Duration) (int, string, error)
	// ListPanes reads the pane list. nil uses DefaultWeztermPanes over WrapperGet.
	// ok=false is the Python's None: the query failed, which is not the same
	// answer as a wrapper holding no panes.
	ListPanes func() (PaneMap, bool)
	// WriteTTY writes the OSC 1337 SetUserVar escape to the pane's tty.
	WriteTTY func(tty string, payload []byte) error
	// RaiseApp runs `open -a WezTerm` (best effort, darwin only).
	RaiseApp func()
	// PS runs `ps -axww -o pid=,ppid=,tty=,args=`. ok=false is the Python's None:
	// the read failed.
	PS func() (string, bool)

	// LoadNeeds is who-needs-me's `load("needs")`: the open attention records for
	// this session's suffix, minus the caller's own.
	LoadNeeds func() []wnmsurface.Record
	// LiveSessionIDs is who-needs-me's `live_session_ids()`: the session ids the
	// registry currently holds. ok=false is None — the registry could not be read.
	LiveSessionIDs func() (map[string]struct{}, bool)
	// TranscriptAge is `session_transcript_age()`: how long ago the session's
	// transcript was last written. An absent transcript is a very large age.
	TranscriptAge func(sessionID string) time.Duration
	// PostedCloser is who-needs-me's `posted_closer()`: the closer a session
	// already posted a card for, or "".
	PostedCloser func(sessionID string) string
	// TaskStatus is who-needs-me's `task_status_from_closer()`: the anchored task's
	// `status:` value, or "" when there is no anchor. nil uses the real transcript
	// read over TaskStatusFetcher.
	TaskStatus func(rec wnmsurface.Record) string
	// TaskStatusFetcher is the vault-api task projection seam the default
	// TaskStatus read resolves the closer's anchored task against. nil resolves every
	// link to "not found" (fail-closed).
	TaskStatusFetcher closerstatus.Fetcher
	// PaneSessionsFn overrides PaneSessions inside AttentionQueue (tests). nil uses
	// PaneSessions(pmap, deps).
	PaneSessionsFn func(pmap PaneMap) (map[string]string, bool)
}

// DefaultDeps wires the command to the live system.
func DefaultDeps() Deps {
	home, _ := os.UserHomeDir()
	homeDir := func(parts ...string) string {
		return filepath.Join(append([]string{home}, parts...)...)
	}
	stateDir := os.Getenv("ATTENTION_STATE_DIR")
	if stateDir == "" {
		stateDir = homeDir(".claude", "state", "attention")
	}
	projectsDir := os.Getenv("PROJECTS_DIR")
	if projectsDir == "" {
		projectsDir = homeDir(".claude", "projects")
	}
	sessionsDir := homeDir(".claude", "sessions")
	wnmSessionsDir := os.Getenv("SESSIONS_DIR")
	if wnmSessionsDir == "" {
		wnmSessionsDir = sessionsDir
	}
	obsidianRoot := homeDir("vaults")
	getenv := os.Getenv
	visitedPath := VisitedPathFromEnv(getenv, home)
	vaultAPIURL := strings.TrimSpace(getenv("VAULT_API_URL"))
	if vaultAPIURL == "" {
		vaultAPIURL = rootpkg.DefaultVaultAPIURL
	}
	vaultClient := rootpkg.VaultAPIClientFromEnv(vaultAPIURL)
	taskStatusFetcher := func(ctx context.Context, fields []string) ([]closerstatus.Row, error) {
		rows, err := vaultClient.ListFields(ctx, "task", fields)
		if err != nil {
			return nil, err
		}
		out := make([]closerstatus.Row, 0, len(rows))
		for _, row := range rows {
			out = append(out, closerstatus.Row{
				Vault: row.Vault, Path: row.Path, Title: row.Title, Status: row.Status,
			})
		}
		return out, nil
	}
	nowFn := time.Now
	ageReader := transcriptage.New(transcriptage.Config{ProjectsDir: projectsDir})
	wrapperGet := defaultWrapperGet(getenv)
	wrapperPost := defaultWrapperPost(getenv)
	deps := Deps{
		Getenv:            getenv,
		Now:               time.Now,
		GoOS:              runtime.GOOS,
		SessionsDir:       sessionsDir,
		VisitedPath:       visitedPath,
		StateDir:          stateDir,
		ProjectsDir:       projectsDir,
		ObsidianRoot:      obsidianRoot,
		TaskStatusFetcher: taskStatusFetcher,
		WrapperGet:        wrapperGet,
		WrapperPost:       wrapperPost,
		ListPanes:         nil, // filled below: DefaultWeztermPanes over WrapperGet
		WriteTTY:          writeTTY,
		RaiseApp:          raiseApp,
		PS: func() (string, bool) {
			return runOutput(listTimeout, "ps", "-axww", "-o", "pid=,ppid=,tty=,args=")
		},
		LoadNeeds: func() []wnmsurface.Record { return defaultLoadNeeds(stateDir) },
		LiveSessionIDs: func() (map[string]struct{}, bool) {
			return defaultLiveSessionIDs(wnmSessionsDir)
		},
		TranscriptAge: func(sessionID string) time.Duration {
			return transcriptAgeDuration(ageReader, sessionID)
		},
		PostedCloser: func(sessionID string) string {
			return defaultPostedCloser(stateDir, sessionID, nowFn)
		},
	}
	deps.ListPanes = func() (PaneMap, bool) { return DefaultWeztermPanes(deps) }
	return deps
}

// Main is the CLI: `jump [target] [--list] [--dry-run] [--cooldown MIN] [--reset]`,
// returning the exit code.
func Main(args []string, stdout, stderr io.Writer, deps Deps) int {
	parsed, errMsg, showHelp := parseArgs(args)
	if showHelp {
		_, _ = io.WriteString(stdout, helpText)
		return 0
	}
	if errMsg != "" {
		_, _ = io.WriteString(stderr, usageLine+progName+": error: "+errMsg+"\n")
		return 2
	}

	if parsed.HasPaneJoin {
		_, _ = fmt.Fprintln(stdout, paneJoinJSON(parsed.PaneJoin, deps))
		return 0
	}

	ctx := context.Background()
	if parsed.Reset {
		if err := os.Remove(deps.VisitedPath); err != nil && !os.IsNotExist(err) {
			_, _ = io.WriteString(stderr, "❌ "+err.Error()+"\n")
			return 1
		} else if err != nil {
			_, _ = io.WriteString(stdout, "Rotation state was already empty.\n")
			return 0
		}
		_, _ = io.WriteString(stdout, "Rotation state cleared — every blocked session is back in the queue.\n")
		return 0
	}

	pmap, ok := WeztermPanes(deps)
	if !ok {
		_, _ = io.WriteString(stderr, "❌ `pane list` unreadable — the pane list failed, so no pane can be resolved. Is this session inside WezTerm, and is WEZTERM_UNIX_SOCKET set correctly?\n")
		return 1
	}
	tabs := BuildTabs(pmap)

	if parsed.List {
		queue := AttentionQueue(ctx, pmap, deps, stderr)
		if len(queue) == 0 {
			_, _ = io.WriteString(stdout, "Nothing needs you.\n")
			return 0
		}
		_, _ = io.WriteString(stdout, "Needs you ("+strconv.Itoa(len(queue))+", newest first)\n")
		visited := LoadVisited(deps)
		cooldown := time.Duration(parsed.Cooldown * float64(time.Minute))
		now := nowOf(deps)
		_, skipped, nextIdx := pickNextIndex(queue, visited, cooldown, now)
		for i, rec := range queue {
			if rec.SessionName == "" {
				rec.SessionName = enrichmentName(rec.SessionID)
			}
			pane := rec.Pane
			tid := "None"
			if p, exists := pmap.Get(pane); exists && p.TabID != nil {
				tid = strconv.Itoa(*p.TabID)
			}
			mark := " "
			if i == nextIdx {
				mark = "→"
			} else if !IsFresh(rec, visited, cooldown, now) {
				mark = "·"
			}
			label := truncRunes(CleanTitle(NameOf(rec, pmap, nil)), 46)
			_, _ = io.WriteString(stdout, " "+mark+" tab "+padLeftRunes(tid, 4)+"  "+
				padLeftRunes(Age(rec.TS, now), 7)+"  "+padRightRunes(label, 46)+"  "+
				rec.Kind+": "+truncRunes(rec.Detail, 50)+"\n")
		}
		if skipped > 0 {
			_, _ = io.WriteString(stdout, "   · = visited in the last "+formatG(parsed.Cooldown)+"m, out of rotation ("+
				strconv.Itoa(skipped)+" of "+strconv.Itoa(len(queue))+"). --reset clears it.\n")
		}
		return 0
	}

	if !parsed.HasTarget {
		queue := AttentionQueue(ctx, pmap, deps, stderr)
		if len(queue) == 0 {
			_, _ = io.WriteString(stdout, "Nothing needs you — nothing to jump to.\n")
			return 0
		}
		visited := LoadVisited(deps)
		cooldown := time.Duration(parsed.Cooldown * float64(time.Minute))
		rec, skipped := PickNext(queue, visited, cooldown, nowOf(deps))
		pane := rec.Pane
		var tid *int
		if p, exists := pmap.Get(pane); exists {
			tid = p.TabID
		}
		if tid == nil {
			_, _ = io.WriteString(stderr, "❌ attention row has pane "+pane+", not in the live pane list.\n")
			return 1
		}
		raised := parsed.DryRun || RaisePane(pane, pmap, deps)
		if !raised && deps.WrapperPost != nil {
			_, _, _ = deps.WrapperPost("/api/1.0/panes/"+pane+"/activate", wrapperTimeout)
		}
		if !parsed.DryRun {
			RecordVisit(rec.SessionID, visited, deps)
		}
		Report(*tid, tabs, parsed.DryRun, raised, stdout, deps)
		if skipped > 0 {
			n := len(queue)
			if skipped >= n {
				_, _ = io.WriteString(stdout, "   · all "+strconv.Itoa(n)+" recently visited — this is the least-recently-seen of them\n")
			} else {
				_, _ = io.WriteString(stdout, "   · skipped "+strconv.Itoa(skipped)+" of "+strconv.Itoa(n)+
					" visited in the last "+formatG(parsed.Cooldown)+"m (--reset to clear, --list to see them)\n")
			}
		}
		return 0
	}

	target := parsed.Target
	if strings.HasPrefix(target, "tab:") {
		raw := strings.SplitN(target, ":", 2)[1]
		n, err := strconv.Atoi(raw)
		if !isDigits(raw) || err != nil || !tabs.Has(n) {
			_, _ = io.WriteString(stderr, "❌ no live tab "+raw+".\n")
			return 1
		}
		rc := ActivateTab(n, tabs, parsed.DryRun, pmap, deps)
		Report(n, tabs, parsed.DryRun, rc == 0, stdout, deps)
		return 0
	}

	if strings.HasPrefix(target, "pane:") {
		pane := strings.SplitN(target, ":", 2)[1]
		if !pmap.Has(pane) {
			_, _ = io.WriteString(stderr, "❌ no live pane "+pane+".\n")
			return 1
		}
		return ActivatePaneByID(pane, tabs, pmap, parsed.DryRun, stdout, deps)
	}

	if isDigits(target) {
		n, _ := strconv.Atoi(target)
		kind, id, errMsg := ResolveNumber(n, tabs, pmap)
		if kind == "" {
			_, _ = io.WriteString(stderr, errMsg+"\n")
			return 1
		}
		if kind == "pane" {
			return ActivatePaneByID(strconv.Itoa(id), tabs, pmap, parsed.DryRun, stdout, deps)
		}
		rc := ActivateTab(id, tabs, parsed.DryRun, pmap, deps)
		Report(id, tabs, parsed.DryRun, rc == 0, stdout, deps)
		return 0
	}

	if LooksLikeSessionRef(target) {
		tid, errMsg := ResolveSessionRef(target, tabs, deps)
		if tid == nil {
			_, _ = io.WriteString(stderr, errMsg+"\n")
			return 1
		}
		rc := ActivateTab(*tid, tabs, parsed.DryRun, pmap, deps)
		Report(*tid, tabs, parsed.DryRun, rc == 0, stdout, deps)
		return 0
	}

	tid, errMsg := ResolveName(target, tabs)
	if tid == nil {
		_, _ = io.WriteString(stderr, errMsg+"\n")
		return 1
	}
	rc := ActivateTab(*tid, tabs, parsed.DryRun, pmap, deps)
	Report(*tid, tabs, parsed.DryRun, rc == 0, stdout, deps)
	return 0
}

func nowOf(deps Deps) time.Time {
	if deps.Now != nil {
		return deps.Now()
	}
	return time.Now()
}

func raiseApp() {
	if runtime.GOOS != "darwin" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), listTimeout)
	defer cancel()
	_ = exec.CommandContext(ctx, "open", "-a", "WezTerm").Run()
}

// runOutput runs a command and returns stdout; ok=false on any start error,
// timeout or non-zero exit.
func runOutput(timeout time.Duration, name string, args ...string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	// #nosec G204 -- the binary and arguments are compile-time literals.
	out, err := exec.CommandContext(ctx, name, args...).Output()
	if err != nil {
		return "", false
	}
	return string(out), true
}

func defaultLoadNeeds(stateDir string) []wnmsurface.Record {
	ctx := context.Background()
	cfg, err := sweepgate.Config{FeedDir: stateDir}.WithDefaults(ctx)
	if err != nil {
		return nil
	}
	_, all, err := sweepgate.SharedFeedCache().ReadFeedRecords(ctx, cfg, time.Now())
	if err != nil {
		return nil
	}
	legacyVouched := legacyStoreVouched(stateDir)
	src := make([]wnmsurface.Record, 0, len(all))
	for _, rec := range all {
		src = append(src, wnmsurface.Record{
			SessionID:    rec.SessionID,
			Pane:         rec.Pane,
			Kind:         rec.Kind,
			State:        rec.State,
			Detail:       rec.Detail,
			Event:        rec.Event,
			ItemID:       rec.ItemID,
			Replayed:     rec.Replayed,
			StoreVouched: (!rec.Replayed && rec.Mechanism != "") || legacyVouched[rec.SessionID],
			TS:           rec.TS,
		})
	}
	out, err := wnmsurface.Load(ctx, "needs", os.Getenv("CLAUDE_CODE_SESSION_ID"), src, stateDir)
	if err != nil {
		return src
	}
	return out
}

// enrichmentName is who-needs-me's `enrichment(session_id)["session_name"]`: the
// name the watcher's enrichment record carries, "" when absent. `name_of()` renders
// it as the row's label when the pane title is not preferred.
func enrichmentName(sessionID string) string {
	if sessionID == "" {
		return ""
	}
	dirs := enrichedDirs()
	for _, dir := range dirs {
		raw, err := readFile(filepath.Join(dir, sessionID+".json"))
		if err != nil {
			continue
		}
		var rec struct {
			SessionName string `json:"session_name"`
		}
		if err := json.Unmarshal(raw, &rec); err != nil {
			continue
		}
		return rec.SessionName
	}
	return ""
}

// enrichedDirs is who-needs-me's ENRICHED then LEGACY_ENRICHED: the moved
// `$XDG_STATE_HOME` (or `~/.local/state`) watcher dir, with the pre-move
// `~/.claude/state/attention-watcher/enriched` fallback unless
// ATTENTION_WATCHER_DIR pins the dir explicitly.
func enrichedDirs() []string {
	home, _ := os.UserHomeDir()
	if watcherDir := os.Getenv("ATTENTION_WATCHER_DIR"); watcherDir != "" {
		return []string{filepath.Join(watcherDir, "enriched")}
	}
	stateHome := os.Getenv("XDG_STATE_HOME")
	if stateHome == "" {
		stateHome = filepath.Join(home, ".local", "state")
	}
	return []string{
		filepath.Join(stateHome, "claude-supervisor", "attention-watcher", "enriched"),
		filepath.Join(home, ".claude", "state", "attention-watcher", "enriched"),
	}
}

// legacyStoreVouched reads the legacy `<sid>.needs.json` snapshots' own
// store_vouched flag: the sweepgate reader does not carry it, and a legacy row
// that the store vouched must stay exempt from the transcript-staleness filter.
func legacyStoreVouched(stateDir string) map[string]bool {
	out := map[string]bool{}
	paths, _ := filepath.Glob(filepath.Join(stateDir, "*.needs.json"))
	for _, path := range paths {
		raw, err := readFile(path)
		if err != nil {
			continue
		}
		var rec struct {
			SessionID    string `json:"session_id"`
			StoreVouched bool   `json:"store_vouched"`
		}
		if err := json.Unmarshal(raw, &rec); err != nil || rec.SessionID == "" {
			continue
		}
		if rec.StoreVouched {
			out[rec.SessionID] = true
		}
	}
	return out
}

// VisitedPathFromEnv resolves who-needs-me's moved VISITED_PATH: JUMP_VISITED_PATH
// wins, else `$XDG_STATE_HOME` (or `~/.local/state`)/claude-supervisor/jump-visited.json,
// with a leading `~` expanded against home.
func VisitedPathFromEnv(getenv func(string) string, home string) string {
	if value := getenv("JUMP_VISITED_PATH"); value != "" {
		if strings.HasPrefix(value, "~/") {
			return filepath.Join(home, value[2:])
		}
		if value == "~" {
			return home
		}
		return value
	}
	stateHome := getenv("XDG_STATE_HOME")
	if stateHome == "" {
		stateHome = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(stateHome, "claude-supervisor", "jump-visited.json")
}
