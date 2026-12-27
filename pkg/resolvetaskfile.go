// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// This is a port of claude-supervisor's `scripts/resolve-task-file.py` — the rule that
// turns a session's registry name into the one vault page it names. Asserted against
// fixtures captured from the Python at 77a383fe
// (testdata/leafport/resolve_task_file.json).

// truncationMinPrefix is declared in topic_keepalive.go — the same floor, one
// definition. The prefix tier here reads it rather than restating it.

var (
	// leadingDecoration strips the `⚙ ` marker a registry name carries and a title does
	// not. It is a session-label rule, never a filename rule.
	leadingDecoration = regexp.MustCompile(`^[^\p{L}\p{N}_(]+`)
	whitespaceRun     = regexp.MustCompile(`\s+`)
)

// resolveReadDir, resolveWalkDir and resolveStat are the filesystem readers the
// resolver uses. Package variables so a spec can count how often each folder is listed
// and how many file checks a call makes.
var (
	resolveReadDir = os.ReadDir
	resolveWalkDir = filepath.WalkDir
	resolveStat    = os.Stat
)

// VaultRef is one configured vault and the folders the resolver reads.
type VaultRef struct {
	Path     string
	TasksDir string
	GoalsDir string
}

func dir(v VaultRef, key string) string {
	if key == "tasks_dir" {
		return v.TasksDir
	}
	return v.GoalsDir
}

// NormalizeSessionName is a casefolded, decoration-stripped session label.
func NormalizeSessionName(name string) string {
	text := strings.TrimSpace(norm.NFKC.String(name))
	text = leadingDecoration.ReplaceAllString(text, "")
	return foldString(strings.TrimSpace(whitespaceRun.ReplaceAllString(text, " ")))
}

// NormalizeBasename is a casefolded, whitespace-collapsed filename key WITHOUT the
// decoration strip — applying that to an on-disk basename would fold `- Notes.md` and
// `Notes.md` into one key and turn a unique resolution into a false ambiguity.
func NormalizeBasename(text string) string {
	normalized := strings.TrimSpace(norm.NFKC.String(text))
	return foldString(whitespaceRun.ReplaceAllString(normalized, " "))
}

// Matches reports whether a directory entry's basename names this stem.
//
// Exact by default. The prefix tier is reached only when the exact tier found nothing,
// is length-gated, and still requires a `.md` entry — otherwise it would match an
// attachment or a sibling that merely starts with the stem.
func Matches(basename, stem string, prefix bool) bool {
	if !prefix {
		return basename == stem
	}
	bare := strings.TrimSuffix(stem, ".md")
	return len([]rune(bare)) >= truncationMinPrefix &&
		strings.HasSuffix(basename, ".md") &&
		strings.HasPrefix(basename, bare)
}

// ResolveIndex resolves names against the configured vault folders, listing each task
// and goal folder at most once for the life of the index.
//
// `resolve-task-file --stdin` resolves a whole batch of names in one call. Listing a
// 42k-entry tasks folder — and checking every page in it — once per name and per tier
// is the cost this index removes; the rules (exact before prefix, tasks before goals,
// live over archive) are the ones `Resolve` always applied.
type ResolveIndex struct {
	vaults  []VaultRef
	top     map[resolveFolderKey]*resolveFolderIndex
	archive map[resolveFolderKey]*resolveFolderIndex
}

type resolveFolderKey struct {
	vault int
	key   string
}

// resolveFolderIndex is one folder's entries in listing order, plus an exact-tier
// lookup from normalized basename to the entries carrying it.
type resolveFolderIndex struct {
	entries []resolveEntry
	exact   map[string][]int
}

type resolveEntry struct {
	norm string
	path string
}

// NewResolveIndex returns an index over vaults that lists each folder on first use and
// reuses the listing for every later name.
func NewResolveIndex(vaults []VaultRef) *ResolveIndex {
	return &ResolveIndex{
		vaults:  vaults,
		top:     make(map[resolveFolderKey]*resolveFolderIndex),
		archive: make(map[resolveFolderKey]*resolveFolderIndex),
	}
}

// Hits returns every regular file `<stem>` under `<vault>/<key>`, across all vaults.
//
// A missing folder is skipped, and an absolute or `..`-bearing folder is refused rather
// than honoured: it would probe a directory the vault does not own.
//
// For the tasks folder every vault's live top folder is searched first and the archive
// folders (`<tasks>/archive/`) only when no vault's top folder holds a match, so a live
// page in one vault wins over an archived copy in another and the returned path is the
// page a caller writes to.
func Hits(vaults []VaultRef, key, stem string, prefix bool) []string {
	return NewResolveIndex(vaults).hits(key, stem, prefix)
}

// hits is Hits against the index's cached folder listings.
func (idx *ResolveIndex) hits(key, stem string, prefix bool) []string {
	var live []string
	for i, vault := range idx.vaults {
		full, ok := resolveFolderPath(vault, key)
		if !ok {
			continue
		}
		live = append(live, idx.topFolder(i, key, full).hits(stem, prefix)...)
	}
	if len(live) > 0 || key != "tasks_dir" {
		return live
	}
	var archived []string
	for i, vault := range idx.vaults {
		full, ok := resolveFolderPath(vault, key)
		if !ok {
			continue
		}
		archived = append(archived, idx.archiveFolder(i, key, full).hits(stem, prefix)...)
	}
	return archived
}

