// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package answertier resolves the manager tier a headless worker's park must be
// answered by. It is the Go home of `scripts/answer-tier.py`.
//
// The tiers:
//
//	goal        — the worker's goal manager
//	topic       — the topic that declares the worker's goal
//	spawner     — the manager whose spawn ledger row opened a worker with no task file
//	fleet       — the Fleet Manager, when no tier above is live
//	cannot-tell — the tier could not be resolved
//
// One JSON object on stdout:
//
//	{"allowed": bool, "expected": "<session id or ''>", "tier": "<tier>",
//	 "answerer": "<session id>", "reason": "<why>"}
//
// Exit 0 when the answerer IS the expected tier, 1 when it is not (or the tier
// cannot be resolved), 2 on a malformed call.
//
// ⚠️ **It reuses the ladder; it does not build a second one.** The chain is
// `pkg.KeeperDetail` (goal manager → declaring topic → fleet, stopping at the
// first live rung) over `fleetboard.VaultIndex` — the same resolver the ownership
// verdict and the board already read.
//
// ⚠️ **`cannot-tell` is never folded into `fleet`.** A tier that could not be read
// is not an absent one; reporting it as `fleet` would hand the park to the fleet
// manager over a goal manager that may be live.
//
// ⚠️ **The spawn ledger is read only where the vault cannot answer.** A worker with
// no task file has no goal and no topic by construction, so the ladder falls
// straight to fleet. The read sits INSIDE `worker not in meta` on purpose: above
// it, a fleet manager that happened to spawn a worker would outrank that worker's
// own goal manager.
package answertier

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
	"github.com/bborbe/claude-supervisor/pkg/fleetsessions"
	"github.com/bborbe/claude-supervisor/pkg/ownership"
	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
)

// Tier values the resolver answers with.
const (
	// TierGoal is the worker's goal manager.
	TierGoal = "goal"
	// TierTopic is the topic that declares the worker's goal (or the task's own topic).
	TierTopic = "topic"
	// TierSpawner is the manager whose spawn ledger row opened a worker with no task file.
	TierSpawner = "spawner"
	// TierFleet is the Fleet Manager, the fallback when no tier above is live.
	TierFleet = "fleet"
	// TierCannotTell is the tier value when the chain could not be resolved.
	TierCannotTell = "cannot-tell"
)

// Verdict is the JSON object the caller prints, and the exit code that goes with it.
// Field order matches the Python dict order.
type Verdict struct {
	Allowed  bool   `json:"allowed"`
	Expected string `json:"expected"`
	Tier     string `json:"tier"`
	Answerer string `json:"answerer"`
	Reason   string `json:"reason"`
}

// Inputs are the injectable data `Resolve` reads. A nil function field means the
// corresponding live reader is used; a nil `Roots` slice means the live vault roots.
//
// The ledger and liveness are functions rather than values so a caller can express
// the three distinct answers the Python sentinel carries: an unreadable ledger
// (`func` returning nil) falls to fleet, a read-empty ledger (returning `{}`) has no
// row, and a nil function reads the ledger live.
type Inputs struct {
	// TaskIndex returns the session → task index. nil reads
	// fleetsessions.BuildTaskIndexChecked. It carries no read-failure signal; a
	// daemon that can report one sets TaskIndexChecked instead.
	TaskIndex func(context.Context) fleetsessions.Index
	// TaskIndexChecked returns the session → task index and a non-empty
	// read-failure reason when the listing was incomplete or a page could not be
	// read. When set it is preferred over TaskIndex, so the checked path the
	// daemon wires for TaskOf is used for the whole-index lookups too.
	TaskIndexChecked func(context.Context) (fleetsessions.Index, string)
	// TaskOf returns one session's task page reference (title and absolute
	// path), whether the session has a task page, and a non-empty read-failure
	// reason when the task index could not be read completely. A read failure
	// is cannot-tell, never "no task page". nil falls back to the TaskIndex
	// lookup. Set by the daemon, which answers a worker's own page from the
	// flagged tick's shared index snapshot and falls back to the cached walk on
	// a miss.
	TaskOf func(context.Context, string) (fleetsessions.TaskRef, bool, string)
	// Roots are the vault roots. nil reads every directory under OBSIDIAN_DIR.
	Roots []string
	// IndexFor returns the vault index for one vault root. nil reads
	// fleetboard.VaultIndexFromLiveVaultAPI(ctx, []string{vault}).
	IndexFor func(ctx context.Context, vault string) *fleetboard.VaultIndex
	// Ledger returns the spawn ledger; a nil SpawnLedger means it was unreadable.
	// nil function reads the ledger live.
	Ledger func(context.Context) pkg.SpawnLedger
	// Liveness returns session id → (alive is true). Only true counts; false and
	// unknown both fall to fleet. nil function reads the session registry live.
	Liveness func(context.Context) map[string]bool
	// Probes are the ownership probes. A zero value uses pkg.DefaultOwnershipProbes.
	Probes pkg.OwnershipProbes
}

