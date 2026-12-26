// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"strings"
)

// The owner vocabulary the session record carries. A value is `goal:<title>`,
// `topic:<title>`, `fleet` or `operator` — the same vocabulary
// attention-controller's store validates (`validateOwner`).
const (
	// ObservedOwnerFleet is the owner of a session whose work belongs to no
	// manager subject: unowned work, a task that declares no goal, a spawner-less
	// spawn. It is the tier today's routing falls back to.
	ObservedOwnerFleet = "fleet"
	// ObservedOwnerOperator is the owner of a session no manager spawned — a
	// hand-opened tab (`docs/session-record.md` § The vocabulary: `human` is a
	// session no manager spawned, a worker whose owner is `operator`).
	ObservedOwnerOperator = "operator"
	// ObservedOwnerGoalPrefix prefixes a goal-owned session's goal title.
	ObservedOwnerGoalPrefix = "goal:"
	// ObservedOwnerTopicPrefix prefixes a topic-owned session's topic title.
	ObservedOwnerTopicPrefix = "topic:"
)

// ObservedOwnerFor returns the record owner for a goal or topic subject, or ""
// when kind is neither.
func ObservedOwnerFor(kind, title string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		return ""
	}
	switch strings.TrimSpace(kind) {
	case OpenKindGoal:
		return ObservedOwnerGoalPrefix + title
	case OpenKindTopic:
		return ObservedOwnerTopicPrefix + title
	}
	return ""
}

// OwnerResolver resolves the owner the session record carries for a session.
//
// It answers with the value today's routing resolves (`ownerTierOf` in
// attention-controller): a goal or topic page stamped with the session's id, a
// task page stamped with it (its first declared goal), a worker-manager
// registration naming the session, and — walking the spawn ledger's spawner
// edge within one vault — the spawner's own subject. When the reads succeeded
// and nothing named a subject, the owner is `fleet` (the tier that owns unowned
// work). When a vault-api or ledger read failed, ResolveOwner returns "" so the
// caller retries instead of storing a transient outage as the owner.
type OwnerResolver interface {
	// ResolveOwner returns the owner value for sessionID, or "" when a read
	// error prevented resolving.
	ResolveOwner(ctx context.Context, sessionID string) string
	// ManagerOwner reports whether sessionID is a manager by a goal/topic page
	// stamp or a worker-manager registration, and the owner that names it. ok is
	// false for a session neither source calls a manager. A vault-api read error
	// returns err, never ok=false: a "cannot tell" is not "not a manager", so a
	// caller retries instead of mislabelling a manager tab as a worker's.
	ManagerOwner(ctx context.Context, sessionID string) (owner string, ok bool, err error)
}

// SpawnOwnerResolver is the optional extension of OwnerResolver that resolves the
// owner a spawned session inherits from its spawner WITHIN one vault.
//
// ⚠️ A spawner in another vault is not the session's owner: the spawn edge
// confers ownership only within one vault, the same rule the owner walk applies
// (`sameVaultCwd`). Calling `ResolveOwner` on the spawner id directly would
// bypass that check.
type SpawnOwnerResolver interface {
	// SpawnOwner returns the owner for a session spawned by spawnerSessionID in
	// cwd, or "" when a ledger read error prevented resolving.
	SpawnOwner(ctx context.Context, spawnerSessionID, cwd string) string
}

// ownerTierMaxDepth bounds the spawn-ancestor walk, the same bound the routing
// chain uses: a cycle or a corrupt ledger must not turn one resolution into an
// unbounded loop.
const ownerTierMaxDepth = 8

// SessionOwnerResolver is the OwnerResolver over the vault pages, the spawn
// ledger and the worker-manager registrations.
type SessionOwnerResolver struct {
	pages    VaultAllLister
	ledger   LedgerLookup
	register func(sessionID string) (subject, branch string)
}

// NewSessionOwnerResolver creates the resolver.
//
// pages may be nil (no vault wired): the walk then resolves only from the
// registrations and the ledger chain and falls back to `fleet`. ledger may be
// nil: the walk stops at the session itself.
func NewSessionOwnerResolver(pages VaultAllLister, ledger LedgerLookup) *SessionOwnerResolver {
	return &SessionOwnerResolver{
		pages:  pages,
		ledger: ledger,
		register: func(sessionID string) (string, string) {
			subject, branch, _ := ManagerRegistration(sessionID)
			return subject, branch
		},
	}
}

