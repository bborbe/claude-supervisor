// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"
)

// RegistryEntry is one live entry of Claude Code's session registry.
//
// The registry is keyed by pid and its file is DELETED when the session exits,
// which is the property that makes absence meaningful here: a pid-keyed file
// that is gone is a session that is gone. A file left behind by a crashed
// session would read as live forever, so every entry is confirmed against its
// pid rather than trusted on the JSON alone.
type RegistryEntry struct {
	PID       int
	SessionID string
	Status    string
	Cwd       string
	// Name is the tab title the session registered under.
	//
	// It is the only join from a spawned tab back to its session id: a tab worker
	// is a separate process and never reports its id to us, so the title we set is
	// what identifies it.
	Name string
	// Entrypoint is the CLI entrypoint the session registered under — "cli" for
	// an interactive tab, "sdk-cli" for a headless session, empty when the entry
	// is older than the field.
	Entrypoint string
	// Kind is the registry's session kind — "interactive" for a tab, "bg" for a
	// session moved to the background, empty when the entry is older than the
	// field.
	//
	// It is what separates a backgrounded session from an interactive tab: both
	// register under entrypoint "cli", but the heartbeat poster must keep stamping
	// a bg session (the heartbeat row is its only liveness channel — the holder
	// scan cannot see the bg-spare process), while it skips an interactive tab the
	// tab record writer owns. See heartbeatPoster.round.
	Kind string
	// JobID is the short id of a session that runs as a background job.
	JobID string
	// ParkedJobID names the background job this interactive session shows in its
	// terminal instead of itself.
	ParkedJobID string
}

// SessionRegistry reads Claude Code's own session registry.
type SessionRegistry interface {
	// Status returns the raw registry status for a session — idle, busy, waiting
	// or shell — or nil when the registry does not list it.
	//
	// nil is deliberately distinct from any status value and from "not waiting":
	// an unlisted session is a different fact, and reporting it as a status would
	// be a guess wearing a measurement's clothes.
	Status(ctx context.Context, sessionID string) (*string, error)
	// Cwd returns the working directory recorded for a session, or nil when the
	// registry does not list it.
	Cwd(ctx context.Context, sessionID string) (*string, error)
	// Live returns every registry entry whose pid is still alive.
	//
	// An unreadable directory is an error, never an empty slice: the caller
	// distinguishes "nothing is live" from "the probe could not run".
	Live(ctx context.Context) ([]RegistryEntry, error)
	// Entries returns every parseable entry, live or not — the BULK form of
	// Status and Cwd.
	//
	// It exists because each of those re-reads and re-parses the whole registry
	// directory, so a roster sweep that asked them per row paid O(rows x files)
	// file reads for one list call. Measured 2026-11-17: 126 registry files over
	// 62 live sessions put 13.1 s of a 20.0 s sweep into those repeated reads.
	// One snapshot answers every row.
	//
	// Unreadable is an error, never an empty slice, for the same reason Live's is.
	Entries(ctx context.Context) ([]RegistryEntry, error)
	// Named returns the session ids registered under a tab title.
	//
	// Deliberately NOT pid-checked, unlike Live. Tab naming asks "is this title
	// taken", and a stale file for a dead session still holds the title a live
	// session would collide with; filtering by pid here would hand out a name that
	// is already on disk. Liveness is a different question, asked by Live.
	Named(ctx context.Context, name string) ([]string, error)
	// NamesForSession returns the names a session id is registered under — the
	// INVERSE of Named, and the join a caller needs when it holds an id while the
	// channel it wants takes a name (the peer channel `SendMessage` takes).
	//
	// PID-CHECKED, and the direction is what decides that. A name handed to
	// `SendMessage` must be one a live session answers to: a stale entry left by a
	// crashed session yields an address that fails at the caller, which is the
	// unperformable-remedy defect this join exists to remove. Named reads the other
	// way round, where presence is the safe answer.
	//
	// A LIST rather than one name, because the ambiguity must stay visible: two
	// live entries can carry different names for one id, and picking either would
	// deliver into the wrong conversation. An empty slice means "read, and this id
	// is registered under nothing" — a worker that cannot be addressed — while an
	// error is "the registry could not be read", which is retryable and must not
	// be reported as the worker being gone.
	NamesForSession(ctx context.Context, sessionID string) ([]string, error)
}

// RegistryLocator is the optional half of a session registry that can report
// the registry file backing a session.
//
// It is a separate interface rather than a SessionRegistry method so a test
// fake that only needs the read methods is not forced to implement it. The
// activity route type-asserts it and reports an empty location when absent.
type RegistryLocator interface {
	// Location returns the registry file backing a session, or "" when the
	// registry does not list it.
	Location(ctx context.Context, sessionID string) (string, error)
}

// RegistryResolver is the optional half of a session registry that resolves a
// session's cwd and registry file from one lookup.
//
// It exists so the activity route reads the registry once per request rather
// than once per field: Cwd and Location each re-list it, which is two full
// parses for a single GET.
type RegistryResolver interface {
	// Resolve returns the registry's working directory and file for a session.
	// cwd is nil and location "" when the registry does not list the session.
	Resolve(ctx context.Context, sessionID string) (*string, string, error)
}

// RegistryResolution is one session's resolved registry cwd and file.
type RegistryResolution struct {
	// Cwd is the registry's working directory, nil when the registry does not list
	// the session.
	Cwd *string
	// Location is the registry file backing the session, "" when unlisted.
	Location string
}