func resolveFolderPath(vault VaultRef, key string) (string, bool) {
	folder := dir(vault, key)
	if folder == "" || filepath.IsAbs(folder) || strings.Contains(folder, "..") {
		return "", false
	}
	return filepath.Join(vault.Path, folder), true
}

func (idx *ResolveIndex) topFolder(vault int, key, full string) *resolveFolderIndex {
	ck := resolveFolderKey{vault: vault, key: key}
	if folder, ok := idx.top[ck]; ok {
		return folder
	}
	folder := newTopFolderIndex(full)
	idx.top[ck] = folder
	return folder
}

func (idx *ResolveIndex) archiveFolder(vault int, key, full string) *resolveFolderIndex {
	ck := resolveFolderKey{vault: vault, key: key}
	if folder, ok := idx.archive[ck]; ok {
		return folder
	}
	folder := newArchiveFolderIndex(full)
	idx.archive[ck] = folder
	return folder
}

// newTopFolderIndex lists one top folder once, in os.ReadDir order, and normalizes
// each basename once.
func newTopFolderIndex(full string) *resolveFolderIndex {
	index := &resolveFolderIndex{exact: make(map[string][]int)}
	entries, err := resolveReadDir(full)
	if err != nil {
		return index
	}
	for _, entry := range entries {
		index.add(NormalizeBasename(entry.Name()), filepath.Join(full, entry.Name()))
	}
	return index
}

// newArchiveFolderIndex lists `<tasks>/archive/` once, in the same order TaskPageEntries
// returns its archived entries.
func newArchiveFolderIndex(full string) *resolveFolderIndex {
	index := &resolveFolderIndex{exact: make(map[string][]int)}
	for _, entry := range archivePageEntries(full) {
		index.add(NormalizeBasename(entry.Base), filepath.Join(full, filepath.FromSlash(entry.RelPath)))
	}
	return index
}

func (f *resolveFolderIndex) add(norm, path string) {
	f.exact[norm] = append(f.exact[norm], len(f.entries))
	f.entries = append(f.entries, resolveEntry{norm: norm, path: path})
}

// hits returns the entries naming stem. Exact lookups go through the map; the prefix
// tier scans in listing order, as topFolderHits/archiveFolderHits always did.
func (f *resolveFolderIndex) hits(stem string, prefix bool) []string {
	if f == nil {
		return nil
	}
	var candidates []resolveEntry
	if prefix {
		for _, entry := range f.entries {
			if Matches(entry.norm, stem, true) {
				candidates = append(candidates, entry)
			}
		}
	} else {
		for _, i := range f.exact[stem] {
			candidates = append(candidates, f.entries[i])
		}
	}
	var found []string
	for _, entry := range candidates {
		// os.Stat, not entry.Info(): DirEntry.Info is lstat-based, so a symlink
		// reads as a non-directory regular entry. Python's os.path.isfile follows
		// the link, so a symlinked page resolves there and would not here.
		if !isRegularFile(entry.path) {
			continue
		}
		found = append(found, entry.path)
	}
	return found
}

// Resolve returns the page a name names, plus the candidates when it is ambiguous.
//
// A task beats a same-named goal, in any vault. Certainty beats guess across folders as
// well as within one: the prefix tiers run only after both exact tiers found nothing.
func Resolve(name string, vaults []VaultRef) (string, []string) {
	return NewResolveIndex(vaults).Resolve(name)
}

// Resolve is Resolve against the index's cached folder listings.
func (idx *ResolveIndex) Resolve(name string) (string, []string) {
	stem := NormalizeSessionName(name)
	stem = strings.TrimSuffix(stem, ".md") + ".md"

	tasks := idx.hits("tasks_dir", stem, false)
	if len(tasks) == 1 {
		return tasks[0], nil
	}
	goals := idx.hits("goals_dir", stem, false)
	if len(tasks) > 0 {
		// An ambiguous tasks tier never consults goals_dir, so only its own candidates
		// may be announced.
		return "", tasks
	}
	if len(goals) == 1 {
		return goals[0], nil
	}
	if len(goals) > 0 {
		return "", goals
	}
	return idx.resolveByPrefix(stem)
}

// resolveByPrefix is the truncation tier, reached only when both exact tiers found
// nothing. Tasks stay ahead of goals: a prefix guess must never displace an exact match
// in the other folder.
func (idx *ResolveIndex) resolveByPrefix(stem string) (string, []string) {
	tasks := idx.hits("tasks_dir", stem, true)
	if len(tasks) == 1 {
		return tasks[0], nil
	}
	if len(tasks) > 0 {
		return "", tasks
	}
	goals := idx.hits("goals_dir", stem, true)
	if len(goals) == 1 {
		return goals[0], nil
	}
	return "", goals
}

// foldString casefolds a name. `cases.Fold()` returns a stateful Caser that x/text
// documents as unsafe for concurrent use, so one is built per call rather than shared.
func foldString(text string) string {
	return cases.Fold().String(text)
}