// MainDeps are the entry point's seams.
type MainDeps struct {
	Stdout   io.Writer
	Stderr   io.Writer
	Context  context.Context
	Registry func() (fleetboard.Registry, bool)
	Inputs   Inputs
}

// Main runs the answer-tier resolver.
//
// Exit 0 when the answerer is the expected tier, 1 when it is not (or the tier
// cannot be resolved), 2 on a malformed call.
func Main(argv []string, deps MainDeps) int {
	worker, answerer, code := parseArgs(argv, deps.Stderr, deps.Stdout)
	if code >= 0 {
		return code
	}
	if strings.TrimSpace(worker) == "" || strings.TrimSpace(answerer) == "" {
		fmt.Fprintln(deps.Stderr, "answer-tier: --worker and --answerer must be non-empty")
		return 2
	}
	registry, ok := deps.Registry()
	if !ok {
		// An unreadable registry cannot prove the fleet is empty; it is cannot-tell.
		writeVerdict(deps.Stdout, Verdict{
			Allowed:  false,
			Expected: "",
			Tier:     TierCannotTell,
			Answerer: answerer,
			Reason:   "the session registry could not be read",
		})
		return 1
	}
	ctx := deps.Context
	if ctx == nil {
		ctx = context.Background()
	}
	verdict, exitCode := VerdictOf(ctx, worker, answerer, registry, deps.Inputs)
	writeVerdict(deps.Stdout, verdict)
	return exitCode
}

// parseArgs mirrors the Python argparse surface: `--worker` and `--answerer`,
// required, accepting both `--flag value` and `--flag=value`. It returns
// code >= 0 when the call should exit immediately (usage error or help).
func parseArgs(argv []string, stderr, stdout io.Writer) (worker, answerer string, code int) {
	var haveWorker, haveAnswerer bool
	for index := 0; index < len(argv); index++ {
		arg := argv[index]
		switch {
		case arg == "-h" || arg == "--help":
			fmt.Fprintln(stdout, "usage: answer-tier --worker WORKER --answerer ANSWERER")
			return "", "", 0
		case arg == "--worker" || strings.HasPrefix(arg, "--worker="):
			value, next, ok := flagValue(argv, index, "--worker")
			if !ok {
				fmt.Fprintf(stderr, "answer-tier: error: argument --worker: expected one argument\n")
				return "", "", 2
			}
			worker = value
			haveWorker = true
			index = next
		case arg == "--answerer" || strings.HasPrefix(arg, "--answerer="):
			value, next, ok := flagValue(argv, index, "--answerer")
			if !ok {
				fmt.Fprintf(stderr, "answer-tier: error: argument --answerer: expected one argument\n")
				return "", "", 2
			}
			answerer = value
			haveAnswerer = true
			index = next
		default:
			fmt.Fprintf(stderr, "answer-tier: error: unrecognized arguments: %s\n", arg)
			return "", "", 2
		}
	}
	if !haveWorker || !haveAnswerer {
		missing := []string{}
		if !haveWorker {
			missing = append(missing, "--worker")
		}
		if !haveAnswerer {
			missing = append(missing, "--answerer")
		}
		fmt.Fprintf(stderr, "answer-tier: error: the following arguments are required: %s\n",
			strings.Join(missing, ", "))
		return "", "", 2
	}
	return worker, answerer, -1
}