// RegistryBatchResolver is the optional half of a session registry that resolves
// many sessions from ONE listing.
//
// It exists so a batched activity read does not pay one registry rebuild per id:
// Resolve re-lists whenever the registry directory mtime moved, which under a
// live fleet is almost every call.
type RegistryBatchResolver interface {
	// ResolveMany returns one resolution per listed session id, first-listed
	// wins, from one listing. An id the registry does not list is absent from the
	// map.
	ResolveMany(
		ctx context.Context,
		sessionIDs []string,
	) (map[string]RegistryResolution, error)
}

// NewSessionRegistry creates a SessionRegistry over dir.
//
// dir defaults to ~/.claude/sessions when empty.
func NewSessionRegistry(dir string) SessionRegistry {
	return &sessionRegistry{dir: dir, reader: osDirReader{}}
}

// NewSessionRegistryWithReader creates a SessionRegistry over dir reading
// through reader, so a test can observe every filesystem access the registry
// makes.
func NewSessionRegistryWithReader(dir string, reader DirReader) SessionRegistry {
	return &sessionRegistry{dir: dir, reader: reader}
}

// DirReader is the filesystem surface the registry needs, kept behind an
// interface so a test can count how often the registry directory is read.
type DirReader interface {
	ReadDir(name string) ([]os.DirEntry, error)
	ReadFile(name string) ([]byte, error)
	Stat(name string) (os.FileInfo, error)
}

type osDirReader struct{}

// ReadDir lists a directory.
func (osDirReader) ReadDir(name string) ([]os.DirEntry, error) { return os.ReadDir(name) }

// ReadFile reads a file.
func (osDirReader) ReadFile(name string) ([]byte, error) { return os.ReadFile(name) }

// Stat reports a file's identity.
func (osDirReader) Stat(name string) (os.FileInfo, error) { return os.Stat(name) }

// registryStamp is what makes one parse of a registry file reusable.
//
// A same-length in-place rewrite completing inside one mtime tick is the single
// case this cannot see; that is the documented accepted limit, and the
// alternative — re-reading every file on every call — is the cost this cache
// exists to remove.
type registryStamp struct {
	modTime time.Time
	size    int64
}

// sameAs reports whether info carries the stamp.
func (s registryStamp) sameAs(info os.FileInfo) bool {
	return info != nil && s.size == info.Size() && s.modTime.Equal(info.ModTime())
}

type cachedRegistryFile struct {
	stamp registryStamp
	entry registryFile
}

// registryCache is the last successful parse of every registry file, plus the
// session index that makes a single lookup cost one stat rather than a listing.
type registryCache struct {
	dirMod  time.Time
	dirSize int64
	files   map[string]cachedRegistryFile
	byID    map[string]string

	// listing is the last built result, served for registryListingTTL so the
	// sessions-list route stops paying a ReadDir plus one Info per file on every
	// poll. Content changes inside an existing file do not move the directory
	// mtime, so this is a time bound rather than a stamp: staleness is capped at
	// registryListingTTL and no longer.
	listing   []registryFile
	listingAt time.Time
}

// registryListingTTL bounds how stale a served listing may be.
const registryListingTTL = time.Second

type sessionRegistry struct {
	dir    string
	reader DirReader

	// now is the clock the listing TTL reads; nil means time.Now.
	now func() time.Time

	// mu guards cache: one registry is shared by every concurrent HTTP request.
	mu    sync.Mutex
	cache *registryCache
}

// nowTime reports the clock the listing TTL uses.
func (r *sessionRegistry) nowTime() time.Time {
	if r.now != nil {
		return r.now()
	}
	return time.Now()
}

func (r *sessionRegistry) files() DirReader {
	if r.reader != nil {
		return r.reader
	}
	return osDirReader{}
}

// ensureCache must be called with mu held.
func (r *sessionRegistry) ensureCache() *registryCache {
	if r.cache == nil {
		r.cache = &registryCache{
			files: make(map[string]cachedRegistryFile),
			byID:  make(map[string]string),
		}
	}
	return r.cache
}

// registryFile is the on-disk shape, narrowed to the fields this package reads.
type registryFile struct {
	PID         int    `json:"pid"`
	SessionID   string `json:"sessionId"`
	Status      string `json:"status"`
	Cwd         string `json:"cwd"`
	Name        string `json:"name"`
	Entrypoint  string `json:"entrypoint"`
	Kind        string `json:"kind"`
	JobID       string `json:"jobId"`
	ParkedJobID string `json:"parkedJobId"`
	// path is the file the entry was read from, recorded so Location can report
	// the real registry file rather than deriving a name the registry never used.
	path string
}

func (r *sessionRegistry) directory(ctx context.Context) (string, error) {
	if r.dir != "" {
		return r.dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", errors.Wrapf(ctx, err, "resolve home dir failed")
	}
	return filepath.Join(home, ".claude", "sessions"), nil
}

// entries reads every parseable entry, live or not.
//
// A listing built within registryListingTTL is served as-is, so a poller pays a
// ReadDir plus one Info per file at most once per second rather than once per
// request. The returned slice is shared and must be treated as read-only.
func (r *sessionRegistry) entries(ctx context.Context) ([]registryFile, error) {
	r.mu.Lock()
	cache := r.ensureCache()
	if cache.listing != nil && r.nowTime().Sub(cache.listingAt) < registryListingTTL {
		listing := cache.listing
		r.mu.Unlock()
		return listing, nil
	}
	r.mu.Unlock()
	return r.rebuild(ctx)
}

