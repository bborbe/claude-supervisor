// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package resourcelock is the Go port of `scripts/resource-lock.py` — the
// topic-page resource lock: declare a shared resource on a topic page, and let
// goal managers take it exclusively before starting or nudging a worker.
//
// `docs/resource-locks.md` is the prose home of the declaration format and the
// check behaviour. This package is the one implementation of both: the parser
// that reads a topic page's `# Resource Locks` section, and the `show` /
// `check` / `acquire` / `release` verbs that decide whether a goal may start or
// nudge a worker that uses the resource.
//
// ⚠️ A holder whose session is not `LIVE` is stale and reclaimable. The read is
// the same liveness instrument the ownership resolver uses (in-process
// `pkg.NewInProcessSessionLivenessProbe`), so the lock and the manager tree
// cannot disagree about whether a session is alive. A liveness read that fails
// is **not** a stale lock — it is `cannot-tell` for the holder and the lock is
// treated as held, never stolen on a read that did not answer.
//
// Verdicts: go · wait · not-declared · cannot-tell.
package resourcelock

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/ownership"
)

// Verdicts.
const (
	CannotTell  = "cannot-tell"
	Go          = "go"
	Wait        = "wait"
	NotDeclared = "not-declared"
)

const programName = "resource-lock.py"

var (
	slugRe      = regexp.MustCompile(`[^a-z0-9]+`)
	headingRe   = regexp.MustCompile(`^(#{1,6})\s+(.*)$`)
	resourceRe  = regexp.MustCompile(`(?i)^\s*[-*]\s+\*\*Resource:\*\*\s*(.*)$`)
	exclusiveRe = regexp.MustCompile(`(?i)^\s*[-*]\s+\*\*Exclusive:\*\*\s*(\w+)`)
	orderRe     = regexp.MustCompile(`(?i)^\s*[-*]\s+\*\*Order:\*\*`)
	itemRe      = regexp.MustCompile(`^\s*(?:\d+\.|[-*])\s+(.*)$`)
	linkRe      = regexp.MustCompile(`\[\[([^\]|]+)`)
)

// Lock is one resource block on a topic page.
type Lock struct {
	Resource  string
	Exclusive bool
	Order     []string
}

// Locks is the parsed `# Resource Locks` section, keeping document order in
// Slugs (Python's dict insertion order).
type Locks struct {
	BySlug map[string]*Lock
	Slugs  []string
}

// Deps are the injectable seams. A nil field uses the production default.
type Deps struct {
	// SessionVerdict returns the liveness word (LIVE / ABSENT / UNKNOWN /
	// AMBIGUOUS / MALFORMED) for a session. nil uses the in-process oracle.
	SessionVerdict func(ctx context.Context, sessionID string) (string, error)
	// DeclaringTopic resolves a goal's declaring topic. nil uses
	// ownership.DeclaringTopic.
	DeclaringTopic func(vault, goal string) (string, string)
}

// expandUser expands a leading `~/` against the home directory (os.path.expanduser).
func expandUser(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err == nil {
			return filepath.Join(home, strings.TrimPrefix(path, "~"))
		}
	}
	return path
}

// slug is Python's `re.sub(r"[^a-z0-9]+", "-", value.lower()).strip("-")`.
func slug(value string) string {
	return strings.Trim(slugRe.ReplaceAllString(strings.ToLower(value), "-"), "-")
}

// StateDir is the holder store directory: RESOURCE_LOCK_DIR when set, otherwise
// `$XDG_STATE_HOME/claude-supervisor/resource-locks` (default `~/.local/state`).
func StateDir() string {
	if override := os.Getenv("RESOURCE_LOCK_DIR"); override != "" {
		return expandUser(override)
	}
	xdg := os.Getenv("XDG_STATE_HOME")
	if xdg == "" {
		xdg = "~/.local/state"
	}
	return filepath.Join(expandUser(xdg), "claude-supervisor", "resource-locks")
}

// realpath resolves symlinks like os.path.realpath, falling back to the path.
func realpath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

// LockPath is the holder file for one (vault, topic, resource).
func LockPath(vault, topic, resource string) string {
	return filepath.Join(
		StateDir(),
		slug(filepath.Base(realpath(vault))),
		slug(topic),
		slug(resource)+".json",
	)
}