// flagValue returns the value for one flag at index, and the index of its value.
func flagValue(argv []string, index int, name string) (value string, next int, ok bool) {
	arg := argv[index]
	if strings.HasPrefix(arg, name+"=") {
		return strings.TrimPrefix(arg, name+"="), index, true
	}
	if index+1 >= len(argv) || strings.HasPrefix(argv[index+1], "--") {
		return "", index, false
	}
	return argv[index+1], index + 1, true
}

// pythonJSONString renders one string the way Python's `json.dumps` does with
// its default `ensure_ascii=True`: printable ASCII stays literal, every other
// rune is a `\uXXXX` escape (a surrogate pair above U+FFFF).
func pythonJSONString(value string) string {
	var out strings.Builder
	out.WriteByte('"')
	for _, r := range value {
		switch r {
		case '"':
			out.WriteString(`\"`)
		case '\\':
			out.WriteString(`\\`)
		case '\b':
			out.WriteString(`\b`)
		case '\f':
			out.WriteString(`\f`)
		case '\n':
			out.WriteString(`\n`)
		case '\r':
			out.WriteString(`\r`)
		case '\t':
			out.WriteString(`\t`)
		default:
			switch {
			case r >= 0x20 && r <= 0x7e:
				out.WriteRune(r)
			case r <= 0xffff:
				fmt.Fprintf(&out, `\u%04x`, r)
			default:
				r -= 0x10000
				fmt.Fprintf(&out, `\u%04x\u%04x`, 0xd800+(r>>10), 0xdc00+(r&0x3ff))
			}
		}
	}
	out.WriteByte('"')
	return out.String()
}

// writeVerdict prints one JSON line to stdout, byte-identical to the Python
// `json.dumps` output (spaced separators, `ensure_ascii=True`).
func writeVerdict(stdout io.Writer, verdict Verdict) {
	fmt.Fprintf(stdout,
		`{"allowed": %t, "expected": %s, "tier": %s, "answerer": %s, "reason": %s}`+"\n",
		verdict.Allowed,
		pythonJSONString(verdict.Expected),
		pythonJSONString(verdict.Tier),
		pythonJSONString(verdict.Answerer),
		pythonJSONString(verdict.Reason),
	)
}

// VerdictOf resolves the tier and returns the JSON object the caller prints, and
// the exit code that goes with it.
func VerdictOf(
	ctx context.Context,
	worker string,
	answerer string,
	registry fleetboard.Registry,
	inputs Inputs,
) (Verdict, int) {
	tier, expected, reason := Resolve(ctx, worker, registry, inputs)
	allowed := expected != "" && answerer == expected
	code := 1
	if allowed {
		code = 0
	}
	return Verdict{
		Allowed:  allowed,
		Expected: expected,
		Tier:     tier,
		Answerer: answerer,
		Reason:   reason,
	}, code
}