// rebuild reads every parseable entry, live or not.
//
// A foreign or half-written file is skipped rather than raised: it is not ours
// to fail on, and one bad file must not take every other session's liveness
// down with it.
//
// A file whose (mtime, size) is unchanged is not re-decoded. Only a successful
// parse is cached — a transient read error must never become a cached absence.
func (r *sessionRegistry) rebuild(ctx context.Context) ([]registryFile, error) {
	dir, err := r.directory(ctx)
	if err != nil {
		return nil, err
	}
	files := r.files()
	// Stamp the directory BEFORE listing it. A create or delete landing between
	// the two would otherwise record a stamp newer than the listing it
	// describes, and syncListing would then read "unchanged" and pin the stale
	// listing until the next change.
	dirInfo, dirStatErr := files.Stat(dir)
	names, err := files.ReadDir(dir)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "read registry dir %q failed", dir)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	cache := r.ensureCache()
	if dirStatErr == nil {
		cache.dirMod = dirInfo.ModTime()
		cache.dirSize = dirInfo.Size()
	}
	// Rebuild the index from scratch on every pass, first-listed wins. Patching
	// it incrementally leaves an id mapped to a file that was rewritten under a
	// different id — the registry is pid-keyed, so a recycled pid does exactly
	// that. First-wins also matches Cwd/Location/Status, which return the first
	// listed match.
	cache.byID = make(map[string]string, len(names))
	result := make([]registryFile, 0, len(names))
	seen := make(map[string]struct{}, len(names))
	for _, name := range names {
		if !strings.HasSuffix(name.Name(), ".json") {
			continue
		}
		path := filepath.Join(dir, name.Name())
		seen[path] = struct{}{}
		if info, statErr := name.Info(); statErr == nil {
			if cached, ok := cache.files[path]; ok && cached.stamp.sameAs(info) {
				result = append(result, cached.entry)
				indexBySession(cache.byID, cached.entry.SessionID, path)
				continue
			}
			entry, ok := r.readEntry(files, path)
			if !ok {
				delete(cache.files, path)
				continue
			}
			cache.files[path] = cachedRegistryFile{
				stamp: registryStamp{modTime: info.ModTime(), size: info.Size()},
				entry: entry,
			}
			indexBySession(cache.byID, entry.SessionID, path)
			result = append(result, entry)
			continue
		}
		delete(cache.files, path)
	}
	for path := range cache.files {
		if _, ok := seen[path]; !ok {
			delete(cache.files, path)
		}
	}
	cache.listing = result
	cache.listingAt = r.nowTime()
	return result, nil
}

// indexBySession records the first file claiming a session id, matching the
// first-listed-wins order Cwd, Location and Status already use.
func indexBySession(byID map[string]string, sessionID, path string) {
	if sessionID == "" {
		return
	}
	if _, taken := byID[sessionID]; taken {
		return
	}
	byID[sessionID] = path
}

// readEntry parses one registry file, reporting whether it was usable.
func (r *sessionRegistry) readEntry(files DirReader, path string) (registryFile, bool) {
	raw, err := files.ReadFile(path)
	if err != nil {
		return registryFile{}, false
	}
	var entry registryFile
	if err := json.Unmarshal(raw, &entry); err != nil {
		return registryFile{}, false
	}
	if entry.SessionID == "" || entry.PID <= 0 {
		return registryFile{}, false
	}
	entry.path = path
	return entry, true
}

// syncListing rebuilds the cache only when the directory itself moved.
//
// Directory mtime alone cannot detect a content change in an existing file, so
// this gates the *listing* and refreshEntry re-stats the one file a lookup
// names — the two halves together are what make the cache both cheap and
// correct.
func (r *sessionRegistry) syncListing(ctx context.Context, dir string, files DirReader) error {
	info, err := files.Stat(dir)
	if err != nil {
		_, listErr := r.rebuild(ctx)
		return listErr
	}
	r.mu.Lock()
	cache := r.ensureCache()
	unchanged := cache.byID != nil && cache.dirMod.Equal(info.ModTime()) && cache.dirSize == info.Size()
	r.mu.Unlock()
	if unchanged {
		return nil
	}
	// A directory that moved must be rebuilt now, not served from the listing
	// TTL: syncListing exists to notice exactly this change.
	_, listErr := r.rebuild(ctx)
	return listErr
}

// refreshEntry re-stats one registry file and re-reads it only if it moved.
func (r *sessionRegistry) refreshEntry(files DirReader, path string) (registryFile, bool) {
	info, err := files.Stat(path)
	if err != nil {
		r.mu.Lock()
		delete(r.ensureCache().files, path)
		r.mu.Unlock()
		return registryFile{}, false
	}
	r.mu.Lock()
	cached, ok := r.ensureCache().files[path]
	r.mu.Unlock()
	if ok && cached.stamp.sameAs(info) {
		return cached.entry, true
	}
	entry, ok := r.readEntry(files, path)
	if !ok {
		r.mu.Lock()
		delete(r.ensureCache().files, path)
		r.mu.Unlock()
		return registryFile{}, false
	}
	r.mu.Lock()
	r.ensureCache().files[path] = cachedRegistryFile{
		stamp: registryStamp{modTime: info.ModTime(), size: info.Size()},
		entry: entry,
	}
	r.mu.Unlock()
	return entry, true
}

// Status returns the raw registry status, or nil when unlisted.
func (r *sessionRegistry) Status(ctx context.Context, sessionID string) (*string, error) {
	all, err := r.entries(ctx)
	if err != nil {
		return nil, err
	}
	for _, entry := range all {
		if entry.SessionID == sessionID {
			status := entry.Status
			return &status, nil
		}
	}
	return nil, nil
}

