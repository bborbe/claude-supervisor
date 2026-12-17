// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package flaggedblockers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/attentionaskpoll"
)

// Default endpoints.
const (
	DefaultVaultAPI = "http://localhost:9091"
	DefaultWrapper  = "http://127.0.0.1:18090"
)

// MainDeps are the CLI's seams.
type MainDeps struct {
	Stdout     io.Writer
	Stderr     io.Writer
	Now        func() time.Time
	FetchJSON  func(url string) (any, error)
	RunCommand func(argv []string, timeout time.Duration) (string, int, error)
	// PollCard runs the in-process attention-ask poll for one item and returns its
	// stdout; nil means pkg/attentionaskpoll against the configured store.
	PollCard   func(ctx context.Context, itemID string) string
	ScriptsDir string
	WrapperBin string
	// ManagerFor resolves the live manager for a goal; main wires the in-process
	// manager-for subcommand here.
	ManagerFor func(goal, vault string) (string, error)
}

// DefaultMainDeps wires the real system.
func DefaultMainDeps() MainDeps {
	wrapper := os.Getenv("CLAUDE_WRAPPER_BIN")
	if wrapper == "" {
		wrapper = "/opt/homebrew/bin/claude-wrapper"
	}
	return MainDeps{
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		Now:    time.Now,
		FetchJSON: func(rawURL string) (any, error) {
			client := &http.Client{Timeout: 30 * time.Second}
			resp, err := client.Get(rawURL)
			if err != nil {
				return nil, err
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode >= http.StatusMultipleChoices {
				return nil, fmt.Errorf("HTTP Error %d: %s", resp.StatusCode, resp.Status)
			}
			var payload any
			if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
				return nil, err
			}
			return payload, nil
		},
		RunCommand: func(argv []string, timeout time.Duration) (string, int, error) {
			if len(argv) == 0 {
				return "", 1, errors.New("empty command")
			}
			ctxTimeout := timeout
			if ctxTimeout <= 0 {
				ctxTimeout = 30 * time.Second
			}
			cmd := exec.Command(argv[0], argv[1:]...)
			var stdout bytes.Buffer
			var stderr bytes.Buffer
			cmd.Stdin = strings.NewReader("")
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			if err := cmd.Start(); err != nil {
				return "", 1, err
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case err := <-done:
				if err != nil {
					var exitErr *exec.ExitError
					if errors.As(err, &exitErr) {
						return stdout.String(), exitErr.ExitCode(), err
					}
					return stdout.String(), 1, err
				}
				return stdout.String(), 0, nil
			case <-time.After(ctxTimeout):
				_ = cmd.Process.Kill()
				<-done
				return stdout.String(), 1, errors.New("command timed out")
			}
		},
		ScriptsDir: expandHomePath(pkg.SupervisorScriptsDir),
		WrapperBin: wrapper,
	}
}