// Resolve returns `(tier, expected_session_id, reason)` for one worker.
//
// The task index, vault roots, vault index, spawn ledger and liveness map are
// injectable so a test can drive this without a live fleet. When they are omitted
// the live readers are used; a ledger function returning nil means the ledger
// could not be read, and falls to fleet rather than to a live read.
func Resolve(
	ctx context.Context,
	worker string,
	registry fleetboard.Registry,
	inputs Inputs,
) (tier, expected, reason string) {
	// A probe whose deadline already expired cannot resolve the tier: an
	// interrupted read would answer from partial state, and a confident tier
	// from it would be read as a mismatch and refuse the legitimate answerer.
	if ctx.Err() != nil {
		return TierCannotTell, "", "the answer-tier probe was cut short by the probe deadline"
	}
	task, found, taskFailure := taskOf(ctx, worker, inputs)
	if taskFailure != "" {
		// A partial or cut-short task index is not "no task page": folding it into
		// the unanchored ladder would answer fleet for a worker whose owner could
		// not be read.
		return TierCannotTell, "", taskFailure
	}
	if !found {
		// A task page that lost its claude_session_id is invisible to the index.
		// Before treating the worker as unanchored, check whether its registry name
		// still names a task page: a page that exists without the stamp is a
		// partial owner read, never a fleet-owned worker.
		if reason, ok := unstampedTaskPage(ctx, worker, registry, inputs); ok {
			return TierCannotTell, "", reason
		}
		return unanchoredTier(ctx, worker, registry, inputs)
	}
	vault := VaultRootFor(task.Path, rootsOf(inputs))
	if vault == "" {
		return TierCannotTell, "", "the worker's task file is outside every vault"
	}
	vaultIndex := vaultIndexFor(ctx, inputs, vault)
	if vaultIndex == nil {
		// An unreadable vault index is not "no goals or topics": folding it into the
		// fleet rung would answer `fleet` for a worker an unreadable tier may own.
		return TierCannotTell, "", "the vault index could not be read"
	}
	title := task.Title
	goals := vaultIndex.GoalsOf(title)
	managedBy, _ := vaultIndex.ManagedByOf(title)
	taskTopics := vaultIndex.TopicsOfTask(title)
	// Tier 1 — the task's own `managed_by`, which may name a goal OR a topic. It is
	// resolved first and by its own kind; a topic-valued `managed_by` must reach its
	// topic manager, not be read as a goal name and fall through.
	if managedBy != "" {
		kind, managedOwn := ManagedByOwner(ctx, inputs.Probes, vault, vaultIndex, managedBy)
		if managedOwn != nil && managedOwn.IsOwner() {
			return kind, managedOwn.SessionID, fmt.Sprintf(
				"the %s manager owns '%s' via managed_by", kind, title)
		}
		if managedOwn != nil && managedOwn.IsCannotTell() {
			return TierCannotTell, "", fmt.Sprintf(
				"the managed_by %s rung is undecidable: %s", kind, managedOwn.Reason)
		}
		if managedSubjectKind, managedSubjectTitle, ok := vaultIndex.Subject(managedBy); ok {
			noSession, failure := pkg.PageRecordsNoSession(
				ctx, inputs.Probes, vault, managedSubjectTitle, managedSubjectKind, "",
			)
			if failure != "" {
				return TierCannotTell, "", failure
			}
			if noSession {
				return TierCannotTell, "", fmt.Sprintf(
					"the managed_by %s %q records no session in the vault-api index, so its owner could not be read",
					managedSubjectKind, managedSubjectTitle)
			}
		}
	}
	// Tiers 2-4 — the goal chain, then the task's own topic, then the fleet.
	tier, own, fell := pkg.KeeperDetail(ctx, inputs.Probes, vault, goals, taskTopics, "", "")
	if own != nil && own.IsOwner() {
		return tier, own.SessionID, fmt.Sprintf("the %s manager owns '%s'", tier, title)
	}
	if own != nil && own.IsCannotTell() {
		return TierCannotTell, "", fmt.Sprintf(
			"the %s rung is undecidable: %s", tier, own.Reason)
	}
	// A rung whose page exists but whose vault-api row records no session id is a
	// partial owner read: it must resolve to cannot-tell, never fall through to
	// the fleet. Goal rungs come from the walk just done (KeeperDetail's fell
	// list), so only the topic rungs are read again.
	for _, f := range fell {
		if f.Own.Reason == "no-session" && !strings.HasPrefix(f.Own.Detail, "no page for ") {
			return TierCannotTell, "", fmt.Sprintf(
				"the goal page %q records no session in the vault-api index, so its owner could not be read",
				f.Goal)
		}
	}
	subject, branch, noSession, noSessionFailure := pkg.NoSessionTopicKeeper(
		ctx, inputs.Probes, vault, goals, taskTopics, "",
	)
	if noSessionFailure != "" {
		return TierCannotTell, "", noSessionFailure
	}
	if noSession {
		return TierCannotTell, "", fmt.Sprintf(
			"the %s page %q records no session in the vault-api index, so its owner could not be read",
			branch, subject)
	}
	sid := FleetManagerSessionLive(registry, livenessOf(ctx, inputs))
	if sid == "" {
		return TierCannotTell, "",
			"no goal or topic manager keeps the worker and no live Fleet Manager is registered"
	}
	return TierFleet, sid, fmt.Sprintf("no goal or topic manager keeps '%s'", title)
}