// ResolveOwner returns the owner for sessionID, walking the spawner chain.
func (r *SessionOwnerResolver) ResolveOwner(ctx context.Context, sessionID string) string {
	if r == nil {
		return ObservedOwnerFleet
	}
	seen := make(map[string]struct{}, ownerTierMaxDepth)
	current := strings.TrimSpace(sessionID)
	readErrored := false
	for depth := 0; current != "" && depth < ownerTierMaxDepth; depth++ {
		if _, loop := seen[current]; loop {
			break
		}
		seen[current] = struct{}{}
		owner, subjectErr := r.subjectOwner(ctx, current)
		if subjectErr != nil {
			// A vault-api read error is "cannot tell", not "unowned": returning
			// `fleet` here would store a transient outage as the session's owner
			// for its whole life. Return "" so the caller retries.
			readErrored = true
			break
		}
		if owner != "" {
			return owner
		}
		if r.ledger == nil {
			break
		}
		row, err := r.ledger.Lookup(ctx, current)
		if err != nil {
			// A ledger read error is "cannot tell", not "unowned": returning
			// `fleet` here would store a transient failure as the session's owner
			// for its whole life. Return "" so the caller retries.
			readErrored = true
			break
		}
		if row == nil {
			break
		}
		next := strings.TrimSpace(row.SpawnerSessionID)
		if next == "" || next == current {
			break
		}
		// A spawner with no ledger row of its own is still walked: a hand-opened
		// manager has no ledger row, and its page stamp or registration is the
		// answer. Only the same-vault check needs the next row.
		nextRow, nextErr := r.ledger.Lookup(ctx, next)
		if nextErr != nil {
			readErrored = true
			break
		}
		// The spawn edge confers ownership only within one vault, the same rule
		// the routing chain applies: a spawner in another vault is not this
		// session's owner.
		if nextRow != nil && !sameVaultCwd(row.Cwd, nextRow.Cwd) {
			break
		}
		current = next
	}
	if readErrored {
		return ""
	}
	return ObservedOwnerFleet
}

// ManagerOwner implements OwnerResolver.
func (r *SessionOwnerResolver) ManagerOwner(ctx context.Context, sessionID string) (string, bool, error) {
	if r == nil || strings.TrimSpace(sessionID) == "" {
		return "", false, nil
	}
	goal, err := r.pageOwner(ctx, sessionID, OpenKindGoal)
	if err != nil {
		return "", false, err
	}
	if goal != "" {
		return goal, true, nil
	}
	topic, err := r.pageOwner(ctx, sessionID, OpenKindTopic)
	if err != nil {
		return "", false, err
	}
	if topic != "" {
		return topic, true, nil
	}
	if subject, branch := r.register(sessionID); subject != "" || branch == "fleet" {
		switch branch {
		case OpenKindGoal:
			return ObservedOwnerFor(OpenKindGoal, subject), true, nil
		case OpenKindTopic:
			return ObservedOwnerFor(OpenKindTopic, subject), true, nil
		case "fleet":
			return ObservedOwnerFleet, true, nil
		}
	}
	return "", false, nil
}

// subjectOwner returns the owner one rung's own subject names, or "".
//
// The order follows the routing chain's: a task page stamped with the session
// (its first declared goal), then a goal page stamp, then a topic page stamp,
// then a worker-manager registration.
func (r *SessionOwnerResolver) subjectOwner(
	ctx context.Context,
	sessionID string,
) (string, error) {
	if r == nil || sessionID == "" {
		return "", nil
	}
	if goal, err := r.taskGoalOwner(ctx, sessionID); err != nil {
		return "", err
	} else if goal != "" {
		return goal, nil
	}
	if goal, err := r.pageOwner(ctx, sessionID, OpenKindGoal); err != nil {
		return "", err
	} else if goal != "" {
		return goal, nil
	}
	if topic, err := r.pageOwner(ctx, sessionID, OpenKindTopic); err != nil {
		return "", err
	} else if topic != "" {
		return topic, nil
	}
	if subject, branch := r.register(sessionID); subject != "" || branch == "fleet" {
		switch branch {
		case OpenKindGoal:
			return ObservedOwnerFor(OpenKindGoal, subject), nil
		case OpenKindTopic:
			return ObservedOwnerFor(OpenKindTopic, subject), nil
		case "fleet":
			return ObservedOwnerFleet, nil
		}
	}
	return "", nil
}

// listOwnerRows returns one kind's unfiltered rows in the compact IndexRow
// shape. A client with the compact reader answers from the projected list the
// flagged tick already keeps cached (ListIndexFieldsAt, same field list, shared
// read cache) instead of downloading and decoding the 872-byte full rows
// through ListAll — the owner walk reads only session id, title and goals. A
// client without the compact reader, and a vault-api that refuses a projection
// field (ErrVaultAPIUnknownField), fall back to ListAll projected onto
// IndexRow.
func (r *SessionOwnerResolver) listOwnerRows(
	ctx context.Context,
	kind string,
) ([]IndexRow, error) {
	if compact, ok := r.pages.(indexFieldsAtReader); ok {
		rows, _, err := compact.ListIndexFieldsAt(ctx, kind, VaultIndexFields(kind))
		if err == nil {
			return rows, nil
		}
		if !stderrors.Is(err, ErrVaultAPIUnknownField) &&
			!stderrors.Is(err, ErrVaultAPIFilterUnsupported) {
			return nil, err
		}
	}
	rows, err := r.pages.ListAll(ctx, kind)
	if err != nil {
		return nil, err
	}
	return IndexRowsFromVaultRows(rows), nil
}

