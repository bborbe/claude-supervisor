// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package fleetsessions is the task index: which vault task or goal a session
// stamped, and that page's own state.
//
// Ported from `scripts/fleet-sessions.py`'s `build_task_index()` and `human_age()`.
//
// ⚠️ `fleet-sessions.py` is a LOOKUP (session id → task title), never a roster:
// measured 2026-09-21 it returns 2352 rows, every stamped task ever, so treating it
// as a row set renders a board useless. Only the index and the age formatter are
// ported here; the roster's own render is not this package's job.
//
// ⚠️ One walk produces both outputs. Calling the two readers separately walked every
// vault twice for the same data — measured 6.47 s against 3.6 s for one pass.
//
// ⚠️ An UNREADABLE vault is not an empty one, and it must not be fatal. A launchd
// job holds no TCC grant for `~/Documents`, so the directory read raises on the
// first call — measured 2026-11-18, that killed every coverage sweep the
// exit-observer keeper ran. An unreadable vault costs the board its titles, not the
// sweep its life.
package fleetsessions

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/bulkdir"
)

// probeDirs is probed only for vaults absent from the vault-cli config (e.g. the
// assistant vaults). Both generations are listed so an unconfigured vault survives a
// rename.
var probeDirs = []string{"25 Tasks", "24 Tasks", "24 Goals", "23 Goals", "tasks"}

// stampRe matches a vault page's `claude_session_id` frontmatter stamp.
var stampRe = regexp.MustCompile(
	`claude_session_id:\s*["']?([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})`,
)

var (
	taskStatusRe = regexp.MustCompile(`(?m)^status:\s*["']?([A-Za-z_]+)`)
	taskPhaseRe  = regexp.MustCompile(`(?m)^phase:\s*["']?([A-Za-z_]+)`)
	taskDeferRe  = regexp.MustCompile(`(?m)^defer_date:\s*(.+)$`)
	// openBoxRe is the vault's own open-box convention: `- [ ]` unchecked,
	// `- [/]` in progress.
	openBoxRe = regexp.MustCompile(`(?m)^\s*-\s*\[[ /]\]`)
)

// headBytes is how far into a page the stamp is looked for. ~3 in 4 task files carry
// no stamp (measured 2026-12-07: ~18 k stamped of ~69 k), so reading every body in
// full paid for text the match never looks at.
const headBytes = 600

// vaultCLITimeout bounds the vault-cli config query.
const vaultCLITimeout = 10 * time.Second

// TaskMeta is the stamped page's own state, for a board's Unblocks column.
type TaskMeta struct {
	// Title is the page's filename without `.md`.
	Title string
	// Path is the page's absolute path.
	Path string
	// Status is the page's frontmatter status, or "" when it carries none.
	Status string
	// Phase is the page's frontmatter phase, or "" when it carries none.
	Phase string
	// OpenBoxes is how many `- [ ]` / `- [/]` boxes the page carries.
	OpenBoxes int
	// DeferDate is the raw frontmatter scalar, unparsed: the caller decides what
	// "due" means. Parsing here would put a second defer_date reader in the tree,
	// which is the defect `defer-date.py` exists to prevent.
	DeferDate string
}

// Index is one walk's two outputs.
type Index struct {
	// Titles is session id → every stamped page's title, in walk order.
	Titles map[string][]string
	// TitleDirs is lowered page title → the set of directories holding a stamped
	// page of that title. A title alone is not enough to prove a page is stamped:
	// a same-title page in another vault or task directory is a different page.
	TitleDirs map[string]map[string]bool
	// Meta is session id → the FIRST stamped page's state. First wins because the
	// directory order puts the task folders before the goals folders, so a session
	// that stamped both a task and a goal anchors on the task.
	Meta map[string]TaskMeta
}

// TitleStampedIn reports whether a page of this title is stamped in dir — the
// page's own directory. A stamped page with the same title in another directory
// or vault is a different page and must not hide an unstamped page here.
func (i Index) TitleStampedIn(title, dir string) bool {
	key := strings.ToLower(strings.TrimSpace(title))
	if key == "" || dir == "" {
		return false
	}
	dirs := i.TitleDirs[key]
	if len(dirs) == 0 {
		return false
	}
	clean := filepath.Clean(dir)
	for stampedDir := range dirs {
		if filepath.Clean(stampedDir) == clean {
			return true
		}
	}
	return false
}