// unstampedTaskPage reports whether the worker's registry name matches a task
// page in any vault that records NO claude_session_id. Every vault is scanned: an
// unstamped same-title page in ANY vault yields cannot-tell, never fleet, even
// when an earlier vault's same-title page is stamped. Only when every same-title
// page found is stamped by another session — a freshly spawned worker whose page
// still names its predecessor — or no page is found at all is the worker
// unanchored, and the spawner ladder applies.
func unstampedTaskPage(
	ctx context.Context,
	worker string,
	registry fleetboard.Registry,
	inputs Inputs,
) (string, bool) {
	entry, ok := registry[worker]
	name := strings.TrimSpace(entry.Name)
	if !ok || name == "" {
		return "", false
	}
	for _, vault := range rootsOf(inputs) {
		if ctx.Err() != nil {
			return "the answer-tier probe was cut short by the probe deadline", true
		}
		index := vaultIndexFor(ctx, inputs, vault)
		if index == nil {
			return "the vault index could not be read", true
		}
		title, relPath, found := index.TaskTitleFor(name)
		if !found {
			continue
		}
		taskIndex, failure := taskIndexOf(ctx, inputs)
		if failure != "" {
			return failure, true
		}
		pageDir := ""
		if relPath != "" {
			pageDir = filepath.Dir(filepath.Join(vault, filepath.FromSlash(relPath)))
		} else if path, why := ownership.Locate(vault, title, "task", ""); why == "" && path != "" {
			// A vault-api index built without task paths still names the page: locate
			// it on disk so a predecessor-stamped page is not misread as unstamped.
			pageDir = filepath.Dir(path)
		}
		if taskIndex.TitleStampedIn(title, pageDir) {
			// The page in THIS task directory carries a session id (a predecessor's):
			// the worker is a fresh spawn with no stamp of its own yet, not a page
			// whose owner was lost. Keep scanning the remaining vaults — an unstamped
			// same-title page in another vault must still yield cannot-tell.
			continue
		}
		return fmt.Sprintf(
			"the worker's task page %q records no claude_session_id, so its owner could not be read",
			title,
		), true
	}
	return "", false
}

// VaultRootFor returns the deepest vault root path sits under, or "".
//
// A task file's path names the vault it lives in; the ownership resolver needs the
// vault ROOT, and goal titles are not namespaced across vaults, so reading the
// wrong root would resolve a same-titled goal in another vault.
func VaultRootFor(path string, roots []string) string {
	best := ""
	for _, root := range roots {
		if path == root || strings.HasPrefix(path, root+string(os.PathSeparator)) {
			if len(root) > len(best) {
				best = root
			}
		}
	}
	return best
}

// FleetManagerSession returns the session id whose registry name is the Fleet
// Manager root, or "".
func FleetManagerSession(registry fleetboard.Registry) string {
	ids := make([]string, 0, len(registry))
	for sid := range registry {
		ids = append(ids, sid)
	}
	sort.Strings(ids)
	for _, sid := range ids {
		if strings.TrimSpace(registry[sid].Name) == fleetboard.RootName {
			return sid
		}
	}
	return ""
}