// legacyLockPath is the pre-move lock path, read as a fallback when the moved
// lock does not exist yet. Empty when RESOURCE_LOCK_DIR overrides the store (an
// explicit override gets no fallback) or the default store already is the
// legacy location.
func legacyLockPath(vault, topic, resource string) string {
	if os.Getenv("RESOURCE_LOCK_DIR") != "" {
		return ""
	}
	legacyDir := expandUser("~/.claude/state/resource-locks")
	if legacyDir == StateDir() {
		return ""
	}
	return filepath.Join(
		legacyDir,
		slug(filepath.Base(realpath(vault))),
		slug(topic),
		slug(resource)+".json",
	)
}

// withLock serializes acquire/release for one resource with an exclusive file
// lock. The check-then-write/unlink is not atomic on its own: two processes can
// both read a stale holder and both unlink-and-claim, granting one lock to two
// goals. The flock makes the whole critical section exclusive across processes.
func withLock(vault, topic, resource string, fn func() (string, map[string]any)) (string, map[string]any) {
	path := LockPath(vault, topic, resource) + ".lock"
	//nolint:gosec // matches the Python's makedirs default; the lock dir is under the state root.
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	//nolint:gosec // matches the Python's open(path, "a+"); the lock file is under the state root.
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
	if err != nil {
		return CannotTell, map[string]any{"reason": err.Error()}
	}
	defer file.Close()
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		return CannotTell, map[string]any{"reason": err.Error()}
	}
	defer func() { _ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN) }()
	return fn()
}

// defaultSessionVerdict answers the session liveness word from the in-process
// oracle — the same instrument the ownership resolver uses.
func defaultSessionVerdict() func(ctx context.Context, sessionID string) (string, error) {
	return pkg.NewInProcessSessionLivenessProbe(
		pkg.DefaultOracleProbeSources("", libtime.NewCurrentDateTime()),
	)
}

// livenessFn returns true when LIVE, false when ABSENT, and an error when the
// probe cannot decide. UNKNOWN / AMBIGUOUS / MALFORMED are errors, never false:
// mapping them to "not live" would treat a live holder as stale and steal the
// lock exactly when the instrument is down.
func livenessFn(deps Deps) func(sessionID string) (bool, error) {
	verdictFn := deps.SessionVerdict
	if verdictFn == nil {
		verdictFn = defaultSessionVerdict()
	}
	return func(sessionID string) (bool, error) {
		if sessionID == "" {
			return false, nil
		}
		verdict, err := verdictFn(context.Background(), sessionID)
		if err != nil {
			return false, errors.Errorf(context.Background(), "liveness probe failed: %v", err)
		}
		switch verdict {
		case "LIVE":
			return true, nil
		case "ABSENT":
			return false, nil
		default:
			return false, errors.Errorf(context.Background(), "liveness undecidable: %s", verdict)
		}
	}
}

// topicPagePath is the topic page by exact basename under the vault's topics
// folders, or "".
func topicPagePath(vault, topic string) string {
	for _, root := range []string{"23 Topics", "22 Topics", "Topics", "topics"} {
		base := filepath.Join(vault, root)
		entries, err := os.ReadDir(base)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if strings.EqualFold(entry.Name(), topic+".md") {
				return filepath.Join(base, entry.Name())
			}
		}
	}
	return ""
}

// lockParser is the line-by-line state of ParseLocks.
type lockParser struct {
	locks     *Locks
	inSection bool
	current   *Lock
	inOrder   bool
}

func (p *lockParser) line(raw string) {
	line := strings.TrimRight(raw, "\r")
	if heading := headingRe.FindStringSubmatch(line); heading != nil {
		p.heading(len(heading[1]), strings.TrimSpace(heading[2]))
		return
	}
	if !p.inSection || p.current == nil {
		return
	}
	p.body(line)
}

func (p *lockParser) heading(level int, title string) {
	if level == 1 {
		p.inSection = strings.EqualFold(title, "resource locks")
		p.current = nil
		p.inOrder = false
		return
	}
	if !p.inSection {
		return
	}
	if level == 2 {
		p.current = &Lock{Resource: title, Exclusive: true, Order: []string{}}
		key := slug(title)
		p.locks.BySlug[key] = p.current
		p.locks.Slugs = append(p.locks.Slugs, key)
	}
	p.inOrder = false
}