// Config are the walk's inputs. A zero value reads the operator's own machine.
type Config struct {
	// ObsidianDir is the vault root; default OBSIDIAN_DIR, then
	// `~/vaults`.
	ObsidianDir string
	// VaultDirs overrides the vault-cli config read, for tests. It maps a vault's
	// resolved path to its [tasks dir, goals dir] subdirectories.
	VaultDirs map[string][]string
	// ReadVaultDirs overrides the vault-cli query itself, for tests.
	ReadVaultDirs func(ctx context.Context) map[string][]string
	// StampsCachePath overrides the TaskStamps fingerprint cache file; empty uses
	// DefaultStampsCachePath ("" from there disables the cache).
	StampsCachePath string
}

// BuildTaskIndex walks every vault once and returns the titles and meta indexes.
func BuildTaskIndex(ctx context.Context, cfg Config) Index {
	return buildTaskIndexFrom(listPageFiles(ctx, cfg))
}

// BuildTaskIndexChecked is BuildTaskIndex with a read-failure report: a non-empty
// reason means the page listing was incomplete or cut short, so a session missing
// from the index must be read as "could not tell", never as "has no task page".
func BuildTaskIndexChecked(ctx context.Context, cfg Config) (Index, string) {
	pages, ok := listPageFilesChecked(ctx, cfg)
	index, readsOK := buildTaskIndexChecked(pages)
	if !ok || ctx.Err() != nil {
		return index, "the task page listing could not be read completely"
	}
	if !readsOK {
		return index, "a task page could not be read"
	}
	return index, ""
}

// TaskStamp is one stamped page: the session id its `claude_session_id` frontmatter carries
// and the page's path.
type TaskStamp struct {
	SessionID string `json:"session_id"`
	Path      string `json:"path"`
}

// TaskStamps returns every stamped page's session id and path, in walk order — the port of
// `fleet-sessions.py`'s `_walk_task_stamps()` list shape, which preserves two pages claiming
// one session id where the Index's Meta collapses them.
//
// The stamp lives in the page's head, so a page is opened for its first headBytes
// only — never read in full and never parsed for state (the index's readStamped
// does both, and TaskStamps discards the state). The verdict is memoised in a
// (path, size, mtime) fingerprint cache so an unchanged page is not opened at all:
// measured 2026-12-21, 69,630 pages across 14 vaults cost 11.7–13.2 s CPU per
// invocation, of which 20,641 stamped pages paid a full read and four regexes.
func TaskStamps(ctx context.Context, cfg Config) []TaskStamp {
	pages := listPageFiles(ctx, cfg)
	cachePath := cfg.StampsCachePath
	if cachePath == "" {
		cachePath = DefaultStampsCachePath()
	}
	cached := loadStampCache(cachePath)
	out := make([]TaskStamp, 0, len(pages))
	next := make(map[string]stampCacheEntry, len(pages))
	changed := len(cached) != len(pages)
	for _, page := range pages {
		entry, ok := cached[page.path]
		if !ok || entry.Size != page.size || entry.ModTime != page.modTime.UnixNano() {
			sessionID, stamped := readStamp(page.path)
			entry = stampCacheEntry{
				Size:      page.size,
				ModTime:   page.modTime.UnixNano(),
				SessionID: sessionID,
				Stamped:   stamped,
			}
			changed = true
		}
		next[page.path] = entry
		if entry.Stamped {
			out = append(out, TaskStamp{SessionID: entry.SessionID, Path: page.path})
		}
	}
	if changed {
		saveStampCache(cachePath, next)
	}
	return out
}

