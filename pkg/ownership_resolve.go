// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

// This file ports the resolution layer of `scripts/owner.py`: `registration`,
// `of_session` and `of_page`. The pure verdict table (`VerdictOf`) already lives
// in `pkg/ownership_verdict.go`; the probes already exist as
// `NewSessionLivenessProbe` and `NewLoopStateProbe`. What was missing is the
// join: read a session's own registration, then combine its liveness with its
// subject's loop into one `Ownership`.
//
// ⚠️ **`cannot-tell` never collapses into `not-owner`.** `not-owner` is what
// licenses a caller to hand the subject to another keeper, so answering it on a
// failed read licenses a SECOND writer on a subject whose first is merely
// unmeasurable. Every branch below preserves that direction.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg/ownership"
)

// Ownership is the Go mirror of owner.py's frozen `Ownership` dataclass: one
// answer, why, and the two facts it was built from.
type Ownership struct {
	Verdict   string
	Reason    string
	Session   string
	Loop      string
	SessionID string
	Detail    string
}

// IsOwner reports whether this answer is a definite owner.
func (o Ownership) IsOwner() bool { return o.Verdict == OwnershipOwner }

// IsCannotTell reports whether the probe could not decide (or the loop says the
// manager is deliberately not running). It is never a synonym for not-owner.
func (o Ownership) IsCannotTell() bool { return o.Verdict == OwnershipCannotTell }

// Describe renders "session <word>, loop <word>", the two facts in one phrase.
func (o Ownership) Describe() string {
	return fmt.Sprintf("session %s, loop %s", o.Session, o.Loop)
}

// OwnershipPageLister is the part of vault-api the ownership resolution reads:
// one kind's rows across every vault the local instance serves, each carrying
// the session id vault-api parsed from its page.
//
// It is `ListAll`, not `ListVault`: `?vault=` is a `/tasks`-only filter, and
// `/goals` and `/topics` refuse it with 400 `unknown_filter`, which the client
// wraps as ErrVaultAPIUnavailable. The vault filter is therefore applied here,
// over VaultAPIRow.Vault.
//
// Declared where it is used, for the same reason VaultScopedTaskLister is
// (pkg/terminal_task_vaultapi.go): a call only this resolver makes must not force
// a method onto every test fake in the tree.
type OwnershipPageLister interface {
	ListAll(ctx context.Context, kind string) ([]VaultAPIRow, error)
}

// OwnershipProbes is the injectable surface the resolutions read. A nil field is
// filled from DefaultOwnershipProbes.
type OwnershipProbes struct {
	// SessionVerdict answers a session's liveness word. nil uses the default probe.
	SessionVerdict func(ctx context.Context, sessionID string) (string, error)
	// LoopState answers a subject's loop state and detail. nil uses the default probe.
	LoopState func(ctx context.Context, subject, branch, vault string) (state, detail string, err error)
	// Registration resolves a session id to its subject and branch. nil uses
	// ManagerRegistration.
	Registration func(sessionID string) (subject, branch, reason string)
	// RegistrationVault resolves a session id to the vault its registration
	// names. nil uses ManagerRegistrationVault.
	RegistrationVault func(sessionID string) string
	// PageLister answers the session id a subject's page records. nil uses the
	// local vault-api.
	PageLister OwnershipPageLister
}

// defaultOwnershipProbesOnce holds the process-wide probes every uncustomised
// caller shares.
//
// Each probe owns caches that are only useful ACROSS calls — the transcript
// source's per-directory listing and idle cache, the manager-liveness transcript
// index, state cache and gate index, the cluster reachability TTL. Building a
// fresh set per call threw every cache away: measured 2026-12-24 on the v0.589.1
// 300 s profile, `answerTierResolver.Resolve` held 3.13 s of which
// `KeeperDetail` 1.16 s (`runLoopState` 0.64 s, `runSessionVerdict` 0.61 s), and
// every resolve rebuilt the probes through `withDefaults` and `answerTierDeps`.
var defaultOwnershipProbesOnce = sync.OnceValue(func() OwnershipProbes {
	return OwnershipProbes{
		SessionVerdict:    NewInProcessSessionLivenessProbe(DefaultOracleProbeSources("", libtime.NewCurrentDateTime())),
		LoopState:         NewLoopStateProbe(NewInProcessManagerLiveness()),
		Registration:      ManagerRegistration,
		RegistrationVault: ManagerRegistrationVault,
		PageLister:        VaultAPIClientFromEnv(VaultAPIURL()),
	}
})

