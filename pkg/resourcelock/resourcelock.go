// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package resourcelock is the Go port of `scripts/resource-lock.py` — the
// topic-page resource lock. A holder whose session is not `LIVE` is stale and
// reclaimable; a liveness read that fails is `cannot-tell`, never a stale lock.
package resourcelock

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"io"
	"io/fs"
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

// Locks is the parsed `# Resource Locks` section; Slugs keeps document order.
type Locks struct {
	BySlug map[string]*Lock
	Slugs  []string
}

// Deps are the injectable seams. A nil field uses the production default.
type Deps struct {
	// SessionVerdict returns the liveness word (LIVE / ABSENT / UNKNOWN /
	// AMBIGUOUS / MALFORMED) for a session. nil uses the in-process oracle.
	SessionVerdict func(ctx context.Context, sessionID string) (string, error)
	// DeclaringTopic resolves a goal's declaring topic. nil uses ownership.DeclaringTopic.
	DeclaringTopic func(vault, goal string) (string, string)
}

// expandUser expands a leading `~/` against the home directory (os.path.expanduser).
func expandUser(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(path, "~"))
		}
	}
	return path
}

// slug is Python's `re.sub(r"[^a-z0-9]+", "-", value.lower()).strip("-")`.
func slug(value string) string {
	return strings.Trim(slugRe.ReplaceAllString(strings.ToLower(value), "-"), "-")
}

// StateDir is RESOURCE_LOCK_DIR or `$XDG_STATE_HOME/claude-supervisor/resource-locks`.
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
	return filepath.Join(StateDir(), slug(filepath.Base(realpath(vault))), slug(topic), slug(resource)+".json")
}

// legacyLockPath is the pre-move lock path fallback; empty under a RESOURCE_LOCK_DIR override.
func legacyLockPath(vault, topic, resource string) string {
	if os.Getenv("RESOURCE_LOCK_DIR") != "" {
		return ""
	}
	legacyDir := expandUser("~/.claude/state/resource-locks")
	if legacyDir == StateDir() {
		return ""
	}
	return filepath.Join(legacyDir, slug(filepath.Base(realpath(vault))), slug(topic), slug(resource)+".json")
}

// withLock serializes acquire/release for one resource with an exclusive file lock.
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
func defaultSessionVerdict() func(ctx context.Context, sessionID string) (string, error) {
	return pkg.NewInProcessSessionLivenessProbe(
		pkg.DefaultOracleProbeSources("", libtime.NewCurrentDateTime()),
	)
}

// livenessFn returns true when LIVE, false when ABSENT, and an error otherwise.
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

// topicPagePath is the topic page by exact basename under the vault's topics folders, or "".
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
	if p.inSection && p.current != nil {
		p.body(line)
	}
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
	if !p.inOrder {
		return
	}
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

// ParseLocks reads the `# Resource Locks` section into a slug-keyed map (empty when absent).
func ParseLocks(text string) *Locks {
	parser := &lockParser{locks: &Locks{BySlug: map[string]*Lock{}}}
	for _, raw := range strings.Split(text, "\n") {
		parser.line(raw)
	}
	return parser.locks
}

// readLocks returns (locks, reason): the parsed section, or nil with why it could not be read.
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

// readHolder reads the holder record, falling back to the legacy lock path.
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

// marshalHolder renders the holder the way `json.dump(holder, indent=2, sort_keys=True)` does.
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
	for _, path := range []string{LockPath(vault, topic, resource), legacyLockPath(vault, topic, resource)} {
		if path == "" {
			continue
		}
		if err := os.Remove(path); err != nil && !stderrors.Is(err, os.ErrNotExist) {
			_ = err
		}
	}
}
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

