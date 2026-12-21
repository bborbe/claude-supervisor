// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"syscall"
	"time"

	"github.com/bborbe/errors"
)

// Names inside one session's directory.
const (
	sessionRecordName = "record.json"
	sessionStdinName  = "stdin.fifo"
	sessionEventsName = "events.jsonl"
)

// StateDirEnv overrides where session state lives.
//
// It exists so a test never writes into the operator's real state directory, and
// so a second instance on another port cannot adopt the first one's children by
// accident: two daemons sharing a directory would each write the same children's
// stdin.
const StateDirEnv = "CLAUDE_WRAPPER_STATE_DIR"

// SessionRecord is the durable half of a session.
//
// It is written by the daemon that spawned the child and read by whichever
// daemon starts next. Everything a successor needs to re-adopt the child is
// here: the pid to check liveness against, and the two endpoint paths. The
// child's own state is deliberately absent — that is rebuilt from
// events.jsonl, so there is exactly one source of truth for it and no second
// record that can disagree with the stream.
type SessionRecord struct {
	ID        string       `json:"id"`
	ChildPID  int          `json:"child_pid"`
	Cwd       string       `json:"cwd"`
	Options   SpawnOptions `json:"options"`
	StartedAt time.Time    `json:"started_at"`
	// Vault is the vault the spawn was bound to. It decides which family state
	// root the session's directory is created under, so a seibert session lands in
	// the seibert root instead of the primary's. Empty on a record written before
	// the field existed; such a record is found where it already lies.
	Vault string `json:"vault,omitempty"`
	// WrapperURL is the resolved wrapper base URL the session was launched with:
	// the per-spawn env override, else the daemon's SUPERVISOR_WRAPPER_URL, else
	// the daemon's own base URL (the one its MCP config hands the child). Empty on
	// a record written before the field existed — a reader reports it as unknown
	// rather than guessing.
	WrapperURL string `json:"wrapper_url,omitempty"`
	// ChildStartedAt is the child process's own start time, captured at spawn and
	// preserved across adoption. A pid alone cannot identify a process — the
	// kernel reuses it — so a successor compares this against the pid's current
	// start time to prove whether the recorded child is still the one alive.
	ChildStartedAt time.Time `json:"child_started_at,omitempty"`
	// Interrupted names the reason a drain could not reach this child's turn
	// boundary before its bound expired. Empty means it never was interrupted.
	//
	// It is written rather than inferred: a child that is mid-turn when the drain
	// gives up is not a child that failed, and the next reader has to be able to
	// tell the two apart without a log line.
	Interrupted string `json:"interrupted,omitempty"`
	// Question is the permission request the child is parked on, when it is
	// parked.
	//
	// It is persisted because the tool that asked outlives the daemon too: the
	// MCP stdio server is a grandchild of the child, it keeps polling for its
	// answer, and a successor that forgot the question would make a deliverable
	// answer undeliverable — the recorded-but-not-delivered defect this
	// repository exists to remove.
	Question *Question `json:"question,omitempty"`
	// Inbox is what was recorded for the child and has not been dropped by
	// retention.
	//
	// It is persisted because an accepted item is a promise to a caller that has
	// already been answered: a successor that forgot it would leave the item
	// unwritten with nothing to say it ever existed.
	Inbox []InboxItem `json:"inbox,omitempty"`
	// Multiplexer names the wrapper-owned PTY multiplexer this session runs
	// under, with its socket and server pid. Nil for a headless stream-json
	// child. When set, ChildPID is the multiplexer server pid.
	Multiplexer *MultiplexerRecord `json:"multiplexer,omitempty"`
	// RecordToken is the token this child's session-record writer authenticates
	// with, persisted so a SUCCESSOR can post the child's final record.
	//
	// ⚠️ It is persisted for exactly one reason: a child that died while no daemon
	// was running can no longer post anything, and without its token the successor
	// cannot tell the controller that session ended. The alternative — leaving the
	// last record reading whatever the child was doing when it died — makes a
	// finished session indistinguishable from a stuck one.
	//
	// It is the SAME token the child's answer arm holds (minted once per spawn by
	// childTokenEnv); the controller keeps one token per session, so a second mint
	// would invalidate the first. It is a credential, and it lives only in the
	// session's own state directory, never in the vault, the log, or a request body.
	RecordToken string `json:"record_token,omitempty"`
	// SessionType is the record's session type ("tab" or "headless"), persisted
	// by the tab arm when it binds a tab's token so a successor's exited post
	// carries the session's own type instead of the headless default. Empty on a
	// record written before the field existed; the exited post then falls back to
	// the type its spawn mode implies.
	SessionType string `json:"session_type,omitempty"`
	// Dir is the store directory the record was read from. It is not part of the
	// record on disk: List sets it, so a caller that must report a record whose
	// own id is empty has the one name that still identifies it.
	Dir string `json:"-"`
}