// Cwd returns the registry's working directory for a session, or nil.
func (r *sessionRegistry) Cwd(ctx context.Context, sessionID string) (*string, error) {
	all, err := r.entries(ctx)
	if err != nil {
		return nil, err
	}
	for _, entry := range all {
		if entry.SessionID == sessionID {
			cwd := entry.Cwd
			return &cwd, nil
		}
	}
	return nil, nil
}

// Live returns every entry whose pid is alive.
func (r *sessionRegistry) Live(ctx context.Context) ([]RegistryEntry, error) {
	all, err := r.entries(ctx)
	if err != nil {
		return nil, err
	}
	live := make([]RegistryEntry, 0, len(all))
	for _, entry := range all {
		if !pidAlive(entry.PID) {
			continue
		}
		live = append(live, registryEntryOf(entry))
	}
	return live, nil
}

// Entries returns every parseable entry, live or not.
func (r *sessionRegistry) Entries(ctx context.Context) ([]RegistryEntry, error) {
	all, err := r.entries(ctx)
	if err != nil {
		return nil, err
	}
	entries := make([]RegistryEntry, len(all))
	for i, entry := range all {
		entries[i] = registryEntryOf(entry)
	}
	return entries, nil
}

// freshRegistry is the optional half of a session registry that can read it
// without the listing TTL.
//
// The restart safety gates prove absence and idleness. A listing up to one
// second old can show a session that has just become busy as idle, which would
// let a mid-turn kill through — so those gates must never read the TTL cache.
type freshRegistry interface {
	EntriesFresh(ctx context.Context) ([]RegistryEntry, error)
}

// freshEntries reads the registry without the listing TTL when the registry
// offers it, and falls back to the plain read otherwise.
func freshEntries(ctx context.Context, registry SessionRegistry) ([]RegistryEntry, error) {
	if fresh, ok := registry.(freshRegistry); ok {
		return fresh.EntriesFresh(ctx)
	}
	return registry.Entries(ctx)
}

// LiveFresh is Live without the listing TTL, for a gate that is about to close a
// session: see freshRegistry.
func LiveFresh(ctx context.Context, registry SessionRegistry) ([]RegistryEntry, error) {
	entries, err := freshEntries(ctx, registry)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "read session registry")
	}
	live := make([]RegistryEntry, 0, len(entries))
	for _, entry := range entries {
		if pidAlive(entry.PID) {
			live = append(live, entry)
		}
	}
	return live, nil
}

// EntriesFresh returns every entry, rebuilding the listing rather than serving
// the TTL-cached one.
func (r *sessionRegistry) EntriesFresh(ctx context.Context) ([]RegistryEntry, error) {
	all, err := r.rebuild(ctx)
	if err != nil {
		return nil, err
	}
	entries := make([]RegistryEntry, len(all))
	for i, entry := range all {
		entries[i] = registryEntryOf(entry)
	}
	return entries, nil
}

// registryEntryOf copies the exported fields of a registryFile onto a
// RegistryEntry. A direct conversion would fail now that registryFile also
// carries the file path, which is an internal detail the public type omits.
func registryEntryOf(entry registryFile) RegistryEntry {
	return RegistryEntry{
		PID:         entry.PID,
		SessionID:   entry.SessionID,
		Status:      entry.Status,
		Cwd:         entry.Cwd,
		Name:        entry.Name,
		Entrypoint:  entry.Entrypoint,
		Kind:        entry.Kind,
		JobID:       entry.JobID,
		ParkedJobID: entry.ParkedJobID,
	}
}

// Named returns the session ids registered under a tab title.
func (r *sessionRegistry) Named(ctx context.Context, name string) ([]string, error) {
	all, err := r.entries(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, 2)
	for _, entry := range all {
		if entry.Name == name {
			ids = append(ids, entry.SessionID)
		}
	}
	return ids, nil
}

// NamesForSession returns the live names a session id is registered under.
//
// The inverse of Named, and pid-checked for the reason the interface states: the
// result is an ADDRESS a caller will send to, so an entry whose process is gone
// would produce a name that fails at the far end — the very defect this join
// exists to remove.
func (r *sessionRegistry) NamesForSession(ctx context.Context, sessionID string) ([]string, error) {
	if sessionID == "" {
		return []string{}, nil
	}
	all, err := r.entries(ctx)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, 2)
	seen := make(map[string]struct{}, 2)
	for _, entry := range all {
		if entry.SessionID != sessionID || entry.Name == "" || !pidAlive(entry.PID) {
			continue
		}
		if _, ok := seen[entry.Name]; ok {
			continue
		}
		seen[entry.Name] = struct{}{}
		names = append(names, entry.Name)
	}
	return names, nil
}

// Location returns the registry file backing a session, or "" when unlisted.
func (r *sessionRegistry) Location(ctx context.Context, sessionID string) (string, error) {
	if sessionID == "" {
		return "", nil
	}
	all, err := r.entries(ctx)
	if err != nil {
		return "", err
	}
	for _, entry := range all {
		if entry.SessionID == sessionID {
			return entry.path, nil
		}
	}
	return "", nil
}

