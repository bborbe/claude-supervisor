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
	// Meta is session id → the FIRST stamped page's state. First wins because the
	// directory order puts the task folders before the goals folders, so a session
	// that stamped both a task and a goal anchors on the task.
	Meta map[string]TaskMeta
}

// Config are the walk's inputs. A zero value reads the operator's own machine.
type Config struct {
	// ObsidianDir is the vault root; default OBSIDIAN_DIR, then
	// `~/Documents/Obsidian`.
	ObsidianDir string
	// VaultDirs overrides the vault-cli config read, for tests. It maps a vault's
	// resolved path to its [tasks dir, goals dir] subdirectories.
	VaultDirs map[string][]string
	// ReadVaultDirs overrides the vault-cli query itself, for tests.
	ReadVaultDirs func(ctx context.Context) map[string][]string
}

// BuildTaskIndex walks every vault once and returns the titles and meta indexes.
func BuildTaskIndex(ctx context.Context, cfg Config) Index {
	index := Index{Titles: map[string][]string{}, Meta: map[string]TaskMeta{}}
	for _, stamp := range walkTaskStamps(ctx, cfg) {
		index.Titles[stamp.SessionID] = append(index.Titles[stamp.SessionID], stamp.Title)
		if _, seen := index.Meta[stamp.SessionID]; seen {
			continue
		}
		index.Meta[stamp.SessionID] = TaskMeta{
			Title:     stamp.Title,
			Path:      stamp.Path,
			Status:    firstSubmatch(taskStatusRe, stamp.Text),
			Phase:     firstSubmatch(taskPhaseRe, stamp.Text),
			OpenBoxes: len(openBoxRe.FindAllStringIndex(stamp.Text, -1)),
			DeferDate: unquote(firstSubmatch(taskDeferRe, stamp.Text)),
		}
	}
	return index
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

// stamp is one page carrying a session stamp.
type stamp struct {
	SessionID string
	Title     string
	Path      string
	Text      string
}

// pageFile is one candidate page the walk reads.
type pageFile struct {
	path    string
	name    string
	size    int64
	modTime time.Time
}

// walkPageFiles lists every markdown page in every vault's tasks and goals
// directories and calls fn for each with its stat. It is the single enumeration
// shared by the stamp walk and the cache fingerprint, so the two can never
// disagree about which files the index is built from.
//
// ⚠️ An unreadable vault is not an empty one, and it must not be fatal — see the
// package note.
func walkPageFiles(ctx context.Context, cfg Config, fn func(pageFile)) {
	root := obsidianDir(cfg.ObsidianDir)
	if !isDir(root) {
		return
	}
	vaults, err := os.ReadDir(root)
	if err != nil {
		return
	}
	known := readVaultDirs(ctx, cfg)
	for _, vault := range vaults {
		vaultPath := filepath.Join(root, vault.Name())
		if !isDir(vaultPath) {
			continue
		}
		subs, ok := known[realPath(vaultPath)]
		if !ok || len(subs) == 0 {
			subs = probeDirs
		}
		for _, sub := range subs {
			dir := filepath.Join(vaultPath, sub)
			if !isDir(dir) {
				continue
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				continue
			}
			files := make([]pageFile, 0, len(entries))
			for _, entry := range entries {
				if entry.IsDir() || filepath.Ext(entry.Name()) != ".md" {
					continue
				}
				info, err := entry.Info()
				if err != nil {
					continue
				}
				files = append(files, pageFile{
					path:    filepath.Join(dir, entry.Name()),
					name:    entry.Name(),
					size:    info.Size(),
					modTime: info.ModTime(),
				})
			}
			// Sorted so a walk is reproducible; the Python's glob order was the
			// directory's own, which is stable enough on APFS but not contractual.
			sort.Slice(files, func(i, j int) bool { return files[i].name < files[j].name })
			for _, file := range files {
				fn(file)
			}
		}
	}
}

// walkTaskStamps yields every (session id, page, text) a vault task or goal file
// stamps.
func walkTaskStamps(ctx context.Context, cfg Config) []stamp {
	out := make([]stamp, 0, 64)
	walkPageFiles(ctx, cfg, func(file pageFile) {
		sessionID, text, ok := readStamped(file.path)
		if !ok {
			return
		}
		out = append(out, stamp{
			SessionID: sessionID,
			Title:     strings.TrimSuffix(file.name, ".md"),
			Path:      file.path,
			Text:      text,
		})
	})
	return out
}

// readStamped returns a page's stamp, its full text, and whether it is stamped.
//
// Head first, whole file only when stamped.
func readStamped(path string) (sessionID, text string, ok bool) {
	file, err := os.Open(path)
	if err != nil {
		return "", "", false
	}
	defer func() { _ = file.Close() }()
	head := make([]byte, headBytes)
	read, err := io.ReadFull(file, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return "", "", false
	}
	head = head[:read]
	match := stampRe.FindSubmatch(head)
	if match == nil {
		return "", "", false
	}
	rest, err := io.ReadAll(file)
	if err != nil {
		return "", "", false
	}
	return string(match[1]), string(head) + string(rest), true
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
	if cfg.ReadVaultDirs != nil {
		return cfg.ReadVaultDirs(ctx)
	}
	if cfg.VaultDirs != nil {
		return cfg.VaultDirs
	}
	timeoutCtx, cancel := context.WithTimeout(ctx, vaultCLITimeout)
	defer cancel()
	vaults, err := pkg.NewVaultAPILister(
		pkg.VaultAPIClientFromEnv(pkg.DefaultVaultAPIURL),
	).List(timeoutCtx)
	if err != nil {
		return map[string][]string{}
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
	return dirs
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
		return "~/Documents/Obsidian"
	}
	return filepath.Join(home, "Documents", "Obsidian")
}

// realPath resolves a path's symlinks, falling back to the path itself.
func realPath(path string) string {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return path
	}
	return resolved
}

// firstSubmatch returns the first capture group of the first match, or "".
func firstSubmatch(pattern *regexp.Regexp, text string) string {
	match := pattern.FindStringSubmatch(text)
	if len(match) < 2 {
		return ""
	}
	return match[1]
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