// DefaultOwnershipProbes wires the probes the daemon already runs.
//
// The same probe set is returned on every call: the probes carry caches that
// exist to be shared, and a fresh set per call re-reads the transcript tree, the
// state directory and the process table every time.
func DefaultOwnershipProbes() OwnershipProbes {
	return defaultOwnershipProbesOnce()
}

// ManagerRegistrationDir resolves the per-session subject registrations.
//
// `SUPERVISOR_WORKER_MANAGER_DIR` wins over `WORKER_MANAGER_STATE_DIR`, matching
// owner.py's own precedence; the default is `~/.claude/state/worker-manager`.
func ManagerRegistrationDir() string {
	if v := os.Getenv("SUPERVISOR_WORKER_MANAGER_DIR"); v != "" {
		return ownershipExpandHome(v)
	}
	if v := os.Getenv(ManagerStateDirEnv); v != "" {
		return ownershipExpandHome(v)
	}
	return ownershipExpandHome(DefaultManagerStateDir)
}

// ownershipExpandHome expands a leading `~`, falling back to the raw value when
// the home directory cannot be resolved.
func ownershipExpandHome(path string) string {
	expanded, err := expandHome(path)
	if err != nil {
		return path
	}
	return expanded
}

// ManagerRegistration returns (subject, branch, reason) for a manager session —
// ("", "", reason) on a failed read. The record is written by the tier
// resolution at arm time, so it carries the subject the manager itself resolved,
// not a guess from a session name.
//
// ⚠️ The id is joined into a path, so it must be a bare filename: a value
// carrying `/`, `\` or `..` would read an arbitrary `*.json` outside the
// registration dir.
func ManagerRegistration(sessionID string) (subject, branch, reason string) {
	return ManagerRegistrationIn(ManagerRegistrationDir(), sessionID)
}

// ManagerRegistrationIn is ManagerRegistration against an explicit directory,
// the seam a test uses to point at a temp dir.
func ManagerRegistrationIn(dir, sessionID string) (subject, branch, reason string) {
	if sessionID == "" {
		return "", "", "no session id to resolve"
	}
	if sessionID == "." || sessionID == ".." || strings.ContainsAny(sessionID, "/\\\x00") {
		return "", "", fmt.Sprintf(
			"session id %s is not a bare filename", pyRepr(sessionID))
	}
	path := filepath.Join(dir, sessionID+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", "", fmt.Sprintf("no manager registration at %s", path)
		}
		return "", "", fmt.Sprintf("%s is unreadable (%v)", path, err)
	}
	var value any
	if decodeErr := json.Unmarshal(data, &value); decodeErr != nil {
		return "", "", fmt.Sprintf("%s is unreadable (%v)", path, decodeErr)
	}
	record, ok := value.(map[string]any)
	if !ok {
		return "", "", fmt.Sprintf("%s is not a registration object", path)
	}
	sub, subOK := record["subject"].(string)
	br, brOK := record["branch"].(string)
	// isinstance(subject, str) is load-bearing: a list or number is truthy in
	// Python, so a bare `not subject` check would let it reach os.path.join as a
	// non-string and raise a TypeError out of the resolver — neither a verdict nor
	// cannot-tell.
	if !subOK || sub == "" || !brOK || !ownershipBranchKnown(br) {
		return "", "", fmt.Sprintf("%s carries no usable subject/branch", path)
	}
	return sub, br, ""
}