// Resolve returns a session's cwd and registry file from one listing.
//
// The nil-vs-empty distinction Cwd and Location already carry is preserved: cwd
// is nil and location "" when the registry does not list the session, because
// the activity route falls back to the supervisor only on a nil cwd and 404s
// only when both are absent.
func (r *sessionRegistry) Resolve(ctx context.Context, sessionID string) (*string, string, error) {
	if sessionID == "" {
		return nil, "", nil
	}
	dir, err := r.directory(ctx)
	if err != nil {
		return nil, "", err
	}
	files := r.files()
	if err := r.syncListing(ctx, dir, files); err != nil {
		return nil, "", err
	}
	r.mu.Lock()
	path, ok := r.ensureCache().byID[sessionID]
	r.mu.Unlock()
	if !ok {
		// The directory mtime only moves when a file is added or removed, so a
		// session that appeared inside an EXISTING file — a half-written entry
		// that became parseable — is invisible to the warm index. A miss
		// therefore costs one full listing, which is exactly what the old code
		// paid on every request.
		if _, listErr := r.rebuild(ctx); listErr != nil {
			return nil, "", listErr
		}
		r.mu.Lock()
		path, ok = r.ensureCache().byID[sessionID]
		r.mu.Unlock()
	}
	if !ok {
		return nil, "", nil
	}
	entry, ok := r.refreshEntry(files, path)
	if !ok || entry.SessionID != sessionID {
		// The index can name a file whose content now carries a different id: the
		// registry is pid-keyed, so a recycled pid rewrites an existing file. Serving
		// it would answer with another session's cwd and location, which is worse
		// than the 404 an unlisted session is supposed to get.
		return nil, "", nil
	}
	cwd := entry.Cwd
	return &cwd, entry.path, nil
}

// ResolveMany resolves many sessions from one listing, first-listed wins.
//
// The listing is the same TTL-bounded one the other bulk readers use
// (registryListingTTL), so a batch pays at most one rebuild per second rather
// than one per id; a session created inside that window reads as unlisted until
// the next listing.
func (r *sessionRegistry) ResolveMany(
	ctx context.Context,
	sessionIDs []string,
) (map[string]RegistryResolution, error) {
	all, err := r.entries(ctx)
	if err != nil {
		return nil, err
	}
	wanted := make(map[string]struct{}, len(sessionIDs))
	for _, sessionID := range sessionIDs {
		if sessionID != "" {
			wanted[sessionID] = struct{}{}
		}
	}
	out := make(map[string]RegistryResolution, len(wanted))
	for _, entry := range all {
		if _, ok := wanted[entry.SessionID]; !ok {
			continue
		}
		if _, seen := out[entry.SessionID]; seen {
			continue
		}
		cwd := entry.Cwd
		out[entry.SessionID] = RegistryResolution{Cwd: &cwd, Location: entry.path}
	}
	return out, nil
}

// pidAlive reports whether a pid names a running process.
//
// Signal 0 performs the permission and existence checks without delivering
// anything. EPERM means "there, but not yours", which is a live process every
// bit as much as ESRCH is a dead one — folding it into "dead" would make every
// session owned by another user read as gone.
func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = process.Signal(syscall.Signal(0))
	if err == nil {
		return true
	}
	return strings.Contains(err.Error(), "operation not permitted")
}

// RemoveStaleRow removes a pid-keyed registry file left behind by a session that
// exited without deleting it — the SIGKILL path, where the CLI never gets to run
// its own cleanup.
//
// The registry's own contract is that the file is DELETED when the session exits,
// and every reader relies on that (see RegistryEntry). A child this daemon
// SIGKILLs cannot delete its own row, so it stays and reads `busy` forever — the
// stale row a board, a triage pass and a keep-alive scan all read as WORKING.
//
// The file is removed ONLY when it names both this pid and this session id: a pid
// is reused, and a row another live session has since written under the same pid
// is not ours to delete.
func RemoveStaleRow(ctx context.Context, dir string, sessionID string, pid int) error {
	if pid <= 0 || sessionID == "" {
		return nil
	}
	// A LIVE pid's row is not stale, and removing it would delete a working
	// session's own entry. This is the known-positive control against a
	// "delete every row" fix: only an exited pid is cleaned up.
	if pidAlive(pid) {
		return nil
	}
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return errors.Wrapf(ctx, err, "resolve home dir failed")
		}
		dir = filepath.Join(home, ".claude", "sessions")
	}
	path := filepath.Join(dir, strconv.Itoa(pid)+".json")
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return errors.Wrapf(ctx, err, "read registry row %q failed", path)
	}
	var entry registryFile
	if err := json.Unmarshal(raw, &entry); err != nil {
		// Not ours to interpret: a foreign or half-written file is left alone.
		return nil
	}
	if entry.SessionID != sessionID || entry.PID != pid {
		return nil
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return errors.Wrapf(ctx, err, "remove registry row %q failed", path)
	}
	return nil
}

// removeStaleRegistryRow deletes the pid-keyed registry row a killed child left
// behind.
//
// A child this daemon SIGKILLs never runs Claude Code's own registry cleanup, so
// its row stays and reads `busy` forever — a dead pid claiming to work. The row is
// removed only when it names this child's own session id and pid, so a reused pid
// owned by another live session is left alone.
func (c *child) removeStaleRegistryRow() {
	c.mutex.RLock()
	sessionID := c.session.ID
	pid := c.pid
	dir := c.registryDir
	ctx := c.ctx
	c.mutex.RUnlock()
	if ctx == nil {
		return
	}
	if err := RemoveStaleRow(ctx, dir, sessionID, pid); err != nil {
		log.Printf(
			"could not remove the stale registry row of session %s: %v",
			sessionID,
			err,
		)
	}
}