// SessionFiles is one session's durable endpoints.
type SessionFiles struct {
	// Stdin is the write end of the child's stdin FIFO, opened O_RDWR so that
	// opening it never blocks and so the descriptor is never the last writer.
	//
	// It is the DAEMON's descriptor, opened non-blocking and never handed to a
	// child, so a write on it honours a deadline (see fifoWriter). Before this the
	// daemon wrote through the very descriptor the child read, and a write to a
	// child that had stopped reading waited forever.
	Stdin io.WriteCloser
	// ChildStdin is a second descriptor on the same FIFO, opened only to be handed
	// to the child as its stdin. It is nil on a re-opened (adopted) session, whose
	// child already holds its own.
	ChildStdin *os.File
	// EventsPath is the append-only file carrying the child's stdout.
	EventsPath string
	// EventsWriter is the append-only handle handed to the child as its stdout.
	// It is nil on a re-opened (adopted) session, which only reads.
	EventsWriter *os.File
}

// SessionStore owns the per-session directory: the child's stdin FIFO, the
// append-only file its stdout lands in, and the record that lets the next daemon
// find both.
//
// The shape is what makes a child outlive its parent. Anonymous pipes cannot be
// re-attached, so both endpoints are named and both survive the daemon that
// created them: the FIFO because the child holds a write end of its own, the
// event file because it is a file.
type SessionStore interface {
	Dir(id string) string
	Create(ctx context.Context, record SessionRecord) (*SessionFiles, error)
	Open(ctx context.Context, id string) (*SessionFiles, error)
	Save(ctx context.Context, record SessionRecord) error
	// Update applies mutate to the stored record under the store's own lock, so a
	// read-modify-write cannot interleave with another one.
	Update(ctx context.Context, id string, mutate func(*SessionRecord)) error
	Load(ctx context.Context, id string) (*SessionRecord, error)
	List(ctx context.Context) ([]SessionRecord, error)
	Remove(ctx context.Context, id string) error
}

// NewSessionStore creates a store rooted at dir.
//
// dir defaults to $CLAUDE_WRAPPER_STATE_DIR/sessions and then to
// ~/.claude/state/claude-wrapper/sessions.
func NewSessionStore(dir string) SessionStore {
	return &sessionStore{root: dir}
}

// NewSessionStoreWithFamilies routes each session to its own family's root.
//
// byFamily maps a family to that family's sessions root; an unmapped record, or
// one written before the vault was recorded, lands under dir. Reads search the
// primary root and every family root.
func NewSessionStoreWithFamilies(dir string, byFamily map[string]string) SessionStore {
	return &sessionStore{root: dir, byFamily: byFamily}
}

type sessionStore struct {
	root string
	// byFamily maps a vault family to its own sessions root. Nil or empty means
	// one root, which is exactly the pre-consolidation behaviour.
	byFamily map[string]string
	// mu serialises record writes. Callers persist from different goroutines — a
	// question from an HTTP handler, an interruption verdict from the drain — and
	// both do a read-modify-write of the same file.
	mu sync.Mutex
}

// familyRoots returns the distinct family roots, in a stable order, so a read
// searches each one exactly once.
func (s *sessionStore) familyRoots() []string {
	if len(s.byFamily) == 0 {
		return nil
	}
	families := make([]string, 0, len(s.byFamily))
	for family := range s.byFamily {
		families = append(families, family)
	}
	sort.Strings(families)
	roots := make([]string, 0, len(families))
	seen := map[string]bool{}
	for _, family := range families {
		root := s.byFamily[family]
		if root == "" || seen[root] {
			continue
		}
		seen[root] = true
		roots = append(roots, root)
	}
	return roots
}

// dirForRecord resolves a record's directory: an existing session keeps where it
// lies (moving it would strand its FIFO and event file); a new one goes under its
// family's root.
func (s *sessionStore) dirForRecord(record SessionRecord) string {
	existing := s.dirFor(record.ID)
	if _, err := os.Stat(existing); err == nil {
		return existing
	}
	if family := vaultFamily(record.Vault); family != "" {
		if root, ok := s.byFamily[family]; ok && root != "" {
			return filepath.Join(root, record.ID)
		}
	}
	return existing
}