// readStamp returns a page's claude_session_id stamp, reading only the page's head.
//
// The stamp sits in the frontmatter, inside the first headBytes — the same bound
// readStamped matches it in. The whole page is not read and the page state is not
// parsed: TaskStamps needs neither.
func readStamp(path string) (string, bool) {
	file, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer func() { _ = file.Close() }()
	head := make([]byte, headBytes)
	read, err := io.ReadFull(file, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return "", false
	}
	match := stampRe.FindSubmatch(head[:read])
	if match == nil {
		return "", false
	}
	return string(match[1]), true
}

// pageState is the parsed state of one stamped page. Its strings are copies of
// the read buffer, never substrings of it, so the page's full text can be freed.
type pageState struct {
	Status    string
	Phase     string
	OpenBoxes int
	DeferDate string
}

// buildTaskIndexFrom builds the index from an already-listed page set, so the
// cache can build from the very pages it fingerprinted.
func buildTaskIndexFrom(pages []pageFile) Index {
	index, _ := buildTaskIndexChecked(pages)
	return index
}

// buildTaskIndexChecked is buildTaskIndexFrom with a read-failure report: a page
// whose head could not be read is not "no stamp".
func buildTaskIndexChecked(pages []pageFile) (Index, bool) {
	index := Index{
		Titles:    map[string][]string{},
		TitleDirs: map[string]map[string]bool{},
		Meta:      map[string]TaskMeta{},
	}
	readsOK := true
	for _, file := range pages {
		sessionID, state, ok, readErr := readStamped(file.path)
		if readErr {
			readsOK = false
			continue
		}
		if !ok {
			continue
		}
		title := strings.TrimSuffix(file.name, ".md")
		index.Titles[sessionID] = append(index.Titles[sessionID], title)
		addTitleDir(index.TitleDirs, title, file.path)
		if _, seen := index.Meta[sessionID]; seen {
			continue
		}
		index.Meta[sessionID] = TaskMeta{
			Title:     title,
			Path:      file.path,
			Status:    state.Status,
			Phase:     state.Phase,
			OpenBoxes: state.OpenBoxes,
			DeferDate: state.DeferDate,
		}
	}
	return index, readsOK
}

// addTitleDir records the directory of one stamped page under its lowered title.
func addTitleDir(titleDirs map[string]map[string]bool, title, path string) {
	key := strings.ToLower(strings.TrimSpace(title))
	if key == "" {
		return
	}
	if titleDirs[key] == nil {
		titleDirs[key] = map[string]bool{}
	}
	titleDirs[key][filepath.Clean(filepath.Dir(path))] = true
}

// HumanAge formats a session's transcript age the way the roster does.
func HumanAge(seconds float64) string {
	switch {
	case seconds < 90:
		return strconv.Itoa(int(seconds)) + "s ago"
	case seconds < 5400:
		return strconv.Itoa(int(seconds/60)) + "m ago"
	case seconds < 172800:
		return strconv.Itoa(int(seconds/3600)) + "h ago"
	default:
		return strconv.Itoa(int(seconds/86400)) + "d ago"
	}
}

// pageFile is one candidate page the walk reads.
type pageFile struct {
	path    string
	name    string
	size    int64
	modTime time.Time
}

// listPageFiles lists every markdown page in every vault's tasks and goals
// directories, with its stat. It is the single enumeration shared by the stamp
// walk and the cache fingerprint, so the two can never disagree about which
// files the index is built from. It stops early when ctx is done.
//
// ⚠️ An unreadable vault is not an empty one, and it must not be fatal — see the
// package note.
func listPageFiles(ctx context.Context, cfg Config) []pageFile {
	files, _ := listPageFilesChecked(ctx, cfg)
	return files
}