// TranscriptState is one session's read-time transcript facts.
//
// Both fields come from ONE read of the same 256 KiB tail window. They were two
// methods until 2026-11-17 and the roster called both per row, so the window was
// opened, seeked and JSON-parsed twice for every session — measured at 6.5 s of a
// 20.0 s sweep over 62 sessions, on top of a registry read inside each call.
type TranscriptState struct {
	// LastMessage is the last assistant text, or nil when the tail carries none.
	LastMessage *string
	// CurrentToolCall is the call in flight, or nil when none is.
	CurrentToolCall *ToolCall
}

// TranscriptReader reads a session's conversation from disk.
//
// The transcript is the only source that answers "which tool is it inside right
// now" for a session this process did not spawn: the child's event stream is
// this process's own, and a foreign worker has none here.
type TranscriptReader interface {
	// State returns the row's last assistant text and call in flight from a
	// SINGLE read of the transcript tail.
	//
	// cwd is the session's working directory as the CALLER resolved it, from one
	// registry snapshot shared by the whole sweep. Taking it as an argument is
	// what keeps the registry read count at one per roster call rather than one
	// per row: resolving it here would put a full registry directory read back
	// inside every transcript read, which is half the cost this signature removes.
	// A nil or empty cwd means the registry did not list the session, so there is
	// no transcript path to derive — nil state, nil error.
	State(ctx context.Context, sessionID string, cwd *string) (*TranscriptState, error)
	// Answered reports whether the transcript already carries a tool_result for
	// toolUseID.
	//
	// It answers the one question a session record cannot: whether a park rebuilt
	// from that record still describes an open prompt. The record says a question
	// was open when the previous daemon died; the transcript says whether anything
	// closed it since. Same read as State, asked about one specific call.
	//
	// A nil or empty cwd means there is no transcript path to derive, which is
	// reported as false — the caller keeps the park, because "could not read" is
	// never evidence that a gate is over.
	Answered(ctx context.Context, sessionID string, cwd *string, toolUseID string) (bool, error)
}

// TranscriptMtimeReader is the optional half of a transcript reader that can
// report a transcript file's modification time.
//
// It is a separate interface rather than a TranscriptReader method so a test
// fake that only needs the other reads is not forced to implement it. The
// activity route type-asserts it and reports no transcript time when absent.
type TranscriptMtimeReader interface {
	// Mtime returns the transcript file's modification time, or nil when the
	// session has no transcript on disk — a tab that has not spoken yet, which is
	// a normal state rather than a failure.
	Mtime(ctx context.Context, sessionID string, cwd *string) (*time.Time, error)
}

// NewTranscriptReader creates a TranscriptReader.
//
// now is injected rather than read from the clock: the held duration of a tool
// call is a measurement, and a package-level time.Now() makes it untestable and
// puts a second clock in a process that already has one.
func NewTranscriptReader(now libtime.CurrentDateTimeGetter) TranscriptReader {
	return NewTranscriptReaderInDir(now, "")
}

// NewTranscriptReaderInDir creates a TranscriptReader over an explicit projects
// directory, so a test does not have to write into the operator's own
// ~/.claude/projects.
func NewTranscriptReaderInDir(
	now libtime.CurrentDateTimeGetter,
	projectsDir string,
) TranscriptReader {
	return &transcriptReader{now: now, projectsDir: projectsDir}
}

type transcriptReader struct {
	now         libtime.CurrentDateTimeGetter
	projectsDir string

	// stateCache remembers the last State result per transcript path together
	// with the file size and mtime it was computed from. A roster sweep reads
	// every session's tail on every tick, while most transcripts do not change
	// between ticks; a size+mtime match skips the read and JSON decode.
	stateMu    sync.Mutex
	stateCache map[string]transcriptStateCacheEntry
}

// transcriptStateCacheEntry is one cached State result and the file identity
// it was computed from.
type transcriptStateCacheEntry struct {
	size    int64
	modTime time.Time
	state   *TranscriptState
}

// cloneTranscriptState returns a copy the caller may hold independently of the
// cache.
func cloneTranscriptState(state *TranscriptState) *TranscriptState {
	if state == nil {
		return nil
	}
	clone := *state
	if state.LastMessage != nil {
		message := *state.LastMessage
		clone.LastMessage = &message
	}
	if state.CurrentToolCall != nil {
		call := *state.CurrentToolCall
		if call.StartedAt != nil {
			started := *call.StartedAt
			call.StartedAt = &started
		}
		if call.HeldSeconds != nil {
			held := *call.HeldSeconds
			call.HeldSeconds = &held
		}
		clone.CurrentToolCall = &call
	}
	return &clone
}

// cachedState returns the cached State for path when the file identity matches.
func (t *transcriptReader) cachedState(
	path string,
	size int64,
	modTime time.Time,
) (*TranscriptState, bool) {
	t.stateMu.Lock()
	defer t.stateMu.Unlock()
	entry, ok := t.stateCache[path]
	if !ok || entry.size != size || !entry.modTime.Equal(modTime) {
		return nil, false
	}
	state := cloneTranscriptState(entry.state)
	refreshHeldSeconds(state, t.now.Now().Time())
	return state, true
}

// refreshHeldSeconds recomputes a cached in-flight call's duration from the
// record's own started_at, so a cached transcript whose tool call is still
// running reports the elapsed hold on every poll instead of the first reading.
func refreshHeldSeconds(state *TranscriptState, now time.Time) {
	if state == nil || state.CurrentToolCall == nil || state.CurrentToolCall.StartedAt == nil {
		return
	}
	started, err := time.Parse(time.RFC3339Nano, *state.CurrentToolCall.StartedAt)
	if err != nil {
		return
	}
	held := int(now.Sub(started).Seconds())
	if held < 0 {
		held = 0
	}
	state.CurrentToolCall.HeldSeconds = &held
}