// dirFor finds an existing session's directory, primary root first. A session
// that exists nowhere resolves to the primary root.
func (s *sessionStore) dirFor(id string) string {
	primary, err := SessionRoot(context.Background(), s.root, "", nil)
	if err != nil {
		return ""
	}
	if _, statErr := os.Stat(filepath.Join(primary, id)); statErr == nil { //nolint:gosec // G703: id is an internally generated session id, never caller-supplied path data
		return filepath.Join(primary, id)
	}
	for _, root := range s.familyRoots() {
		dir := filepath.Join(root, id)
		if _, statErr := os.Stat(dir); statErr == nil { //nolint:gosec // G703: dir is a state root joined with an internally generated session id
			return dir
		}
	}
	return filepath.Join(primary, id)
}

func (s *sessionStore) sessionsRoot(ctx context.Context) (string, error) {
	return SessionRoot(ctx, s.root, "", nil)
}

// SessionRoot resolves the directory the wrapper's per-session `record.json` files
// live in — the ONE place that decides it.
//
// ⚠️ A reader outside the store must call this rather than compose a path of its
// own. Two nearby directories look plausible and only one holds records: the
// store roots at `$CLAUDE_WRAPPER_STATE_DIR/sessions`, then
// `~/.claude/state/claude-wrapper/sessions`, while the supervisor's config state
// directory (`SupervisorStateDir`) is `~/.local/state/claude-supervisor`. Reading
// the latter finds zero records and the caller silently behaves as if no session
// were ever spawned. Measured 2026-11-18 on review: the default configuration
// carries 38 session records in the first and none in the second.
//
// `home` and `getenv` exist so a spec can scope the resolution; production passes
// the zero values, which mean "the real home directory" and `os.Getenv`.
func SessionRoot(ctx context.Context, dir, home string, getenv func(string) string) (string, error) {
	if dir != "" {
		return dir, nil
	}
	if getenv == nil {
		getenv = os.Getenv
	}
	if env := getenv(StateDirEnv); env != "" {
		return filepath.Join(env, "sessions"), nil
	}
	if home == "" {
		detected, err := os.UserHomeDir()
		if err != nil {
			return "", errors.Wrapf(ctx, err, "resolve home dir failed")
		}
		home = detected
	}
	return filepath.Join(home, ".claude", "state", "claude-wrapper", "sessions"), nil
}

// Dir returns the directory an existing session lives in, or the primary root's
// candidate path when the session exists nowhere yet.
func (s *sessionStore) Dir(id string) string {
	return s.dirFor(id)
}

func (s *sessionStore) Create(ctx context.Context, record SessionRecord) (*SessionFiles, error) {
	dir := s.dirForRecord(record)
	if dir == "" {
		return nil, errors.Errorf(ctx, "session state directory is not resolvable")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, errors.Wrapf(ctx, err, "create session dir %q failed", dir)
	}
	stdinPath := filepath.Join(dir, sessionStdinName)
	if err := syscall.Mkfifo(stdinPath, 0o600); err != nil && !os.IsExist(err) {
		return nil, errors.Wrapf(ctx, err, "create stdin fifo %q failed", stdinPath)
	}
	// O_RDWR, not O_WRONLY: opening a FIFO for writing blocks until a reader
	// exists, and the reader here is the child, which is not started yet. O_RDWR
	// never blocks and gives this process both ends, so this descriptor is never
	// the last writer even before the child holds its own.
	stdin, err := openFIFOWriter(stdinPath)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "open stdin fifo %q failed", stdinPath)
	}
	// A second, independent open of the same FIFO for the child. It stays
	// blocking: O_NONBLOCK on the daemon's open belongs to that open alone.
	childStdin, err := os.OpenFile(stdinPath, os.O_RDWR, 0o600)
	if err != nil {
		_ = stdin.Close()
		return nil, errors.Wrapf(ctx, err, "open child stdin fifo %q failed", stdinPath)
	}
	eventsPath := filepath.Join(dir, sessionEventsName)
	events, err := os.OpenFile(eventsPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		_ = stdin.Close()
		_ = childStdin.Close()
		return nil, errors.Wrapf(ctx, err, "open events file %q failed", eventsPath)
	}
	if err := s.Save(ctx, record); err != nil {
		_ = stdin.Close()
		_ = childStdin.Close()
		_ = events.Close()
		return nil, err
	}
	return &SessionFiles{
		Stdin:        stdin,
		ChildStdin:   childStdin,
		EventsPath:   eventsPath,
		EventsWriter: events,
	}, nil
}