// ownershipBranchKnown reports whether branch is one manager-liveness knows.
func ownershipBranchKnown(branch string) bool {
	switch branch {
	case "goal", "topic", "fleet", "task":
		return true
	}
	return false
}

// ManagerRegistrationVault is ManagerRegistrationVaultIn against the default
// registration directory.
func ManagerRegistrationVault(sessionID string) string {
	return ManagerRegistrationVaultIn(ManagerRegistrationDir(), sessionID)
}

// ManagerRegistrationVaultIn returns the vault a session's registration names, or
// "" when the record is missing, unreadable, or carries no string vault. It is
// owner.py's `registration_vault()`.
func ManagerRegistrationVaultIn(dir, sessionID string) string {
	if sessionID == "" || sessionID == "." || sessionID == ".." ||
		strings.ContainsAny(sessionID, "/\\\x00") {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(dir, sessionID+".json"))
	if err != nil {
		return ""
	}
	var value any
	if json.Unmarshal(data, &value) != nil {
		return ""
	}
	record, ok := value.(map[string]any)
	if !ok {
		return ""
	}
	vault, _ := record["vault"].(string)
	return vault
}

// VaultRoot maps a registration's vault spelling — a name or an absolute path —
// to the root path `manager-liveness --state --vault` expects. An unknown name
// maps to "" (the state read then runs without --vault), never a guessed path.
// It is owner.py's `vault_root()`.
func VaultRoot(ctx context.Context, vault string) string {
	if vault == "" {
		return ""
	}
	if filepath.IsAbs(vault) {
		return vault
	}
	vaults, ok := ReadVaultConfigs(ctx)
	if !ok {
		return ""
	}
	for _, entry := range vaults {
		name := strings.TrimSpace(entry.Name)
		path := strings.TrimSpace(entry.Path)
		if name == vault && path != "" {
			return path
		}
	}
	folded := strings.ToLower(strings.TrimSpace(vault))
	for _, entry := range vaults {
		name := strings.TrimSpace(entry.Name)
		path := strings.TrimSpace(entry.Path)
		if name != "" && path != "" && strings.ToLower(name) == folded {
			return path
		}
	}
	return ""
}

// OfSession resolves a session id, reading its loop from its own registration
// when no subject is given.
func OfSession(
	ctx context.Context,
	probes OwnershipProbes,
	sessionID string,
	subject string,
	branch string,
) Ownership {
	probes = probes.withDefaults()
	if sessionID == "" {
		loop, detail := LoopStateNone, ""
		if subject != "" {
			loop, detail = runLoopState(ctx, probes, subject, branch, "")
		}
		verdict, reason := VerdictOf(SessionVerdictNone, loop)
		return Ownership{verdict, reason, SessionVerdictNone, loop, "", detail}
	}
	if subject == "" {
		resolved, resolvedBranch, why := probes.Registration(sessionID)
		if resolved == "" {
			session := runSessionVerdict(ctx, probes, sessionID)
			verdict, reason := VerdictOf(session, SessionVerdictNone)
			// A live session with no registration is not an owner on evidence we
			// do not have. The registration's own reason rides in detail so a
			// reader can act on it.
			return Ownership{verdict, reason, session, SessionVerdictNone, sessionID, why}
		}
		subject = resolved
		branch = resolvedBranch
	}
	session := runSessionVerdict(ctx, probes, sessionID)
	loop, detail := runLoopState(
		ctx, probes, subject, branch, VaultRoot(ctx, probes.RegistrationVault(sessionID)),
	)
	verdict, reason := VerdictOf(session, loop)
	return Ownership{verdict, reason, session, loop, sessionID, detail}
}