// listPageFilesChecked is listPageFiles with a completeness report: ok is false
// when any directory could not be read or the walk was cut short. A caller that
// must not confuse "no page" with "could not read" — the answer-tier resolver —
// uses this so a partial index answers cannot-tell instead of fleet.
func listPageFilesChecked(ctx context.Context, cfg Config) ([]pageFile, bool) {
	root := obsidianDir(cfg.ObsidianDir)
	if isDir, known := dirPresence(root); !isDir || !known {
		return nil, false
	}
	vaults, err := os.ReadDir(root)
	if err != nil {
		return nil, false
	}
	dirs, dirsOK := readVaultDirsChecked(ctx, cfg)
	out := make([]pageFile, 0, 64)
	complete := dirsOK
	for _, vault := range vaults {
		if ctx.Err() != nil {
			return out, false
		}
		vaultPath := filepath.Join(root, vault.Name())
		isVaultDir, vaultKnown := dirPresence(vaultPath)
		if !vaultKnown {
			// A vault whose stat failed for a reason other than "not found" is
			// unreadable, not absent: its task directories cannot be skipped as empty.
			complete = false
			continue
		}
		if !isVaultDir {
			continue
		}
		subs, ok := dirs[realPath(vaultPath)]
		if !ok || len(subs) == 0 {
			subs = probeDirs
		}
		for _, sub := range subs {
			if ctx.Err() != nil {
				return out, false
			}
			dir := filepath.Join(vaultPath, sub)
			isTaskDir, dirKnown := dirPresence(dir)
			if !dirKnown {
				complete = false
				continue
			}
			if !isTaskDir {
				continue
			}
			files, dirOK := listPageDirChecked(ctx, dir)
			if !dirOK {
				complete = false
			}
			out = append(out, files...)
		}
	}
	return out, complete
}

// dirPresence reports whether path is a directory and whether the stat can be
// trusted: (true, true) a directory, (false, true) a known absence (not found,
// or a non-directory), (false, false) a stat that failed for another reason —
// an unreadable path that must make the listing incomplete, never read as
// "no task directory".
func dirPresence(path string) (isDir bool, known bool) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, true
		}
		return false, false
	}
	return info.IsDir(), true
}

// listPageDir lists the markdown page files directly in dir, with their size
// and modification time. A directory named like a page is skipped, and a
// symlinked page is resolved with os.Stat so a changed target moves the
// fingerprint.
func listPageDir(ctx context.Context, dir string) []pageFile {
	files, _ := listPageDirChecked(ctx, dir)
	return files
}

// listPageDirChecked is listPageDir with a completeness report: ok is false when
// the directory could not be listed, a symlinked page could not be stat'ed for a
// reason other than "not found", or the walk was cut short.
func listPageDirChecked(ctx context.Context, dir string) ([]pageFile, bool) {
	entries, err := bulkdir.ScanDirChecked(ctx, dir)
	if err != nil {
		return nil, false
	}
	files := make([]pageFile, 0, len(entries))
	complete := true
	for _, entry := range entries {
		if ctx.Err() != nil {
			return files, false
		}
		if entry.IsDir || filepath.Ext(entry.Name) != ".md" {
			continue
		}
		path := filepath.Join(dir, entry.Name)
		size, modTime := entry.Size, entry.ModTime
		// The bulk scan reports a regular file's own size and mtime; for any
		// other type (a symlinked page) os.Stat follows the link to the file
		// readStamped opens, so a changed target moves the fingerprint.
		if !entry.IsRegular || !entry.SizeKnown {
			info, err := os.Stat(path)
			if err != nil {
				if !errors.Is(err, os.ErrNotExist) {
					complete = false
				}
				continue
			}
			if info.IsDir() {
				continue
			}
			size, modTime = info.Size(), info.ModTime()
		}
		files = append(files, pageFile{
			path:    path,
			name:    entry.Name,
			size:    size,
			modTime: modTime,
		})
	}
	// Sorted so a walk is reproducible; the Python's glob order was the
	// directory's own, which is stable enough on APFS but not contractual.
	sort.Slice(files, func(i, j int) bool { return files[i].name < files[j].name })
	return files, complete
}

// readStamped returns a page's stamp, its parsed state, and whether it is stamped.
//
// Head first, whole file only when stamped. The regexes run over bytes and every
// retained capture is copied with string([]byte), so no TaskMeta field pins the
// page's full text in the heap.
func readStamped(path string) (sessionID string, state pageState, ok bool, readErr bool) {
	file, err := os.Open(path)
	if err != nil {
		return "", pageState{}, false, true
	}
	defer func() { _ = file.Close() }()
	head := make([]byte, headBytes)
	read, err := io.ReadFull(file, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return "", pageState{}, false, true
	}
	head = head[:read]
	match := stampRe.FindSubmatch(head)
	if match == nil {
		return "", pageState{}, false, false
	}
	rest, err := io.ReadAll(file)
	if err != nil {
		return "", pageState{}, false, true
	}
	buf := make([]byte, 0, read+len(rest))
	buf = append(buf, head...)
	buf = append(buf, rest...)
	return string(match[1]), parsePageState(buf), true, false
}