func (p *lockParser) body(line string) {
	if match := resourceRe.FindStringSubmatch(line); match != nil {
		if trimmed := strings.TrimSpace(match[1]); trimmed != "" {
			p.current.Resource = trimmed
		}
		p.inOrder = false
		return
	}
	if match := exclusiveRe.FindStringSubmatch(line); match != nil {
		word := strings.ToLower(match[1])
		p.current.Exclusive = word == "yes" || word == "true" || word == "1"
		p.inOrder = false
		return
	}
	if orderRe.MatchString(line) {
		p.inOrder = true
		return
	}
	if p.inOrder {
		p.orderLine(line)
	}
}

func (p *lockParser) orderLine(line string) {
	if match := itemRe.FindStringSubmatch(line); match != nil {
		if link := linkRe.FindStringSubmatch(match[1]); link != nil {
			p.current.Order = append(p.current.Order, strings.TrimSpace(link[1]))
		}
		return
	}
	if strings.TrimSpace(line) != "" {
		p.inOrder = false
	}
}

// ParseLocks reads the `# Resource Locks` section into a slug-keyed map. Returns
// empty when the section is absent; a section with no `## ` block declares
// nothing.
func ParseLocks(text string) *Locks {
	parser := &lockParser{locks: &Locks{BySlug: map[string]*Lock{}}}
	for _, raw := range strings.Split(text, "\n") {
		parser.line(raw)
	}
	return parser.locks
}

// readLocks returns (locks, reason): the parsed section, or nil with why it
// could not be read.
func readLocks(vault, topic string) (*Locks, string) {
	path := topicPagePath(vault, topic)
	if path == "" {
		return nil, fmt.Sprintf("no topic page for %s under %s", pyRepr(topic), vault)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Sprintf("%s is unreadable (%v)", path, err)
	}
	return ParseLocks(string(data)), ""
}