// OfPage resolves the manager a goal or topic page records, reading that
// subject's loop.
//
// sessionID is the TYPED fact: vault-api parsed the page, and this module never
// sees its text. It is "" when the page records no manager, which is the
// no-session answer — a different fact from "the page could not be read", which
// never reaches here.
func OfPage(
	ctx context.Context,
	probes OwnershipProbes,
	sessionID string,
	subject string,
	branch string,
	vault string,
) Ownership {
	probes = probes.withDefaults()
	loop, detail := runLoopState(ctx, probes, subject, branch, vault)
	session := SessionVerdictNone
	if sessionID != "" {
		session = runSessionVerdict(ctx, probes, sessionID)
	}
	verdict, reason := VerdictOf(session, loop)
	return Ownership{verdict, reason, session, loop, sessionID, detail}
}

// withDefaults fills every nil probe from DefaultOwnershipProbes.
func (p OwnershipProbes) withDefaults() OwnershipProbes {
	if p.SessionVerdict != nil && p.LoopState != nil && p.Registration != nil &&
		p.RegistrationVault != nil && p.PageLister != nil {
		return p
	}
	defaults := DefaultOwnershipProbes()
	if p.SessionVerdict == nil {
		p.SessionVerdict = defaults.SessionVerdict
	}
	if p.LoopState == nil {
		p.LoopState = defaults.LoopState
	}
	if p.Registration == nil {
		p.Registration = defaults.Registration
	}
	if p.RegistrationVault == nil {
		p.RegistrationVault = defaults.RegistrationVault
	}
	if p.PageLister == nil {
		p.PageLister = defaults.PageLister
	}
	return p
}

// runSessionVerdict reads one session's liveness, folding a probe error into
// UNKNOWN — never death.
func runSessionVerdict(
	ctx context.Context,
	probes OwnershipProbes,
	sessionID string,
) string {
	verdict, err := probes.SessionVerdict(ctx, sessionID)
	if err != nil {
		return SessionVerdictUnknown
	}
	return verdict
}

// runLoopState reads one subject's loop, folding a probe error into UNREADABLE —
// never INVALID.
func runLoopState(
	ctx context.Context,
	probes OwnershipProbes,
	subject string,
	branch string,
	vault string,
) (string, string) {
	state, detail, err := probes.LoopState(ctx, subject, branch, vault)
	if err != nil {
		return LoopStateUnreadable, ""
	}
	return state, detail
}

// handsUpReasons are the cannot-tell reasons whose CAUSE proves no keeper is
// running, so the goal→topic walk may continue. loop-unarmed is a hole, not a
// keeper; loop-wrong-branch is a record on another tier. Everything else stops
// the walk — loop-sleeping is deliberately not running and will re-arm, and the
// failed reads are the case "never hand over on a failed read" exists for.
var handsUpReasons = []string{"loop-unarmed", "loop-wrong-branch"}

// OfSubject resolves a subject named by the caller, reading its page and its
// loop.
//
// "Could not read it" is cannot-tell, never not-owner, at both hops: not-owner
// licenses handing the subject to another keeper, so answering it because a
// folder or page would not open is precisely the second writer this module
// withholds. Only a page that was READ and records no session is not-owner
// (no-session), and only a folder that is genuinely absent is a known absence.
func OfSubject(
	ctx context.Context,
	probes OwnershipProbes,
	vault string,
	subject string,
	branch string,
	directory string,
	topicsDir string,
) Ownership {
	probes = probes.withDefaults()
	path, why := ownership.Locate(vault, subject, branch, directory)
	if why != "" {
		loop, _ := runLoopState(ctx, probes, subject, branch, vault)
		return Ownership{OwnershipCannotTell, "page-unreadable", SessionVerdictNone, loop, "", why}
	}
	if path == "" {
		loop, detail := runLoopState(ctx, probes, subject, branch, vault)
		verdict, reason := VerdictOf(SessionVerdictNone, loop)
		if detail == "" {
			detail = fmt.Sprintf("no page for %s under %s", subject, branch)
		}
		own := Ownership{verdict, reason, SessionVerdictNone, loop, "", detail}
		if branch == "goal" {
			return goalFallback(ctx, probes, vault, subject, own, topicsDir)
		}
		return own
	}
	sessionID, why := vaultAPIPageSessionID(ctx, probes, vault, path, branch)
	if why != "" {
		loop, _ := runLoopState(ctx, probes, subject, branch, vault)
		return Ownership{OwnershipCannotTell, "page-unreadable", SessionVerdictNone, loop, "", why}
	}
	own := OfPage(ctx, probes, sessionID, subject, branch, vault)
	if branch == "goal" {
		return goalFallback(ctx, probes, vault, subject, own, topicsDir)
	}
	return own
}