func (s *sessionStore) Open(ctx context.Context, id string) (*SessionFiles, error) {
	dir := s.Dir(id)
	if dir == "" {
		return nil, errors.Errorf(ctx, "session state directory is not resolvable")
	}
	stdinPath := filepath.Join(dir, sessionStdinName)
	stdin, err := openFIFOWriter(stdinPath)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "open stdin fifo %q failed", stdinPath)
	}
	return &SessionFiles{Stdin: stdin, EventsPath: filepath.Join(dir, sessionEventsName)}, nil
}

func (s *sessionStore) Save(ctx context.Context, record SessionRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveLocked(ctx, record)
}

// saveLocked writes one record; the caller holds s.mu.
//
// The temp file carries a random suffix rather than a fixed one. A shared
// "record.json.tmp" let two concurrent saves open the same path with O_TRUNC and
// write at the same offsets, which produces an interleaved, unparseable record —
// and List skips a record it cannot parse, so the child would become unadoptable
// and its event history orphaned. Rename is atomic, so the last writer wins
// whole.
func (s *sessionStore) saveLocked(ctx context.Context, record SessionRecord) error {
	dir := s.dirForRecord(record)
	if dir == "" {
		return errors.Errorf(ctx, "session state directory is not resolvable")
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		return errors.Wrapf(ctx, err, "marshal session record %q failed", record.ID)
	}
	path := filepath.Join(dir, sessionRecordName)
	tmp, err := os.CreateTemp(dir, sessionRecordName+".*.tmp")
	if err != nil {
		return errors.Wrapf(ctx, err, "create session record temp for %q failed", record.ID)
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(encoded); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return errors.Wrapf(ctx, err, "write session record %q failed", tmpPath)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return errors.Wrapf(ctx, err, "close session record %q failed", tmpPath)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return errors.Wrapf(ctx, err, "rename session record %q failed", path)
	}
	return nil
}

// Update applies mutate to the stored record under the store's lock.
//
// The lock spans the whole read-modify-write on purpose. Two callers that each
// loaded, mutated and saved would both succeed and the later write would drop
// the earlier one's field, so a question persisted just before the drain's
// interruption verdict would vanish — and an answer that arrives during the
// restart gap would then be undeliverable.
func (s *sessionStore) Update(
	ctx context.Context,
	id string,
	mutate func(*SessionRecord),
) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, err := s.Load(ctx, id)
	if err != nil {
		return err
	}
	mutate(record)
	return s.saveLocked(ctx, *record)
}

func (s *sessionStore) Load(ctx context.Context, id string) (*SessionRecord, error) {
	path := filepath.Join(s.Dir(id), sessionRecordName)
	encoded, err := os.ReadFile(path) //nolint:gosec // G703: path is a state root joined with an internally generated session id and a fixed filename
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "read session record %q failed", path)
	}
	var record SessionRecord
	if err := json.Unmarshal(encoded, &record); err != nil {
		return nil, errors.Wrapf(ctx, err, "parse session record %q failed", path)
	}
	return &record, nil
}

// List returns every record under the primary root and every family root,
// deduplicated: adoption must find the children started under each family.
func (s *sessionStore) List(ctx context.Context) ([]SessionRecord, error) {
	primary, err := s.sessionsRoot(ctx)
	if err != nil {
		return nil, err
	}
	roots := append([]string{primary}, s.familyRoots()...)
	records := make([]SessionRecord, 0, 128)
	seen := map[string]bool{}
	for _, root := range roots {
		entries, readErr := os.ReadDir(root)
		if readErr != nil {
			if os.IsNotExist(readErr) {
				continue
			}
			return nil, errors.Wrapf(ctx, readErr, "read session root %q failed", root)
		}
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			if entry.IsDir() {
				names = append(names, entry.Name())
			}
		}
		sort.Strings(names)
		for _, name := range names {
			if seen[name] {
				continue
			}
			record, loadErr := s.Load(ctx, name)
			if loadErr != nil {
				// A directory with no readable record is not a session; it is either a
				// half-written spawn or debris. Skipping it is the difference between a
				// restart that adopts what it can and one that refuses to start.
				continue
			}
			seen[name] = true
			record.Dir = name
			records = append(records, *record)
		}
	}
	return records, nil
}

func (s *sessionStore) Remove(ctx context.Context, id string) error {
	if err := os.RemoveAll(s.Dir(id)); err != nil {
		return errors.Wrapf(ctx, err, "remove session dir %q failed", id)
	}
	return nil
}