// readHolder reads the holder record, falling back to the legacy lock path when
// the moved lock does not exist.
func readHolder(vault, topic, resource string) map[string]any {
	path := LockPath(vault, topic, resource)
	if _, err := os.Stat(path); err != nil {
		if legacy := legacyLockPath(vault, topic, resource); legacy != "" {
			if _, legacyErr := os.Stat(legacy); legacyErr == nil {
				path = legacy
			}
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return map[string]any{}
	}
	var holder map[string]any
	if err := json.Unmarshal(data, &holder); err != nil || holder == nil {
		return map[string]any{}
	}
	return holder
}

// marshalHolder renders the holder record the way Python's
// `json.dump(holder, indent=2, sort_keys=True)` does.
func marshalHolder(holder map[string]any) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(holder); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// writeHolder writes the holder record atomically through a temp file + rename.
func writeHolder(vault, topic, resource string, holder map[string]any) error {
	path := LockPath(vault, topic, resource)
	//nolint:gosec // matches the Python's makedirs default; the holder dir is under the state root.
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	payload, err := marshalHolder(holder)
	if err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	//nolint:gosec // matches the Python's default 0o644 holder mode.
	if err := os.WriteFile(tmp, payload, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// clearHolder removes the moved and legacy holder files.
func clearHolder(vault, topic, resource string) {
	for _, path := range []string{
		LockPath(vault, topic, resource),
		legacyLockPath(vault, topic, resource),
	} {
		if path == "" {
			continue
		}
		if err := os.Remove(path); err != nil && !stderrors.Is(err, os.ErrNotExist) {
			_ = err
		}
	}
}

// heldVerdict is `wait` for a live holder, `go` for a stale one, `cannot-tell`
// when liveness is unreadable.
func heldVerdict(holder map[string]any, liveness func(string) (bool, error)) string {
	live, err := liveness(stringValue(holder["holder_session"]))
	if err != nil {
		return CannotTell
	}
	if live {
		return Wait
	}
	return Go
}

func stringValue(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

func utcNow() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05-07:00")
}

// Check returns (verdict, holder) for goal taking resource on topic.
func Check(vault, topic, resource, goal string, liveness func(string) (bool, error)) (string, map[string]any) {
	locks, reason := readLocks(vault, topic)
	if locks == nil {
		return CannotTell, map[string]any{"reason": reason}
	}
	lock, ok := locks.BySlug[resource]
	if !ok {
		return NotDeclared, map[string]any{"resource": resource}
	}
	if !lock.Exclusive {
		return Go, map[string]any{}
	}
	holder := readHolder(vault, topic, resource)
	if len(holder) == 0 {
		return Go, map[string]any{}
	}
	if stringValue(holder["holder_goal"]) == goal {
		return Go, holder
	}
	verdict := heldVerdict(holder, liveness)
	if verdict == CannotTell {
		return CannotTell, holder
	}
	return verdict, holder
}

// Acquire takes the lock for goal, serialized by the per-resource flock.
func Acquire(vault, topic, resource, goal, session string, liveness func(string) (bool, error)) (string, map[string]any) {
	return withLock(vault, topic, resource, func() (string, map[string]any) {
		return acquireLocked(vault, topic, resource, goal, session, liveness)
	})
}

// acquireLocked claims the lock. The claim is atomic: O_CREAT|O_EXCL claims the
// file, so two managers that both read a free lock cannot both win — the loser
// re-reads and sees the winner's holder. A stale holder is removed and retried
// once.
func acquireLocked(vault, topic, resource, goal, session string, liveness func(string) (bool, error)) (string, map[string]any) {
	verdict, holder := Check(vault, topic, resource, goal, liveness)
	if verdict == NotDeclared || verdict == CannotTell {
		return verdict, holder
	}
	if verdict == Wait {
		return "held", holder
	}
	if isNonExclusive(vault, topic, resource) {
		// a non-exclusive resource documents an order, it takes no lock
		return "acquired", map[string]any{}
	}
	path := LockPath(vault, topic, resource)
	//nolint:gosec // matches the Python's makedirs default; the holder dir is under the state root.
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	fresh := map[string]any{
		"holder_goal":    goal,
		"holder_session": session,
		"resource":       resource,
		"topic":          topic,
		"acquired_at":    utcNow(),
	}
	payload, err := marshalHolder(fresh)
	if err != nil {
		return CannotTell, map[string]any{"reason": err.Error()}
	}
	for attempt := 0; attempt < 2; attempt++ {
		if done, outcome, outHolder := tryClaim(vault, topic, resource, goal, session, liveness, path, payload, fresh); done {
			return outcome, outHolder
		}
	}
	return "held", readHolder(vault, topic, resource)
}

func isNonExclusive(vault, topic, resource string) bool {
	locks, _ := readLocks(vault, topic)
	if locks == nil {
		return false
	}
	lock, ok := locks.BySlug[resource]
	return ok && !lock.Exclusive
}

// tryClaim attempts one O_CREAT|O_EXCL claim. done=false means retry the loop
// (a stale or corrupt holder was removed).
func tryClaim(vault, topic, resource, goal, session string, liveness func(string) (bool, error), path string, payload []byte, fresh map[string]any) (bool, string, map[string]any) {
	//nolint:gosec // matches the Python's os.open(path, O_CREAT|O_EXCL|O_WRONLY, 0o644).
	file, openErr := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if openErr != nil {
		return resolveExistingClaim(vault, topic, resource, goal, session, liveness, path)
	}
	_, _ = file.Write(payload)
	_ = file.Close()
	if legacy := legacyLockPath(vault, topic, resource); legacy != "" {
		_ = os.Remove(legacy)
	}
	return true, "acquired", fresh
}

func resolveExistingClaim(vault, topic, resource, goal, session string, liveness func(string) (bool, error), path string) (bool, string, map[string]any) {
	holder := readHolder(vault, topic, resource)
	if len(holder) == 0 {
		// a file exists (O_EXCL failed) yet reads as no holder → corrupt; drop it
		_ = os.Remove(path)
		return false, "", nil
	}
	if stringValue(holder["holder_goal"]) == goal {
		return true, "acquired", refreshHolderSession(vault, topic, resource, holder, session)
	}
	v := heldVerdict(holder, liveness)
	if v == Wait {
		return true, "held", holder
	}
	if v == CannotTell {
		return true, CannotTell, holder
	}
	current := readHolder(vault, topic, resource)
	if !holdersEqual(current, holder) {
		return false, "", nil // changed under us — re-evaluate the claim next loop
	}
	_ = os.Remove(path)
	return false, "", nil
}

// refreshHolderSession updates the same goal's session id so a restarted goal
// manager is the holder.
func refreshHolderSession(vault, topic, resource string, holder map[string]any, session string) map[string]any {
	if stringValue(holder["holder_session"]) == session {
		return holder
	}
	refreshed := map[string]any{}
	for key, value := range holder {
		refreshed[key] = value
	}
	refreshed["holder_session"] = session
	refreshed["acquired_at"] = utcNow()
	_ = writeHolder(vault, topic, resource, refreshed)
	return refreshed
}

func holdersEqual(left, right map[string]any) bool {
	leftJSON, leftErr := json.Marshal(left)
	rightJSON, rightErr := json.Marshal(right)
	if leftErr != nil || rightErr != nil {
		return false
	}
	return bytes.Equal(leftJSON, rightJSON)
}

// Release releases the lock if goal holds it.
func Release(vault, topic, resource, goal string) (string, map[string]any) {
	return withLock(vault, topic, resource, func() (string, map[string]any) {
		holder := readHolder(vault, topic, resource)
		if len(holder) == 0 || stringValue(holder["holder_goal"]) != goal {
			return "not-holder", holder
		}
		// verify identity before unlink so a concurrent re-acquire is not removed
		current := readHolder(vault, topic, resource)
		if !holdersEqual(current, holder) {
			return "not-holder", current
		}
		clearHolder(vault, topic, resource)
		return "released", holder
	})
}

// Show renders every declared resource and its current holder.
func Show(vault, topic string) ([]string, int) {
	locks, reason := readLocks(vault, topic)
	if locks == nil {
		return []string{fmt.Sprintf("cannot-tell: %s", reason)}, 2
	}
	if len(locks.BySlug) == 0 {
		return []string{fmt.Sprintf("no resource locks declared on %s", pyRepr(topic))}, 0
	}
	slugs := append([]string{}, locks.Slugs...)
	sort.Strings(slugs)
	lines := make([]string, 0)
	for _, key := range slugs {
		lines = append(lines, showLock(vault, topic, key, locks.BySlug[key])...)
	}
	return lines, 0
}

func showLock(vault, topic, key string, lock *Lock) []string {
	holder := readHolder(vault, topic, key)
	lines := []string{fmt.Sprintf("resource: %s", lock.Resource)}
	if lock.Exclusive {
		lines = append(lines, "exclusive: yes")
	} else {
		lines = append(lines, "exclusive: no")
	}
	if len(lock.Order) > 0 {
		lines = append(lines, "order: "+strings.Join(lock.Order, " -> "))
	} else {
		lines = append(lines, "order: (none)")
	}
	if len(holder) > 0 && stringValue(holder["holder_goal"]) != "" {
		lines = append(lines, fmt.Sprintf(
			"holder: %s/%s",
			stringValue(holder["holder_goal"]),
			stringValue(holder["holder_session"]),
		))
	} else {
		lines = append(lines, "holder: none")
	}
	return lines
}

// AcquireAll acquires every resource; on a partial failure it releases what was
// taken (no leak).
func AcquireAll(vault, topic string, resources []string, goal, session string, liveness func(string) (bool, error)) (string, map[string]any) {
	taken := make([]string, 0, len(resources))
	for _, resource := range resources {
		verdict, holder := Acquire(vault, topic, resource, goal, session, liveness)
		if verdict == "acquired" {
			taken = append(taken, resource)
			continue
		}
		for _, done := range taken {
			_, _ = Release(vault, topic, done, goal)
		}
		return verdict, holder
	}
	return "acquired", map[string]any{}
}

// ResolveGoal returns (topic, resources, reason) — the resources goal is declared
// on. The declaring topic comes through the ownership resolver and the resources
// whose `Order` names the goal.
func ResolveGoal(vault, goal string, deps Deps) (string, []string, string) {
	declaringTopic := deps.DeclaringTopic
	if declaringTopic == nil {
		declaringTopic = func(vault, goal string) (string, string) {
			return ownership.DeclaringTopic(vault, goal, "")
		}
	}
	topic, reason := declaringTopic(vault, goal)
	if reason != "" {
		return "", []string{}, fmt.Sprintf("declaring topic unreadable: %s", reason)
	}
	if topic == "" {
		// no topic declares the goal → no lock applies (proceed unlocked)
		return "", []string{}, ""
	}
	locks, readReason := readLocks(vault, topic)
	if locks == nil {
		return topic, []string{}, readReason
	}
	want := strings.ToLower(strings.TrimSpace(goal))
	resources := make([]string, 0)
	for _, key := range locks.Slugs {
		if lockNamesGoal(locks.BySlug[key], want) {
			resources = append(resources, key)
		}
	}
	return topic, resources, ""
}

func lockNamesGoal(lock *Lock, want string) bool {
	for _, candidate := range lock.Order {
		if strings.ToLower(strings.TrimSpace(candidate)) == want {
			return true
		}
	}
	return false
}

// targets resolves an explicit resource, or resolves from the goal.
func targets(vault, topic, resource, goal string, deps Deps) (string, []string, string) {
	if topic != "" && resource != "" {
		return topic, []string{slug(resource)}, ""
	}
	if goal == "" {
		return topic, []string{}, "need --topic and --resource, or --goal"
	}
	return ResolveGoal(vault, goal, deps)
}

type args struct {
	vault    string
	topic    string
	resource string
	goal     string
	session  string
	show     bool
	check    bool
	acquire  bool
	release  bool
}

func topUsage() string {
	return "usage: " + programName + " [-h] --vault VAULT [--topic TOPIC]\n" +
		"                        [--resource RESOURCE] [--goal GOAL]\n" +
		"                        [--session SESSION] [--show] [--check] [--acquire]\n" +
		"                        [--release]\n"
}

func topHelp() string {
	return topUsage() +
		"\n" +
		"The topic-page resource lock — declare a shared resource on a topic page, and\n" +
		"let goal\n" +
		"\n" +
		"options:\n" +
		"  -h, --help           show this help message and exit\n" +
		"  --vault VAULT        the vault ROOT path\n" +
		"  --topic TOPIC        the topic page name (optional with --goal)\n" +
		"  --resource RESOURCE  the resource slug (optional with --goal)\n" +
		"  --goal GOAL          the goal claiming the resource; resolves topic+resource\n" +
		"  --session SESSION    the claiming goal manager's session id\n" +
		"  --show               render the declared resources and holders\n" +
		"  --check              may --goal take the resource now?\n" +
		"  --acquire            take the resource for --goal\n" +
		"  --release            release the resource held by --goal\n"
}

// parseArgs reads the flags with argparse's contract.
func parseArgs(argv []string, stdout, stderr io.Writer) (args, int, bool) {
	parsed := args{}
	for i := 0; i < len(argv); i++ {
		arg := argv[i]
		if arg == "-h" || arg == "--help" {
			_, _ = io.WriteString(stdout, topHelp())
			return parsed, 0, true
		}
		consumed, missing := parseValueFlag(&parsed, argv, &i)
		if missing != "" {
			_, _ = io.WriteString(stderr, topUsage())
			fmt.Fprintf(stderr, "%s: error: argument %s: expected one argument\n", programName, missing)
			return parsed, 2, true
		}
		if consumed || parseBoolFlag(&parsed, arg) {
			continue
		}
		_, _ = io.WriteString(stderr, topUsage())
		fmt.Fprintf(stderr, "%s: error: unrecognized arguments: %s\n", programName, arg)
		return parsed, 2, true
	}
	if parsed.vault == "" {
		_, _ = io.WriteString(stderr, topUsage())
		fmt.Fprintf(stderr, "%s: error: the following arguments are required: --vault\n", programName)
		return parsed, 2, true
	}
	return parsed, 0, false
}

func parseValueFlag(parsed *args, argv []string, index *int) (consumed bool, missing string) {
	arg := argv[*index]
	targets := map[string]*string{
		"--vault":    &parsed.vault,
		"--topic":    &parsed.topic,
		"--resource": &parsed.resource,
		"--goal":     &parsed.goal,
		"--session":  &parsed.session,
	}
	for flag, target := range targets {
		if arg == flag {
			if *index+1 >= len(argv) {
				return false, flag
			}
			*index++
			*target = argv[*index]
			return true, ""
		}
		if value, ok := strings.CutPrefix(arg, flag+"="); ok {
			*target = value
			return true, ""
		}
	}
	return false, ""
}

func parseBoolFlag(parsed *args, arg string) bool {
	switch arg {
	case "--show":
		parsed.show = true
	case "--check":
		parsed.check = true
	case "--acquire":
		parsed.acquire = true
	case "--release":
		parsed.release = true
	default:
		return false
	}
	return true
}

// Run is the CLI entry point: `claude-wrapper resource-lock`.
func Run(argv []string, stdout, stderr io.Writer, deps Deps) int {
	parsed, code, handled := parseArgs(argv, stdout, stderr)
	if handled {
		return code
	}
	liveness := livenessFn(deps)
	if parsed.show || (!parsed.check && !parsed.acquire && !parsed.release) {
		return runShow(parsed, stdout, stderr)
	}
	topic, resources, reason := targets(parsed.vault, parsed.topic, parsed.resource, parsed.goal, deps)
	if len(resources) == 0 {
		if reason != "" {
			fmt.Fprintf(stdout, "%s\t%s\n", CannotTell, reason)
			return 2
		}
		fmt.Fprintln(stdout, NotDeclared)
		return 0
	}
	if parsed.check {
		return runCheck(parsed, topic, resources, stdout, liveness)
	}
	if parsed.acquire {
		return runAcquire(parsed, topic, resources, stdout, stderr, liveness)
	}
	return runRelease(parsed, topic, resources, stdout)
}

func runShow(parsed args, stdout, stderr io.Writer) int {
	if parsed.topic == "" {
		fmt.Fprintln(stderr, programName+" --show needs --topic")
		return 2
	}
	lines, exit := Show(parsed.vault, parsed.topic)
	fmt.Fprintln(stdout, strings.Join(lines, "\n"))
	return exit
}

type outcome struct {
	verdict string
	holder  map[string]any
}

func runCheck(parsed args, topic string, resources []string, stdout io.Writer, liveness func(string) (bool, error)) int {
	results := make([]outcome, 0, len(resources))
	for _, resource := range resources {
		verdict, holder := Check(parsed.vault, topic, resource, parsed.goal, liveness)
		results = append(results, outcome{verdict, holder})
	}
	for _, result := range results {
		if result.verdict == Wait {
			fmt.Fprintf(stdout, "%s\t%s\t%s\n", Wait,
				stringValue(result.holder["holder_goal"]), stringValue(result.holder["holder_session"]))
			return 0
		}
	}
	for _, result := range results {
		if result.verdict == CannotTell {
			fmt.Fprintf(stdout, "%s\t%s\n", CannotTell, stringValue(result.holder["reason"]))
			return 2
		}
	}
	for _, result := range results {
		if result.verdict == NotDeclared {
			fmt.Fprintln(stdout, NotDeclared)
			return 0
		}
	}
	fmt.Fprintln(stdout, Go)
	return 0
}

func runAcquire(parsed args, topic string, resources []string, stdout, stderr io.Writer, liveness func(string) (bool, error)) int {
	if parsed.session == "" {
		fmt.Fprintln(stderr, programName+" --acquire needs --session")
		return 2
	}
	verdict, holder := AcquireAll(parsed.vault, topic, resources, parsed.goal, parsed.session, liveness)
	switch verdict {
	case "held":
		fmt.Fprintf(stdout, "held\t%s\t%s\n",
			stringValue(holder["holder_goal"]), stringValue(holder["holder_session"]))
		return 0
	case CannotTell:
		fmt.Fprintf(stdout, "%s\t%s\n", CannotTell, stringValue(holder["reason"]))
		return 2
	case NotDeclared:
		fmt.Fprintln(stdout, NotDeclared)
		return 0
	}
	fmt.Fprintln(stdout, "acquired")
	return 0
}

func runRelease(parsed args, topic string, resources []string, stdout io.Writer) int {
	results := make([]outcome, 0, len(resources))
	for _, resource := range resources {
		verdict, holder := Release(parsed.vault, topic, resource, parsed.goal)
		results = append(results, outcome{verdict, holder})
	}
	for _, result := range results {
		if result.verdict == "not-holder" {
			fmt.Fprintf(stdout, "not-holder\t%s\n", stringValue(result.holder["holder_goal"]))
			return 0
		}
	}
	fmt.Fprintln(stdout, "released")
	return 0
}

// pyRepr renders a string the way Python's repr() does.
func pyRepr(value string) string {
	quote := byte('\'')
	if strings.Contains(value, "'") && !strings.Contains(value, "\"") {
		quote = '"'
	}
	var out strings.Builder
	out.WriteByte(quote)
	for _, char := range value {
		switch char {
		case '\\':
			out.WriteString(`\\`)
		case rune(quote):
			out.WriteByte('\\')
			out.WriteRune(char)
		case '\n':
			out.WriteString(`\n`)
		case '\r':
			out.WriteString(`\r`)
		case '\t':
			out.WriteString(`\t`)
		default:
			out.WriteRune(char)
		}
	}
	out.WriteByte(quote)
	return out.String()
}