// FleetManagerSessionLive returns the session id of a LIVE Fleet Manager.
//
// A dead registration must not hide a live one: when several registry entries
// carry the Fleet Manager name, a live one wins (sorted id order, for
// determinism). When liveness carries evidence about any Fleet-Manager-named
// session and none of them is live, it returns "" — a dead Fleet Manager is not
// an answerer. When liveness carries no evidence about them (nil or empty map,
// or none of the named ids listed), it falls back to FleetManagerSession.
func FleetManagerSessionLive(
	registry fleetboard.Registry,
	liveness map[string]bool,
) string {
	ids := make([]string, 0, len(registry))
	for sid, entry := range registry {
		if strings.TrimSpace(entry.Name) == fleetboard.RootName {
			ids = append(ids, sid)
		}
	}
	if len(ids) == 0 {
		return ""
	}
	sort.Strings(ids)
	evidence := false
	for _, sid := range ids {
		live, listed := liveness[sid]
		if !listed {
			continue
		}
		evidence = true
		if live {
			return sid
		}
	}
	if evidence {
		return ""
	}
	return ids[0]
}

// SpawnerSession returns the live manager that spawned worker, from the ledger, or "".
//
// ⚠️ **Liveness comes from the session identity reader, never from the ledger row
// and never from bare registry membership.** The row's own status is not a liveness
// source, and the registry row set keeps every entry, stale ones included — a
// membership test would read a crashed spawner as live. Only alive=true counts;
// false and unknown both fall to fleet.
//
// ⚠️ **Every unknown is "", so the caller falls to fleet.** An unreadable ledger, a
// missing row, a row with no spawner under either spelling, a dead spawner, and a
// spawner whose liveness cannot be proven are all "".
func SpawnerSession(worker string, liveness map[string]bool, ledger pkg.SpawnLedger) string {
	if len(ledger) == 0 {
		return ""
	}
	spawner := pkg.SpawnerOf(ledger[worker])
	if spawner == "" {
		return ""
	}
	if !liveness[spawner] {
		return ""
	}
	return spawner
}

// ManagedByOwner returns `(kind, Ownership)` for a task's `managed_by` subject, or
// `("", nil)` when the subject names no page.
//
// ⚠️ **`managed_by` may name a goal OR a topic.** It is tier 1, so it is resolved
// BEFORE the goal chain, and its kind decides which page is read: a topic-valued
// `managed_by` passed into the goal slot would read the wrong page and fall through
// to cannot-tell/fleet, refusing the true topic manager's answer.
func ManagedByOwner(
	ctx context.Context,
	probes pkg.OwnershipProbes,
	vault string,
	index *fleetboard.VaultIndex,
	managedBy string,
) (string, *pkg.Ownership) {
	if index == nil || managedBy == "" {
		return "", nil
	}
	kind, title, ok := index.Subject(managedBy)
	if !ok {
		return "", nil
	}
	own := pkg.OfSubject(ctx, probes, vault, title, kind, "", "")
	return kind, &own
}

// DefaultVaultRoots returns every vault directory under OBSIDIAN_DIR.
//
// ⚠️ It mirrors fleetboard's vaultRoots, which is unexported, so the copy lives
// here rather than importing it.
func DefaultVaultRoots() []string {
	root := os.Getenv("OBSIDIAN_DIR")
	if root == "" {
		root = "~/vaults"
	}
	root = expandHome(root)
	entries, err := os.ReadDir(root)
	if err != nil {
		return []string{}
	}
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			out = append(out, filepath.Join(root, entry.Name()))
		}
	}
	return out
}