// parsePageState scans one stamped page's bytes for its frontmatter state and
// open boxes. Every returned string is copied out of buf.
func parsePageState(buf []byte) pageState {
	return pageState{
		Status:    firstBytesSubmatch(taskStatusRe, buf),
		Phase:     firstBytesSubmatch(taskPhaseRe, buf),
		OpenBoxes: len(openBoxRe.FindAllIndex(buf, -1)),
		DeferDate: unquote(firstBytesSubmatch(taskDeferRe, buf)),
	}
}

// readVaultDirs returns vault path → its [tasks dir, goals dir] subdirectories, read
// from vault-api.
//
// The configured set is the single source of truth for where each vault keeps its
// tasks and goals, so a vault folder rename needs no edit here. Vaults missing from
// the config fall back to probeDirs. Any failure returns an empty map so the caller
// degrades to probing rather than losing the work map entirely.
//
// It reads vault-api in process — never a `vault-cli config list` subprocess: this
// runs inside the daemon, which starts no vault-cli process.
func readVaultDirs(ctx context.Context, cfg Config) map[string][]string {
	dirs, _ := readVaultDirsChecked(ctx, cfg)
	return dirs
}

// readVaultDirsChecked is readVaultDirs with a completeness report: ok is false
// when the vault-api list failed, so a caller that must not confuse "no page"
// with "could not read" cannot trust the probe-dirs fallback as the whole set.
func readVaultDirsChecked(ctx context.Context, cfg Config) (map[string][]string, bool) {
	if cfg.ReadVaultDirs != nil {
		return cfg.ReadVaultDirs(ctx), true
	}
	if cfg.VaultDirs != nil {
		return cfg.VaultDirs, true
	}
	timeoutCtx, cancel := context.WithTimeout(ctx, vaultCLITimeout)
	defer cancel()
	vaults, err := pkg.NewVaultAPILister(
		pkg.VaultAPIClientFromEnv(pkg.DefaultVaultAPIURL),
	).List(timeoutCtx)
	if err != nil {
		return map[string][]string{}, false
	}
	dirs := make(map[string][]string, len(vaults))
	for _, vault := range vaults {
		path := expandHome(vault.Path)
		subs := make([]string, 0, 2)
		if vault.TasksDir != "" {
			subs = append(subs, vault.TasksDir)
		}
		if vault.GoalsDir != "" {
			subs = append(subs, vault.GoalsDir)
		}
		if path == "" || len(subs) == 0 {
			continue
		}
		dirs[realPath(path)] = subs
	}
	return dirs, true
}

// obsidianDir resolves the vault root.
func obsidianDir(override string) string {
	if override != "" {
		return override
	}
	if env := os.Getenv("OBSIDIAN_DIR"); env != "" {
		return expandHome(env)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "~/vaults"
	}
	return filepath.Join(home, "vaults")
}

// realPath resolves a path's symlinks, falling back to the path itself.
func realPath(path string) string {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return path
	}
	return resolved
}

// firstBytesSubmatch returns a copy of the first capture group of the first
// match, or "". The copy is load-bearing: a regexp submatch is a slice into the
// input, so returning it directly would keep the whole page buffer alive.
func firstBytesSubmatch(pattern *regexp.Regexp, buf []byte) string {
	match := pattern.FindSubmatch(buf)
	if len(match) < 2 {
		return ""
	}
	return string(match[1])
}

// unquote strips a frontmatter scalar's surrounding quotes, then trims.
func unquote(value string) string {
	return strings.TrimSpace(strings.Trim(strings.TrimSpace(value), `"'`))
}

// expandHome replaces a leading ~ with the user's home directory.
func expandHome(path string) string {
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

// isDir reports whether path is an existing directory.
func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