// goalFallback returns the goal's own answer, or the declaring topic's when the
// goal has no live manager. The walk is goal manager → declaring topic → fleet,
// and it stops at the first live tier.
//
// A goal manager that owns keeps the goal even when no topic manager is running
// at all — that is the partial tree the operator made first-class, and it is why
// the goal page is read before the topic rather than after it.
//
// cannot-tell falls through only when its cause proves no keeper is running
// (handsUpReasons). Every other cannot-tell is an unmeasurable or
// deliberately-not-running manager, and walking up would hand the subject to a
// second keeper over a manager that may be live.
func goalFallback(
	ctx context.Context,
	probes OwnershipProbes,
	vault string,
	goal string,
	own Ownership,
	topicsDir string,
) Ownership {
	if own.IsOwner() {
		return own
	}
	if own.IsCannotTell() && !containsString(handsUpReasons, own.Reason) {
		return own
	}
	topic, why := ownership.DeclaringTopic(vault, goal, topicsDir)
	if why != "" {
		return Ownership{OwnershipCannotTell, "topic-unreadable", SessionVerdictNone, own.Loop, "", why}
	}
	if topic != "" {
		return OfSubject(ctx, probes, vault, topic, "topic", topicsDir, "")
	}
	return own
}

// PageOwnership returns the subject's OWN page verdict, with no fallback walk.
//
// OfSubject(branch="goal") answers with the declaring topic when the goal's own
// manager does not own, so it cannot tell a caller WHICH rung answered. The
// keeper resolver needs that distinction, so it reads the page directly and
// walks the rungs itself.
//
// A missing page is still an Ownership, never nil: a keeper walk must record
// that rung so the caller can NAME the dangling link it walked past. A page that
// exists but cannot be read is cannot-tell/page-unreadable, with the path in
// detail.
//
// ⚠️ An unreadable FOLDER is NOT the same answer here: the source reads it as
// `verdict_of(NONE, loop)` with the reason in detail — usually not-owner when
// the loop is readable — because this helper only reports the rung, and the
// keeper walk is what decides whether to continue. The port matches that.
func PageOwnership(
	ctx context.Context,
	probes OwnershipProbes,
	vault string,
	subject string,
	branch string,
	directory string,
) Ownership {
	probes = probes.withDefaults()
	path, why := ownership.Locate(vault, subject, branch, directory)
	if why != "" || path == "" {
		loop, detail := runLoopState(ctx, probes, subject, branch, vault)
		verdict, reason := VerdictOf(SessionVerdictNone, loop)
		d := why
		if d == "" {
			d = detail
		}
		if d == "" {
			d = fmt.Sprintf("no page for %s under %s", subject, branch)
		}
		return Ownership{verdict, reason, SessionVerdictNone, loop, "", d}
	}
	sessionID, why := vaultAPIPageSessionID(ctx, probes, vault, path, branch)
	if why != "" {
		return Ownership{OwnershipCannotTell, "page-unreadable", SessionVerdictNone, SessionVerdictNone, "", why}
	}
	return OfPage(ctx, probes, sessionID, subject, branch, vault)
}