// unanchoredTier resolves the tier for a worker with no task page.
//
// No task file: no goal and no topic name it. The spawn ledger is the one edge
// that still answers who opened it — a freshly spawned worker hits this branch
// while its task page still names its predecessor.
func unanchoredTier(
	ctx context.Context,
	worker string,
	registry fleetboard.Registry,
	inputs Inputs,
) (tier, expected, reason string) {
	rows := ledgerOf(ctx, inputs)
	// A ledger read cut short by the probe deadline is a READ FAILURE, not an
	// empty ledger: falling through to fleet here would hand the park to the
	// Fleet Manager over a live goal manager and refuse the legitimate answerer.
	if ctx.Err() != nil {
		return TierCannotTell, "", "the spawn ledger read was cut short by the probe deadline"
	}
	// Read liveness only when the ledger actually carries rows: an empty or
	// unreadable ledger answers fleet without a second store to consult.
	spawner := ""
	if len(rows) > 0 {
		spawner = SpawnerSession(worker, livenessOf(ctx, inputs), rows)
	}
	if spawner != "" {
		return TierSpawner, spawner, fmt.Sprintf(
			"the worker has no task file, but the spawn ledger names %s as the manager that opened it",
			spawner,
		)
	}
	// No ledger row, no spawner on the row, an unreadable ledger, or a dead
	// spawner: the fleet owns it, exactly as before the ledger was read.
	sid := FleetManagerSessionLive(registry, livenessOf(ctx, inputs))
	if sid == "" {
		return TierCannotTell, "", "the worker has no task file and no Fleet Manager is registered"
	}
	return TierFleet, sid, "the worker has no task file, so no goal or topic owns it"
}

// taskOf returns the worker's task page reference: the injected single-session
// lookup when set, else the whole-index lookup. A non-empty failure reason means
// the task index could not be read completely.
func taskOf(
	ctx context.Context,
	sessionID string,
	inputs Inputs,
) (fleetsessions.TaskRef, bool, string) {
	if inputs.TaskOf != nil {
		return inputs.TaskOf(ctx, sessionID)
	}
	index, failure := taskIndexOf(ctx, inputs)
	if failure != "" {
		return fleetsessions.TaskRef{}, false, failure
	}
	meta, ok := index.Meta[sessionID]
	return fleetsessions.TaskRef{Title: meta.Title, Path: meta.Path}, ok, ""
}

// taskIndexOf returns the injected task index, or the live one with its
// read-failure report.
func taskIndexOf(ctx context.Context, inputs Inputs) (fleetsessions.Index, string) {
	if inputs.TaskIndexChecked != nil {
		return inputs.TaskIndexChecked(ctx)
	}
	if inputs.TaskIndex != nil {
		return inputs.TaskIndex(ctx), ""
	}
	return fleetsessions.BuildTaskIndexChecked(ctx, fleetsessions.Config{})
}

// rootsOf returns the injected roots, or the live vault roots.
func rootsOf(inputs Inputs) []string {
	if inputs.Roots != nil {
		return inputs.Roots
	}
	return DefaultVaultRoots()
}

// vaultIndexFor returns the injected vault index, or the one read from vault.
// nil is an unreadable index (outage or cancelled ctx), which the caller turns
// into cannot-tell rather than an empty index.
func vaultIndexFor(ctx context.Context, inputs Inputs, vault string) *fleetboard.VaultIndex {
	if inputs.IndexFor != nil {
		return inputs.IndexFor(ctx, vault)
	}
	return fleetboard.VaultIndexFromLiveVaultAPI(ctx, []string{vault})
}

// ledgerOf returns the injected ledger, or the live one.
//
// ⚠️ The env lookup mirrors main's spawnLedgerEndpoint, which is unexported in
// package main and cannot be imported from here.
func ledgerOf(ctx context.Context, inputs Inputs) pkg.SpawnLedger {
	if inputs.Ledger != nil {
		return inputs.Ledger(ctx)
	}
	return pkg.ReadSpawnLedgerContext(
		ctx,
		os.Getenv("ATTENTION_STORE_URL"),
		pkg.SpawnLedgerDefaultTimeout,
		io.Discard,
		nil,
	)
}

// livenessOf returns the injected liveness map, or the live session registry's
// alive-is-true set.
func livenessOf(ctx context.Context, inputs Inputs) map[string]bool {
	if inputs.Liveness != nil {
		return inputs.Liveness(ctx)
	}
	entries, ok := sessionidentity.NewRegistry("").Read()
	if !ok {
		return nil
	}
	out := make(map[string]bool, len(entries))
	for sid, entry := range entries {
		out[sid] = entry.Alive != nil && *entry.Alive
	}
	return out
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