// pageOwner returns the owner of the goal or topic page whose
// `claude_session_id` is sessionID, or "".
func (r *SessionOwnerResolver) pageOwner(
	ctx context.Context,
	sessionID, kind string,
) (string, error) {
	if r == nil || r.pages == nil || sessionID == "" {
		return "", nil
	}
	rows, err := r.listOwnerRows(ctx, kind)
	if err != nil {
		return "", err
	}
	for _, row := range rows {
		if strings.TrimSpace(row.SessionID) == sessionID && strings.TrimSpace(row.Title) != "" {
			return ObservedOwnerFor(kind, row.Title), nil
		}
	}
	return "", nil
}

// taskGoalOwner returns `goal:<first declared goal>` of the task page stamped
// with sessionID, or "".
func (r *SessionOwnerResolver) taskGoalOwner(
	ctx context.Context,
	sessionID string,
) (string, error) {
	if r == nil || r.pages == nil || sessionID == "" {
		return "", nil
	}
	rows, err := r.listOwnerRows(ctx, OpenKindTask)
	if err != nil {
		return "", err
	}
	for _, row := range rows {
		if strings.TrimSpace(row.SessionID) != sessionID {
			continue
		}
		for _, goal := range row.Goals {
			if title := wikilinkTitle(goal); title != "" {
				return ObservedOwnerGoalPrefix + title, nil
			}
		}
	}
	return "", nil
}

// SpawnOwner implements SpawnOwnerResolver.
func (r *SessionOwnerResolver) SpawnOwner(
	ctx context.Context,
	spawnerSessionID, cwd string,
) string {
	if r == nil {
		return ObservedOwnerFleet
	}
	if r.ledger != nil {
		row, err := r.ledger.Lookup(ctx, strings.TrimSpace(spawnerSessionID))
		if err != nil {
			// A ledger read error is "cannot tell": let the caller retry rather
			// than store fleet for the session's whole life.
			return ""
		}
		if row != nil && !sameVaultCwd(cwd, row.Cwd) {
			// The spawner is registered in another vault: it is not this
			// session's owner, so the session is unowned work — the fleet's.
			return ObservedOwnerFleet
		}
	}
	return r.ResolveOwner(ctx, spawnerSessionID)
}

// resolveSpawnOwner fills a spawn's record owner when the caller left it empty.
//
// A resume keeps the resumed session's own owner — resolved from its page stamp
// or its spawner chain — and a fresh spawn walks from the session that asked
// for it. A spawner-less spawn (the daemon's flagged tick, an internal tool)
// owns nothing a manager owns and resolves to `fleet`, the same fallback today's
// routing takes.
func (s *supervisor) resolveSpawnOwner(ctx context.Context, options SpawnOptions) string {
	if owner := strings.TrimSpace(options.Owner); owner != "" {
		return owner
	}
	if s.ownerResolver == nil {
		return ObservedOwnerFleet
	}
	if resume := strings.TrimSpace(options.Resume); resume != "" {
		return s.ownerResolver.ResolveOwner(ctx, resume)
	}
	spawner := strings.TrimSpace(options.SpawnerSessionID)
	if spawner == "" {
		return ObservedOwnerFleet
	}
	// A fresh spawn inherits its spawner's owner only within one vault.
	if aware, ok := s.ownerResolver.(SpawnOwnerResolver); ok {
		return aware.SpawnOwner(ctx, spawner, options.Cwd)
	}
	// "" means the resolver could not tell (a ledger read error); the poster
	// retries before posting, so a transient failure is never stored as fleet.
	return s.ownerResolver.ResolveOwner(ctx, spawner)
}

// ownerSourceID is the session id a spawn's owner retry resolves from: the
// resumed id, else the spawner session id. Empty for a spawner-less spawn.
func ownerSourceID(options SpawnOptions) string {
	if resume := strings.TrimSpace(options.Resume); resume != "" {
		return resume
	}
	return strings.TrimSpace(options.SpawnerSessionID)
}

// sameVaultCwd reports whether two cwds resolve to the same vault.
//
// ⚠️ It answers true when either side cannot be resolved to a vault: an unknown
// vault is not evidence of a cross-vault spawn, and keeping is the fail-open
// direction the routing chain takes.
func sameVaultCwd(a, b string) bool {
	va, vb := vaultNameFromCwd(a), vaultNameFromCwd(b)
	if va == "" || vb == "" {
		return true
	}
	return va == vb
}

// vaultNameFromCwd returns the vault directory name a cwd sits in, or "".
func vaultNameFromCwd(cwd string) string {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return ""
	}
	lower := strings.ToLower(cwd)
	for _, marker := range []string{"/vaults/", "/documents/obsidian/"} {
		i := strings.Index(lower, marker)
		if i < 0 {
			continue
		}
		rest := cwd[i+len(marker):]
		if j := strings.Index(rest, "/"); j >= 0 {
			rest = rest[:j]
		}
		return strings.ToLower(rest)
	}
	return ""
}