// OfCaller reports whether THIS session owns THIS subject — the caller-anchored
// answer.
//
// The page's claude_session_id is the anchor: a session owns a subject iff the
// page records that session. ⚠️ This is deliberately the only identity
// comparison in the module: OfSession answers "is the caller live and is the
// subject's loop armed", which a live foreign worker passes, so it cannot gate a
// stand-down.
//
// Three outcomes, and the middle one is load-bearing: an unreadable page or a
// page recording no session is cannot-tell, never not-owner, because not-owner
// licenses a second writer. A caller gating a stand-down refuses on both.
//
// ⚠️ The page's session id is read through vault-api, not the page text: the
// index owns the frontmatter parse, the same read every other resolution in this
// file makes. A page the index has no row for is cannot-tell with the reason
// `<path> is unreadable (<why>)` — the Python's shape, with vault-api's cause in
// place of the interpreter's decoder text.
func OfCaller(
	ctx context.Context,
	probes OwnershipProbes,
	sid string,
	vault string,
	subject string,
	branch string,
	directory string,
) Ownership {
	probes = probes.withDefaults()
	path, why := ownership.Locate(vault, subject, branch, directory)
	if why != "" {
		return Ownership{
			Verdict: OwnershipCannotTell, Reason: why,
			Session: SessionVerdictNone, Loop: SessionVerdictNone, SessionID: sid, Detail: why,
		}
	}
	if path == "" {
		return Ownership{
			Verdict: OwnershipNotOwner, Reason: "no page",
			Session: SessionVerdictNone, Loop: SessionVerdictNone, SessionID: sid,
		}
	}
	anchor, why := vaultAPIPageSessionID(ctx, probes, vault, path, branch)
	if why != "" {
		return Ownership{
			Verdict: OwnershipCannotTell,
			Reason:  fmt.Sprintf("%s is unreadable (%s)", path, why),
			Session: SessionVerdictNone, Loop: SessionVerdictNone, SessionID: sid, Detail: path,
		}
	}
	if anchor == "" {
		return Ownership{
			Verdict: OwnershipCannotTell, Reason: "page records no session",
			Session: SessionVerdictNone, Loop: SessionVerdictNone, SessionID: sid, Detail: path,
		}
	}
	// A caller may pass a prefix (sid8, a roster [ref]), exactly as the liveness
	// probe accepts one. A unique 6+ char prefix resolves; anything shorter is not
	// an identity claim.
	if anchor == sid || (len(sid) >= 6 && strings.HasPrefix(anchor, sid)) {
		return Ownership{
			Verdict: OwnershipOwner, Reason: "caller-anchored",
			Session: SessionVerdictNone, Loop: SessionVerdictNone, SessionID: anchor, Detail: path,
		}
	}
	return Ownership{
		Verdict: OwnershipNotOwner, Reason: "page records another session",
		Session: SessionVerdictNone, Loop: SessionVerdictNone, SessionID: anchor, Detail: path,
	}
}

// vaultAPIPageSessionID returns the session id vault-api records for the page at
// path, or a reason that fact could not be read.
//
// vault-api owns the frontmatter parse. This module asks for the typed fact and
// never sees the page text, so the four spellings of "no id" (`""`, `[]`, `null`,
// `~`) are folded by the index rather than here.
//
// ⚠️ A page that exists on disk but has no row is NOT "no session". An index that
// has not caught up, or that skipped a page it could not parse, is not evidence
// that the page records none — and not-owner is the answer that licenses a second
// keeper. It is page-unreadable, the same direction every other failed read in
// this file takes.
func vaultAPIPageSessionID(
	ctx context.Context,
	probes OwnershipProbes,
	vault string,
	path string,
	branch string,
) (string, string) {
	rows, err := probes.PageLister.ListAll(ctx, branch)
	if err != nil {
		return "", fmt.Sprintf("vault-api could not list %s rows (%v)", branch, err)
	}
	name := vaultAPIName(vault)
	want := vaultRelativePath(vault, path)
	for _, row := range rows {
		// The vault filter is client-side because /goals and /topics refuse a
		// `vault` query parameter; two vaults may hold a page of the same name.
		if row.Vault != name {
			continue
		}
		if filepath.ToSlash(row.Path) != want {
			continue
		}
		return row.SessionID, ""
	}
	return "", fmt.Sprintf("%s has no row in the vault-api index", path)
}