// acquireLocked claims the lock atomically via O_CREAT|O_EXCL; a stale holder is removed and retried once.
func acquireLocked(vault, topic, resource, goal, session string, liveness func(string) (bool, error)) (string, map[string]any) {
	verdict, holder := Check(vault, topic, resource, goal, liveness)
	if verdict == NotDeclared || verdict == CannotTell {
		return verdict, holder
	}
	if verdict == Wait {
		return "held", holder
	}
	if locks, _ := readLocks(vault, topic); locks != nil {
		if lock, ok := locks.BySlug[resource]; ok && !lock.Exclusive {
			return "acquired", map[string]any{} // documents an order, takes no lock
		}
	}
	path := LockPath(vault, topic, resource)
	//nolint:gosec // matches the Python's makedirs default; the holder dir is under the state root.
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	fresh := map[string]any{
		"holder_goal": goal, "holder_session": session, "resource": resource,
		"topic": topic, "acquired_at": utcNow(),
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
func tryClaim(vault, topic, resource, goal, session string, liveness func(string) (bool, error), path string, payload []byte, fresh map[string]any) (bool, string, map[string]any) {
	//nolint:gosec // matches the Python's os.open(path, O_CREAT|O_EXCL|O_WRONLY, 0o644).
	file, openErr := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if openErr != nil {
		if stderrors.Is(openErr, fs.ErrExist) {
			return resolveExistingClaim(vault, topic, resource, goal, session, liveness, path)
		}
		return true, CannotTell, map[string]any{"reason": openErr.Error()}
	}
	if _, err := file.Write(payload); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return true, CannotTell, map[string]any{"reason": err.Error()}
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return true, CannotTell, map[string]any{"reason": err.Error()}
	}
	if legacy := legacyLockPath(vault, topic, resource); legacy != "" {
		_ = os.Remove(legacy)
	}
	return true, "acquired", fresh
}
func resolveExistingClaim(vault, topic, resource, goal, session string, liveness func(string) (bool, error), path string) (bool, string, map[string]any) {
	holder := readHolder(vault, topic, resource)
	if len(holder) == 0 {
		_ = os.Remove(path) // a file exists yet reads as no holder → corrupt; drop it
		return false, "", nil
	}
	if stringValue(holder["holder_goal"]) == goal {
		if stringValue(holder["holder_session"]) == session {
			return true, "acquired", holder
		}
		refreshed := map[string]any{}
		for key, value := range holder {
			refreshed[key] = value
		}
		refreshed["holder_session"] = session
		refreshed["acquired_at"] = utcNow()
		if err := writeHolder(vault, topic, resource, refreshed); err != nil {
			return true, CannotTell, map[string]any{"reason": err.Error()}
		}
		return true, "acquired", refreshed
	}
	v := heldVerdict(holder, liveness)
	if v == Wait {
		return true, "held", holder
	}
	if v == CannotTell {
		return true, CannotTell, holder
	}
	if !holdersEqual(readHolder(vault, topic, resource), holder) {
		return false, "", nil // changed under us — re-evaluate the claim next loop
	}
	_ = os.Remove(path)
	return false, "", nil
}
func holdersEqual(left, right map[string]any) bool {
	leftJSON, leftErr := json.Marshal(left)
	rightJSON, rightErr := json.Marshal(right)
	return leftErr == nil && rightErr == nil && bytes.Equal(leftJSON, rightJSON)
}

// Release releases the lock if goal holds it.
func Release(vault, topic, resource, goal string) (string, map[string]any) {
	return withLock(vault, topic, resource, func() (string, map[string]any) {
		holder := readHolder(vault, topic, resource)
		if len(holder) == 0 || stringValue(holder["holder_goal"]) != goal {
			return "not-holder", holder
		}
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
		lines = append(lines, fmt.Sprintf("holder: %s/%s", stringValue(holder["holder_goal"]), stringValue(holder["holder_session"])))
	} else {
		lines = append(lines, "holder: none")
	}
	return lines
}

// AcquireAll acquires every resource; a partial failure releases what was taken.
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

// ResolveGoal returns (topic, resources, reason) via the ownership resolver.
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
		return "", []string{}, "" // no declaring topic → no lock applies (proceed unlocked)
	}
	locks, readReason := readLocks(vault, topic)
	if locks == nil {
		return topic, []string{}, readReason
	}
	want := strings.ToLower(strings.TrimSpace(goal))
	resources := make([]string, 0)
	for _, key := range locks.Slugs {
		for _, candidate := range locks.BySlug[key].Order {
			if strings.ToLower(strings.TrimSpace(candidate)) == want {
				resources = append(resources, key)
				break
			}
		}
	}
	return topic, resources, ""
}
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
	vault, topic, resource, goal, session string
	show, check, acquire, release         bool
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
		if consumed {
			continue
		}
		if flagBool(&parsed, arg) {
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
		"--vault": &parsed.vault, "--topic": &parsed.topic, "--resource": &parsed.resource,
		"--goal": &parsed.goal, "--session": &parsed.session,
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
func flagBool(parsed *args, arg string) bool {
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
		if result.verdict == CannotTell {
			fmt.Fprintf(stdout, "%s\t%s\n", CannotTell, stringValue(result.holder["reason"]))
			return 2
		}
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