func expandHomePath(path string) string {
	if path == "~" {
		home, err := os.UserHomeDir()
		if err == nil {
			return home
		}
		return path
	}
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

// Index pages by (vault, title), loading open statuses up front and aborted lazily.
type Index struct {
	fetch    func(string) (any, error)
	base     string
	pages    map[string]map[string]any
	lazyDone bool
	err      error
}

// Err is the first fetch error the index saw, or nil.
func (i *Index) Err() error { return i.err }

// NewIndex creates an Index over base.
func NewIndex(fetch func(string) (any, error), base string) *Index {
	index := &Index{
		fetch: fetch, base: strings.TrimRight(base, "/"), pages: map[string]map[string]any{},
	}
	for _, status := range OpenStatuses {
		index.load("/api/v1/tasks?status="+status, "task")
	}
	index.load("/api/v1/goals", "goal")
	return index
}

func (i *Index) load(path, kind string) {
	data, err := i.fetch(i.base + path)
	if err != nil {
		if i.err == nil {
			i.err = err
		}
		return
	}
	root, ok := data.(map[string]any)
	if !ok {
		if i.err == nil {
			i.err = fmt.Errorf("response is not a JSON object")
		}
		return
	}
	for _, item := range mapList(root["items"]) {
		page := map[string]any{}
		for k, v := range item {
			page[k] = v
		}
		page["kind"] = kind
		key := strOf(page["vault"]) + "\x00" + strOf(page["title"])
		if _, exists := i.pages[key]; !exists {
			i.pages[key] = page
		}
	}
}

// Get returns the page for (vault, title), loading aborted lazily on a miss.
func (i *Index) Get(vault, title string) map[string]any {
	key := vault + "\x00" + title
	page, ok := i.pages[key]
	if !ok && !i.lazyDone {
		i.lazyDone = true
		for _, status := range LazyStatuses {
			i.load("/api/v1/tasks?status="+status, "task")
		}
		page = i.pages[key]
	}
	return page
}

// Frontmatter fetches the full frontmatter of one task.
func (i *Index) Frontmatter(page map[string]any) map[string]any {
	id := strOf(page["id"])
	if id == "" {
		return map[string]any{}
	}
	data, err := i.fetch(i.base + "/api/v1/tasks/" + url.PathEscape(id))
	if err != nil {
		if i.err == nil {
			i.err = err
		}
		return map[string]any{}
	}
	root, ok := data.(map[string]any)
	if !ok {
		if i.err == nil {
			i.err = fmt.Errorf("task response is not a JSON object")
		}
		return map[string]any{}
	}
	if fm, ok := root["frontmatter"].(map[string]any); ok {
		return fm
	}
	return map[string]any{}
}

// LiveSessions returns the live session ids from liveness rows.
func LiveSessions(rows any) map[string]bool {
	out := map[string]bool{}
	items, ok := rows.([]any)
	if !ok {
		return out
	}
	for _, item := range items {
		row, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if strOf(row["liveness"]) == "live" {
			if sid := strOf(row["session_id"]); sid != "" {
				out[sid] = true
			}
		}
	}
	return out
}

func vaultPaths(run func([]string, time.Duration) (string, int, error)) (map[string]string, error) {
	stdout, code, err := run([]string{"vault-cli", "--output", "json", "config", "list"}, 30*time.Second)
	if err != nil && code == 0 {
		return nil, err
	}
	if code != 0 {
		return nil, fmt.Errorf("vault-cli config list exited %d", code)
	}
	var entries []map[string]any
	if err := json.Unmarshal([]byte(stdout), &entries); err != nil {
		return nil, fmt.Errorf("vault-cli config list is not JSON: %v", err)
	}
	out := map[string]string{}
	for _, entry := range entries {
		name, path := strOf(entry["name"]), strOf(entry["path"])
		if name != "" && path != "" {
			out[name] = path
		}
	}
	return out, nil
}

func managerResolver(deps MainDeps, paths map[string]string) func(string, string) (string, error) {
	resolvedPaths := paths
	cache := map[string]string{}
	return func(vault, subject string) (string, error) {
		if resolvedPaths == nil {
			var err error
			resolvedPaths, err = vaultPaths(deps.RunCommand)
			if err != nil {
				return "", err
			}
		}
		path, ok := resolvedPaths[vault]
		if !ok || path == "" {
			return "", fmt.Errorf("vault %s is not in vault-cli's config", pyRepr(vault))
		}
		key := path + "\x00" + subject
		if value, ok := cache[key]; ok {
			return value, nil
		}
		if deps.ManagerFor == nil {
			return "", errors.New("manager-for is not configured")
		}
		manager, err := deps.ManagerFor(subject, path)
		if err != nil {
			return "", err
		}
		cache[key] = manager
		return manager, nil
	}
}

// ReadSlot reads the worker count and target from the scripts that own them.
func ReadSlot(deps MainDeps) *Slot {
	one := func(argv []string) any {
		stdout, code, err := deps.RunCommand(argv, 30*time.Second)
		if err != nil && code == 0 {
			return nil
		}
		out := strings.TrimSpace(stdout)
		if code != 0 || out == "" {
			return nil
		}
		if out == "unlimited" {
			return out
		}
		if parsed, err := strconv.Atoi(out); err == nil {
			return parsed
		}
		return nil
	}
	countValue := one([]string{deps.WrapperBin, "worker-sessions", "--count"})
	var count *int
	if value, ok := countValue.(int); ok {
		count = &value
	}
	target := one([]string{deps.WrapperBin, "worker-target"})
	return &Slot{Count: count, Target: target}
}

// Act acts on stored cards with answers. The poll runs in-process through
// pkg/attentionaskpoll (or deps.PollCard in tests); the `--attention-ask` script path
// the CLI still accepts is no longer executed.
func Act(stateDir string, deps MainDeps, readRow func(string, string) (map[string]any, error), liveOf func() map[string]bool) int {
	if readRow == nil {
		if deps.FetchJSON == nil {
			deps.FetchJSON = DefaultMainDeps().FetchJSON
		}
		index := NewIndex(deps.FetchJSON, DefaultVaultAPI)
		readRow = func(vault, name string) (map[string]any, error) {
			page := index.Get(vault, name)
			if err := index.Err(); err != nil {
				return nil, err
			}
			return page, nil
		}
	}
	if liveOf == nil {
		liveOf = func() map[string]bool {
			payload, err := deps.FetchJSON(strings.TrimRight(DefaultWrapper, "/") + "/api/1.0/liveness")
			if err != nil {
				return map[string]bool{}
			}
			return LiveSessions(payload)
		}
	}
	live := liveOf()
	done := 0
	items, _ := filepath.Glob(filepath.Join(stateDir, "*.item"))
	sort.Strings(items)
	for _, item := range items {
		stem := strings.TrimSuffix(item, ".item")
		if _, err := os.Stat(stem + ".acted"); err == nil {
			continue
		}
		raw, err := os.ReadFile(item)
		if err != nil {
			continue
		}
		itemID := strings.TrimSpace(string(raw))
		short := itemID
		if len(short) > 8 {
			short = short[:8]
		}
		stdout := pollAttentionAskCard(context.Background(), deps, itemID)
		state, answer := ParsePoll(stdout)
		if state == "declined" || state == "gone" {
			_ = os.WriteFile(stem+".acted", []byte(state+"\n"), 0o600)
			fmt.Fprintf(deps.Stdout, "flagged drive: card %s %s — nothing acted, the set is not re-asked\n", short, state)
			done++
			continue
		}
		if state != "answered" {
			continue
		}
		planRaw, err := os.ReadFile(stem + ".plan.json")
		if err != nil {
			fmt.Fprintf(deps.Stdout, "flagged drive: card %s answered but its plan is unreadable — nothing acted\n", short)
			continue
		}
		var plan Plan
		if err := json.Unmarshal(planRaw, &plan); err != nil {
			fmt.Fprintf(deps.Stdout, "flagged drive: card %s answered but its plan is unreadable — nothing acted\n", short)
			continue
		}
		verdict, rows := Interpret(&plan, answer)
		flat := strings.Join(strings.Fields(answer), " ")
		if verdict == "unmatched" {
			_ = os.Remove(stem + ".item")
			_ = os.Remove(stem + ".plan.json")
			fmt.Fprintf(deps.Stdout, "flagged drive: card %s answered %q — matched no row; the card will be asked again\n", short, flat)
			done++
			continue
		}
		approved, started, handed := 0, 0, 0
		retry := false
		for _, row := range rows {
			page, err := readRow(row.Vault, row.Name)
			if err != nil {
				fmt.Fprintf(deps.Stdout, "flagged drive: card %s answered but the row could not be re-read (%v) — nothing acted, the card stays for a retry\n", short, err)
				retry = true
				break
			}
			if why := StaleReason(row, page, live); why != "" {
				_ = os.WriteFile(stem+".acted", []byte("stale\n"), 0o600)
				fmt.Fprintf(deps.Stdout, "flagged drive: card %s answered but %s changed since it was posted — %s; nothing written\n", short, row.Name, why)
				done++
				break
			}
			if row.Action == "approve" {
				_, code, _ := deps.RunCommand([]string{"vault-cli", "--vault", row.Vault, "task", "approve", row.Name, "--by", "operator"}, 30*time.Second)
				if code != 0 {
					fmt.Fprintf(deps.Stdout, "flagged drive: approve failed: %s — not handed to the tail\n", row.Name)
					continue
				}
				approved++
			} else if row.Action == "decide" {
				_, code, _ := deps.RunCommand([]string{"vault-cli", "--vault", row.Vault, "task", "set", row.Name, "status", "in_progress"}, 30*time.Second)
				if code != 0 {
					fmt.Fprintf(deps.Stdout, "flagged drive: start failed: %s — not handed to the tail\n", row.Name)
					continue
				}
				started++
			}
			fh, err := os.OpenFile(filepath.Join(stateDir, "to-open.txt"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
			if err == nil {
				_, _ = fh.WriteString(row.Vault + "|" + row.Name + "\n")
				_ = fh.Close()
			}
			handed++
		}
		if retry {
			continue
		}
		if _, err := os.Stat(stem + ".acted"); err == nil {
			continue
		}
		_ = os.WriteFile(stem+".acted", []byte(verdict+"\n"), 0o600)
		if verdict == "declined" {
			fmt.Fprintf(deps.Stdout, "flagged drive: card %s answered %q — declined, nothing acted\n", short, flat)
		} else {
			fmt.Fprintf(deps.Stdout, "flagged drive: card %s answered — approved %d, started %d, handed %d row(s) to the tail to open\n", short, approved, started, handed)
		}
		done++
	}
	return done
}

// Main runs the verb and returns its exit code.
func Main(argv []string, deps MainDeps) int {
	if deps.Stdout == nil {
		deps.Stdout = os.Stdout
	}
	if deps.Stderr == nil {
		deps.Stderr = os.Stderr
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	if deps.ScriptsDir == "" {
		deps.ScriptsDir = expandHomePath(pkg.SupervisorScriptsDir)
	}
	if deps.WrapperBin == "" {
		deps.WrapperBin = "/opt/homebrew/bin/claude-wrapper"
	}
	if deps.FetchJSON == nil {
		deps.FetchJSON = DefaultMainDeps().FetchJSON
	}
	if deps.RunCommand == nil {
		deps.RunCommand = DefaultMainDeps().RunCommand
	}
	if len(argv) == 0 {
		return 2
	}
	switch argv[0] {
	case "classify":
		return runClassify(argv[1:], deps)
	case "card":
		return runCard(argv[1:], deps)
	case "confirm":
		return runConfirm(argv[1:], deps)
	case "act":
		return runAct(argv[1:], deps)
	default:
		return 2
	}
}

func parseFlags(argv []string, specs map[string]bool, choices map[string][]string) (map[string]string, error) {
	out := map[string]string{}
	for i := 0; i < len(argv); i++ {
		token := argv[i]
		if !strings.HasPrefix(token, "--") {
			return out, fmt.Errorf("unrecognized arguments: %s", token)
		}
		name := token[2:]
		if i+1 >= len(argv) {
			return out, fmt.Errorf("argument %s: expected one argument", token)
		}
		value := argv[i+1]
		i++
		if _, ok := specs[name]; !ok {
			return out, fmt.Errorf("unrecognized arguments: %s", token)
		}
		if allowed, ok := choices[name]; ok && !containsStr(allowed, value) {
			return out, fmt.Errorf("argument --%s: invalid choice: %s", name, value)
		}
		out[name] = value
	}
	return out, nil
}

func runClassify(argv []string, deps MainDeps) int {
	flags, err := parseFlags(argv, map[string]bool{"census": true, "out": true, "vault-api": true, "wrapper": true}, nil)
	if err != nil {
		fmt.Fprintln(deps.Stderr, "flagged-blockers: "+err.Error())
		return 2
	}
	if flags["census"] == "" || flags["out"] == "" {
		fmt.Fprintln(deps.Stderr, "flagged-blockers: the following arguments are required: --census, --out")
		return 2
	}
	vaultAPI := flags["vault-api"]
	if vaultAPI == "" {
		vaultAPI = DefaultVaultAPI
	}
	wrapper := flags["wrapper"]
	if wrapper == "" {
		wrapper = DefaultWrapper
	}
	raw, err := os.ReadFile(flags["census"])
	if err != nil {
		fmt.Fprintf(deps.Stdout, "flagged drive: page, liveness or manager read failed (%v) — no card\n", err)
		return 3
	}
	var census map[string]any
	if err := json.Unmarshal(raw, &census); err != nil {
		fmt.Fprintf(deps.Stdout, "flagged drive: page, liveness or manager read failed (%v) — no card\n", err)
		return 3
	}
	index := NewIndex(deps.FetchJSON, vaultAPI)
	livePayload, err := deps.FetchJSON(strings.TrimRight(wrapper, "/") + "/api/1.0/liveness")
	if err != nil {
		fmt.Fprintf(deps.Stdout, "flagged drive: page, liveness or manager read failed (%v) — no card\n", err)
		return 3
	}
	live := LiveSessions(livePayload)
	resolver := managerResolver(deps, nil)
	var managerErr error
	managerOf := func(vault, subject string) bool {
		manager, resolveErr := resolver(vault, subject)
		if resolveErr != nil {
			if managerErr == nil {
				managerErr = resolveErr
			}
			return false
		}
		return manager != ""
	}
	plan := Classify(census, index, live, managerOf, deps.Now(), ReadSlot(deps))
	if managerErr != nil {
		fmt.Fprintf(deps.Stdout, "flagged drive: page, liveness or manager read failed (%v) — no card\n", managerErr)
		return 3
	}
	if index.Err() != nil {
		fmt.Fprintf(deps.Stdout, "flagged drive: page, liveness or manager read failed (%v) — no card\n", index.Err())
		return 3
	}
	encoded, err := json.MarshalIndent(plan, "", " ")
	if err != nil {
		fmt.Fprintf(deps.Stdout, "flagged drive: page, liveness or manager read failed (%v) — no card\n", err)
		return 3
	}
	if err := os.WriteFile(flags["out"], encoded, 0o600); err != nil {
		fmt.Fprintf(deps.Stdout, "flagged drive: page, liveness or manager read failed (%v) — no card\n", err)
		return 3
	}
	fmt.Fprintf(deps.Stdout, "flagged drive: %d blocked row(s), %d unclaimed blocker(s), %d end-of-chain blocker(s), %d cycle(s)\n",
		plan.BlockedRows, plan.RawBlockers, plan.EndBlockers, len(plan.Cycles))
	return 0
}

func loadPlan(path string) (*Plan, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var plan Plan
	if err := json.Unmarshal(raw, &plan); err != nil {
		return nil, err
	}
	return &plan, nil
}

func runCard(argv []string, deps MainDeps) int {
	flags, err := parseFlags(argv, map[string]bool{"plan": true, "part": true}, map[string][]string{
		"part": {"rowcards", "routing", "render", "checks"},
	})
	if err != nil {
		fmt.Fprintln(deps.Stderr, "flagged-blockers: "+err.Error())
		return 2
	}
	if flags["plan"] == "" || flags["part"] == "" {
		fmt.Fprintln(deps.Stderr, "flagged-blockers: the following arguments are required: --plan, --part")
		return 2
	}
	plan, err := loadPlan(flags["plan"])
	if err != nil {
		return 2
	}
	switch flags["part"] {
	case "rowcards":
		for _, card := range RowCards(plan) {
			raw, err := pyDumpsASCII(card)
			if err != nil {
				return 2
			}
			fmt.Fprintln(deps.Stdout, string(raw))
		}
	case "routing":
		raw, err := pyDumpsASCII(Route(plan))
		if err != nil {
			return 2
		}
		fmt.Fprintln(deps.Stdout, string(raw))
	case "checks":
		fmt.Fprintln(deps.Stdout, strings.Join(CheckLines(plan), "\n"))
	default:
		fmt.Fprintln(deps.Stdout, strings.Join(RenderLines(plan), "\n"))
	}
	return 0
}

// pyDumpsASCII matches Python's json.dumps default: sorted/insertion keys, ", " and ": "
// separators, and non-ASCII escaped as \uXXXX.
func pyDumpsASCII(value any) ([]byte, error) {
	raw, err := pkg.PyJSONDumps(value)
	if err != nil {
		return nil, err
	}
	var out strings.Builder
	for len(raw) > 0 {
		r, size := utf8.DecodeRune(raw)
		if r == utf8.RuneError && size == 1 {
			out.WriteByte(raw[0])
			raw = raw[1:]
			continue
		}
		raw = raw[size:]
		if r <= 127 {
			out.WriteRune(r)
			continue
		}
		if r <= 0xFFFF {
			fmt.Fprintf(&out, "\\u%04x", r)
			continue
		}
		value := r - 0x10000
		fmt.Fprintf(&out, "\\u%04x\\u%04x", 0xD800+(value>>10), 0xDC00+(value&0x3FF))
	}
	return []byte(out.String()), nil
}

func runConfirm(argv []string, deps MainDeps) int {
	flags, err := parseFlags(argv, map[string]bool{"plan": true, "answer": true}, nil)
	if err != nil {
		fmt.Fprintln(deps.Stderr, "flagged-blockers: "+err.Error())
		return 2
	}
	if flags["plan"] == "" || flags["answer"] == "" {
		fmt.Fprintln(deps.Stderr, "flagged-blockers: the following arguments are required: --plan, --answer")
		return 2
	}
	plan, err := loadPlan(flags["plan"])
	if err != nil {
		return 2
	}
	for _, row := range Confirm(plan, flags["answer"]) {
		fmt.Fprintf(deps.Stdout, "%s|%s|%s\n", row.Vault, row.Action, row.Name)
	}
	return 0
}

func runAct(argv []string, deps MainDeps) int {
	flags, err := parseFlags(argv, map[string]bool{"state-dir": true, "attention-ask": true}, nil)
	if err != nil {
		fmt.Fprintln(deps.Stderr, "flagged-blockers: "+err.Error())
		return 2
	}
	if flags["state-dir"] == "" || flags["attention-ask"] == "" {
		fmt.Fprintln(deps.Stderr, "flagged-blockers: the following arguments are required: --state-dir, --attention-ask")
		return 2
	}
	Act(flags["state-dir"], deps, nil, nil)
	return 0
}

// pollAttentionAskCard returns the attention-ask poll stdout for one item, in-process
// unless deps supplies a test seam.
func pollAttentionAskCard(ctx context.Context, deps MainDeps, itemID string) string {
	if deps.PollCard != nil {
		return deps.PollCard(ctx, itemID)
	}
	runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var stdout, stderr bytes.Buffer
	attentionaskpoll.Run(runCtx, attentionaskpoll.ConfigFromEnv(), []string{itemID}, &stdout, &stderr)
	return stdout.String()
}