// vaultAPIName is the vault NAME vault-api serves, derived from the vault the
// caller passed.
//
// Callers hand this module a vault directory (`ownership.Locate` joins its
// subject folders under it), while the index is keyed by the registered name.
// Both spellings resolve to the same value: a directory is named after its
// vault, and `filepath.Base` of a bare name is that name.
func vaultAPIName(vault string) string {
	return filepath.Base(filepath.Clean(vault))
}

// vaultRelativePath is the page path as the index reports it — relative to the
// vault root, slash-separated.
//
// A `directory` override outside the vault cannot be expressed relative to it;
// the absolute path is returned unchanged, which matches no row and therefore
// answers page-unreadable rather than a guess.
func vaultRelativePath(vault string, path string) string {
	rel, err := filepath.Rel(vault, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(rel)
}

// PageRecordsNoSession reports whether subject's page exists on disk and has a
// vault-api row that records no session id, and a non-empty failure reason when
// that read could not be made (an unreadable folder or vault-api list).
//
// It is the PARTIAL owner read the answer-tier resolver must not fold into
// "no owner": a page whose row carries an empty session id cannot say whether
// the subject has no manager or the row lost the id, so the rung answers
// cannot-tell instead of falling through to the fleet.
//
// A page with no row at all, and a page missing from disk, are deliberately not
// this: the first is page-unreadable (cannot-tell through PageOwnership), the
// second is a known absence.
func PageRecordsNoSession(
	ctx context.Context,
	probes OwnershipProbes,
	vault string,
	subject string,
	branch string,
	directory string,
) (noSession bool, failure string) {
	probes = probes.withDefaults()
	path, locateWhy := ownership.Locate(vault, subject, branch, directory)
	if locateWhy != "" {
		return false, fmt.Sprintf("the %s page %q could not be located: %s", branch, subject, locateWhy)
	}
	if path == "" {
		return false, ""
	}
	sid, rowWhy := vaultAPIPageSessionID(ctx, probes, vault, path, branch)
	if rowWhy != "" {
		return false, rowWhy
	}
	return sid == "", ""
}

// NoSessionTopicKeeper reports the first TOPIC rung whose page exists in the
// vault-api index with an empty session id — a partial owner read that must
// resolve to cannot-tell, never to the fleet. It covers each goal's declaring
// topic and the task's own topics, in KeeperDetail's order; the goal rungs come
// from KeeperDetail's fell list, so this walk does not repeat those reads. A
// read that fails or is cut short by the probe deadline returns a non-empty
// failure reason, never a silent skip.
func NoSessionTopicKeeper(
	ctx context.Context,
	probes OwnershipProbes,
	vault string,
	goals []string,
	taskTopics []string,
	topicsDir string,
) (subject, branch string, ok bool, failure string) {
	for _, goal := range goals {
		if ctx.Err() != nil {
			return "", "", false, "the answer-tier probe was cut short by the probe deadline"
		}
		topic, why := ownership.DeclaringTopic(vault, goal, topicsDir)
		if why != "" {
			return "", "", false, fmt.Sprintf(
				"the declaring topic of %q could not be read: %s", goal, why)
		}
		if topic == "" {
			continue
		}
		noSession, failure := PageRecordsNoSession(ctx, probes, vault, topic, "topic", topicsDir)
		if failure != "" {
			return "", "", false, failure
		}
		if noSession {
			return topic, "topic", true, ""
		}
	}
	for _, topic := range taskTopics {
		if ctx.Err() != nil {
			return "", "", false, "the answer-tier probe was cut short by the probe deadline"
		}
		noSession, failure := PageRecordsNoSession(ctx, probes, vault, topic, "topic", topicsDir)
		if failure != "" {
			return "", "", false, failure
		}
		if noSession {
			return topic, "topic", true, ""
		}
	}
	return "", "", false, ""
}

// FellThrough records one goal whose own rung did not decide, in declaration
// order — what a caller needs to NAME the dangling link, stood-down manager or
// never-armed subject it walked past.
type FellThrough struct {
	Goal string
	Own  Ownership
}

// KeeperDetail returns the tier that keeps a row, the rung that decided it, and
// the goals whose own rung fell through, in declaration order.
//
// The chain is goal manager → declaring topic → the task's own topic → fleet.
// A goal's own manager wins even when no topic manager is running, which is why
// the goal rung is read before the topic rung.
//
// ⚠️ **`cannot-tell` stops the walk at its rung — except `HANDS_UP`.** Only a
// cause that proves no keeper is running (`loop-unarmed`, `loop-wrong-branch`)
// continues; every other `cannot-tell` is an unmeasurable or deliberately
// not-running manager, and walking up would put a second keeper on a row that
// may already have one.
func KeeperDetail(
	ctx context.Context,
	probes OwnershipProbes,
	vault string,
	goals []string,
	taskTopics []string,
	directory string,
	topicsDir string,
) (string, *Ownership, []FellThrough) {
	probes = probes.withDefaults()
	fell := []FellThrough{}
	for _, goal := range goals {
		own := PageOwnership(ctx, probes, vault, goal, "goal", directory)
		if own.IsOwner() || (own.IsCannotTell() && !containsString(handsUpReasons, own.Reason)) {
			return "goal", &own, fell
		}
		fell = append(fell, FellThrough{Goal: goal, Own: own})
	}
	for _, goal := range goals {
		topic, why := ownership.DeclaringTopic(vault, goal, topicsDir)
		if why != "" {
			own := Ownership{OwnershipCannotTell, "topic-unreadable", SessionVerdictNone, SessionVerdictNone, "", why}
			return "topic", &own, fell
		}
		if topic == "" {
			continue
		}
		own := PageOwnership(ctx, probes, vault, topic, "topic", topicsDir)
		if own.IsOwner() || own.IsCannotTell() {
			return "topic", &own, fell
		}
	}
	for _, topic := range taskTopics {
		own := PageOwnership(ctx, probes, vault, topic, "topic", topicsDir)
		if own.IsOwner() || own.IsCannotTell() {
			return "topic", &own, fell
		}
	}
	return "fleet", nil, fell
}

// KeeperFor returns only the tier that keeps a row (see KeeperDetail).
//
// ⚠️ The tier alone cannot say whether its rung was measurable: a `cannot-tell`
// rung answers its own tier, which is the safe reading for every tier ABOVE it
// and the wrong one for a caller that would act AS that tier. Such a caller
// reads KeeperDetail and checks the rung's IsCannotTell.
func KeeperFor(
	ctx context.Context,
	probes OwnershipProbes,
	vault string,
	goals []string,
	taskTopics []string,
	directory string,
	topicsDir string,
) string {
	tier, _, _ := KeeperDetail(ctx, probes, vault, goals, taskTopics, directory, topicsDir)
	return tier
}

// KeeperAbove returns the manager ABOVE a goal — its declaring topic, else the
// fleet. The goal's OWN rung is deliberately excluded: this answers "who does a
// finished goal manager report to", and a report to itself is no report.
//
// ⚠️ A `cannot-tell` topic is returned rather than skipped: an undecidable read
// must not silently become "report to the fleet" when a live topic may exist.
func KeeperAbove(
	ctx context.Context,
	probes OwnershipProbes,
	vault string,
	goal string,
	topicsDir string,
) (string, *Ownership) {
	probes = probes.withDefaults()
	topic, why := ownership.DeclaringTopic(vault, goal, topicsDir)
	if why != "" {
		own := Ownership{OwnershipCannotTell, "topic-unreadable", SessionVerdictNone, SessionVerdictNone, "", why}
		return "topic", &own
	}
	if topic != "" {
		own := PageOwnership(ctx, probes, vault, topic, "topic", topicsDir)
		if own.IsOwner() || own.IsCannotTell() {
			return "topic", &own
		}
	}
	return "fleet", nil
}