// storeState remembers one State result for path.
func (t *transcriptReader) storeState(
	path string,
	size int64,
	modTime time.Time,
	state *TranscriptState,
) {
	t.stateMu.Lock()
	defer t.stateMu.Unlock()
	if t.stateCache == nil {
		t.stateCache = map[string]transcriptStateCacheEntry{}
	}
	if len(t.stateCache) >= 512 {
		t.stateCache = map[string]transcriptStateCacheEntry{}
	}
	t.stateCache[path] = transcriptStateCacheEntry{
		size:    size,
		modTime: modTime,
		state:   cloneTranscriptState(state),
	}
}

// transcriptTailBytes bounds one transcript read.
//
// The last message and the call in flight are both at the end by definition, and
// a roster sweep reads every worker — reading each file whole would turn one
// status call into a read of the fleet's entire history.
const transcriptTailBytes = 256 * 1024

// Mtime returns the transcript file's modification time, or nil when absent.
func (t *transcriptReader) Mtime(
	ctx context.Context,
	sessionID string,
	cwd *string,
) (*time.Time, error) {
	path, err := t.transcriptPath(ctx, sessionID, cwd)
	if err != nil || path == "" {
		return nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, errors.Wrapf(ctx, err, "stat transcript %q failed", path)
	}
	mtime := info.ModTime()
	return &mtime, nil
}

// transcriptPath resolves ~/.claude/projects/<cwd-slug>/<session-id>.jsonl.
//
// The slug is Claude Code's own: the working directory with its separators and
// dots replaced by dashes. The cwd arrives from the caller's registry snapshot;
// a nil or empty one means the registry did not list the session, so the path is
// unknown rather than guessed — an empty path, not an error.
func (t *transcriptReader) transcriptPath(
	ctx context.Context,
	sessionID string,
	cwd *string,
) (string, error) {
	if cwd == nil || *cwd == "" {
		return "", nil
	}
	projectsDir := t.projectsDir
	if projectsDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", errors.Wrapf(ctx, err, "resolve home dir failed")
		}
		projectsDir = filepath.Join(home, ".claude", "projects")
	}
	slug := strings.NewReplacer("/", "-", ".", "-").Replace(*cwd)
	return filepath.Join(projectsDir, slug, sessionID+".jsonl"), nil
}

// tailLines returns the records of the last transcriptTailBytes, oldest first.
//
// The first line of the window is dropped unless the window starts at the file
// beginning: a partial line parses as a truncated record, and a truncated record
// would otherwise be read as a malformed one rather than as "the window cut it".
func (t *transcriptReader) tailLines(
	ctx context.Context,
	sessionID string,
	cwd *string,
) ([]transcriptRecord, error) {
	path, err := t.transcriptPath(ctx, sessionID, cwd)
	if err != nil {
		return nil, err
	}
	if path == "" {
		return nil, nil
	}
	file, err := os.Open(path)
	if err != nil {
		// A session with no transcript on disk is a normal state — a tab that has
		// not spoken yet — not a failure.
		return nil, nil
	}
	defer func() { _ = file.Close() }()

	info, err := file.Stat()
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "stat transcript failed")
	}
	offset := int64(0)
	if info.Size() > transcriptTailBytes {
		offset = info.Size() - transcriptTailBytes
	}
	size := info.Size() - offset
	if size < 0 {
		size = 0
	}
	bufPtr := transcriptTailPool.Get().(*[]byte)
	defer transcriptTailPool.Put(bufPtr)
	buf := *bufPtr
	read, readErr := file.ReadAt(buf[:size], offset)
	if readErr != nil && readErr != io.EOF {
		return nil, errors.Wrapf(ctx, readErr, "read transcript failed")
	}
	data := buf[:read]
	if offset > 0 {
		// Discard the partial first line: the window cut it.
		if newline := bytes.IndexByte(data, '\n'); newline >= 0 {
			data = data[newline+1:]
		} else {
			data = nil
		}
	}
	records := make([]transcriptRecord, 0, 64)
	for len(data) > 0 {
		var line []byte
		if newline := bytes.IndexByte(data, '\n'); newline >= 0 {
			line, data = data[:newline], data[newline+1:]
		} else {
			line, data = data, nil
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			continue
		}
		var record transcriptRecord
		if json.Unmarshal(trimmed, &record) == nil {
			records = append(records, record)
		}
	}
	return records, nil
}

// transcriptTailPool reuses the 256 KiB tail buffer across transcript reads.
//
// One roster sweep reads every row's tail; allocating a fresh 256 KiB buffer per
// read was 152 MB of a 30 s allocation profile on v0.589.1. The buffer is only
// held while the lines are parsed — each record copies its own strings and
// RawMessage out of it — so it returns to the pool before tailLines returns.
var transcriptTailPool = sync.Pool{
	New: func() any {
		buf := make([]byte, transcriptTailBytes)
		return &buf
	},
}

// transcriptRecord is the part of one transcript line this package reads.
type transcriptRecord struct {
	Type      string          `json:"type"`
	Timestamp string          `json:"timestamp"`
	Message   json.RawMessage `json:"message"`
	// Result is a completed turn's final text, carried only by a `result` event.
	// LastCloser reads it as the fallback when no assistant record in the tail
	// carries text; assistant text always takes precedence.
	Result string `json:"result"`
}

// messageBody is the part of a message this package reads.
type messageBody struct {
	Content []contentBlock `json:"content"`
}

// contentBlock is one block of an assistant message.
type contentBlock struct {
	Type  string          `json:"type"`
	Text  string          `json:"text"`
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
	// ToolUseID is set on a tool_result block and is what closes a tool_use.
	ToolUseID string `json:"tool_use_id"`
}

// State returns the row's last assistant text and call in flight.
//
// ONE backward pass over ONE read of the tail window, and it stops as soon as
// both answers are in hand. The two questions used to be two methods, each
// opening and parsing the same window: the roster called both per row, so every
// session's 256 KiB tail was read and JSON-decoded twice.
//
// "In flight" means the LAST tool_use with no tool_result carrying its id — not
// "any unmatched tool_use". An interrupted call leaves an unmatched tool_use
// behind and the conversation carries on, so a scan that reports any of them
// keeps naming a call the worker abandoned.
func (t *transcriptReader) State(
	ctx context.Context,
	sessionID string,
	cwd *string,
) (*TranscriptState, error) {
	path, pathErr := t.transcriptPath(ctx, sessionID, cwd)
	if pathErr != nil {
		return nil, pathErr
	}
	if path == "" {
		return &TranscriptState{}, nil
	}
	info, statErr := os.Stat(path)
	if statErr == nil {
		if cached, ok := t.cachedState(path, info.Size(), info.ModTime()); ok {
			return cached, nil
		}
	}
	records, err := t.tailLines(ctx, sessionID, cwd)
	if err != nil {
		return nil, err
	}
	state := &TranscriptState{}
	// Walk backwards collecting the newest tool_use and every id that has a
	// result; the first tool_use whose id has no result is the one in flight.
	answered := map[string]struct{}{}
	for i := len(records) - 1; i >= 0; i-- {
		var body messageBody
		if json.Unmarshal(records[i].Message, &body) != nil {
			continue
		}
		if state.CurrentToolCall == nil {
			state.CurrentToolCall = t.callInRecord(body, answered, records[i].Timestamp)
		}
		if state.LastMessage == nil && records[i].Type == "assistant" {
			state.LastMessage = lastTextOf(body)
		}
		if state.CurrentToolCall != nil && state.LastMessage != nil {
			break
		}
	}
	if statErr == nil {
		t.storeState(path, info.Size(), info.ModTime(), state)
	}
	return state, nil
}

// Answered reports whether the transcript already carries a tool_result for
// toolUseID. See the interface for why a caller needs it.
//
// One forward pass over the same tail window State reads, stopping at the first
// match: the result is a yes/no, so the newest answer is not more true than an
// older one.
func (t *transcriptReader) Answered(
	ctx context.Context,
	sessionID string,
	cwd *string,
	toolUseID string,
) (bool, error) {
	if toolUseID == "" {
		return false, nil
	}
	records, err := t.tailLines(ctx, sessionID, cwd)
	if err != nil {
		return false, err
	}
	for _, record := range records {
		var body messageBody
		if json.Unmarshal(record.Message, &body) != nil {
			continue
		}
		for _, block := range body.Content {
			if block.Type == "tool_result" && block.ToolUseID == toolUseID {
				return true, nil
			}
		}
	}
	return false, nil
}

// lastTextOf renders one assistant message's text blocks, or nil when it has none.
//
// Extracted so the single pass above stays a pass: the text half is the same
// question the old LastAssistantText asked, and it is easier to read on its own.
func lastTextOf(body messageBody) *string {
	parts := make([]string, 0, len(body.Content))
	for _, block := range body.Content {
		if block.Type == "text" && block.Text != "" {
			parts = append(parts, block.Text)
		}
	}
	if len(parts) == 0 {
		return nil
	}
	text := strings.Join(parts, "\n")
	if len(text) > 2000 {
		text = text[:2000]
	}
	return &text
}

// callInRecord returns the in-flight call inside one record, recording every
// answered id it sees on the way.
//
// Extracted so the walk above stays a walk: the nesting was the whole of this
// function's complexity, and the rule it encodes — a tool_use is in flight only
// when nothing closes it — is easier to read on its own.
func (t *transcriptReader) callInRecord(
	body messageBody,
	answered map[string]struct{},
	timestamp string,
) *ToolCall {
	for _, block := range body.Content {
		switch block.Type {
		case "tool_result":
			if block.ToolUseID != "" {
				answered[block.ToolUseID] = struct{}{}
			}
		case "tool_use":
			if block.ID == "" {
				continue
			}
			if _, ok := answered[block.ID]; ok {
				continue
			}
			return toolCallOf(block, timestamp, t.now.Now().Time())
		}
	}
	return nil
}

// toolCallOf renders one tool_use as the roster's ToolCall.
//
// The duration is measured from the record's own timestamp, so it does not reset
// when a caller polls again. Name and duration fail independently: a record
// without a timestamp still reports which tool, and the two time fields go null
// together rather than one of them guessing.
func toolCallOf(block contentBlock, timestamp string, now time.Time) *ToolCall {
	call := &ToolCall{Name: block.Name, InputSummary: summarizeInput(block.Input)}
	if timestamp == "" {
		return call
	}
	started, err := time.Parse(time.RFC3339Nano, timestamp)
	if err != nil {
		return call
	}
	held := int(now.Sub(started).Seconds())
	if held < 0 {
		held = 0
	}
	call.StartedAt = &timestamp
	call.HeldSeconds = &held
	return call
}

// summarizeInput flattens a tool input to a bounded one-line summary.
func summarizeInput(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	flat := strings.Join(strings.Fields(string(raw)), " ")
	if len(flat) > 200 {
		return flat[:200]
	}
	return flat
}
