// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// noDeclarationHold is how long a row whose last closer declares no `⏰ Ends:`
// is held before it may be reopened anyway.
//
// A closer with no `⏰ Ends:` names nothing to wait on, so no probe can say
// whether the wait ended. Without a bound the row reopens on every tick — the
// churn this hold exists to stop — and without a release a row whose session
// simply finished would go dark. One hour mirrors MAX_AGE_S so a reader has a
// single answer to "how long a hold may last", and it is short enough that a
// genuinely abandoned row still gets a turn each hour.
const noDeclarationHold = 3600 * time.Second

// ParkedHold decides whether a row's last session parked on an observable that
// is not yet satisfied.
//
// A nil ParkedHold on the tick means the gate is inactive.
type ParkedHold interface {
	// Hold reports whether the row must be held this tick, and the skip reason
	// when it must. The reason is the class token, optionally followed by
	// ": <cause>" when a probe failed.
	Hold(ctx context.Context, row FlaggedRow) (reason string, held bool)
	// Evaluate answers the same question WITHOUT any write or record, so the read
	// endpoint reports the park verdict side-effect-free. It is on the interface so
	// a substitute cannot silently fail open on the read path.
	Evaluate(ctx context.Context, row FlaggedRow) (reason string, held bool)
	// Opened tells the gate that the row actually got its turn — a reopen, or a
	// nudge of its idle child — which is the only moment an advanced baseline may be committed.
	//
	// ⚠️ It is a second call, not part of Hold, because Hold runs BEFORE the caps
	// and rate guards. Recording the advanced fingerprint inside Hold meant a row
	// refused by caps kept the new baseline and was held on every later tick —
	// dark for days on a `parked-on-pr` row, which has no expiry. Measured
	// 2026-11-18 in review.
	Opened(ctx context.Context, row FlaggedRow)
}

// ParkedDeclarer is the optional read half of a ParkedHold: it names what the
// row's last closer declared it waits on, running no probe and writing nothing.
// A ParkedHold that does not implement it simply yields no parked detail.
type ParkedDeclarer interface {
	Declaration(ctx context.Context, row FlaggedRow) (ParkedDeclaration, bool)
}

// NewParkedGate wires the four probes and the baseline store.
func NewParkedGate(
	sessionsDir string,
	parkedDir string,
	cards OpenCardReader,
	runner CommandRunner,
	now libtime.CurrentDateTimeGetter,
) ParkedHold {
	return &parkedGate{
		SessionsDir: sessionsDir,
		ParkedDir:   parkedDir,
		Store:       NewParkedStore(parkedDir),
		Cards:       CardProbe{Cards: cards},
		PRs:         PRProbe{Runner: runner},
		Hosts:       HostProbe{},
		Clocks:      ClockProbe{Now: now},
		Now:         now,
		Logf:        log.Printf,
		Defer:       VaultCLIDeferWriter{Runner: runner},
	}
}

type parkedGate struct {
	SessionsDir string
	ParkedDir   string
	Store       ParkedStore
	Cards       CardProbe
	PRs         PRProbe
	Hosts       HostProbe
	Clocks      ClockProbe
	Now         libtime.CurrentDateTimeGetter
	Logf        func(format string, args ...any)
	// Defer writes a parked-until deadline back as the row's `defer_date`. A nil
	// Defer disables the write and leaves the hold exactly as it was before it
	// existed, which is the rollback.
	Defer DeferWriter
	// Closer overrides LastCloser for the session event tail; nil means
	// LastCloser. The flagged tick sets it to its cross-tick closer cache, so a
	// row's parked declaration and its state classification read one tail.
	// closerMutex guards Closer: one gate is shared by every family tick and the
	// openable endpoint, so a SetCloser can run while another caller reads it.
	Closer      func(path string) string
	closerMutex sync.RWMutex

	// pendingMutex guards pending.
	pendingMutex sync.Mutex
	// pending holds the advanced baseline a movement produced, keyed by row, until
	// the tick confirms the row actually opened. A pending entry that is never
	// confirmed is simply dropped: the baseline keeps its old fingerprint, so the
	// next tick sees the movement again and retries.
	pending map[string]pendingBaseline
}

// parkedCloserSetter is implemented by the park gate so the flagged tick can
// route its session-tail reads through the tick's cross-tick closer cache.
type parkedCloserSetter interface {
	SetCloser(closer func(path string) string)
}

// SetCloser routes the gate's session-tail reads through closer.
func (g *parkedGate) SetCloser(closer func(path string) string) {
	g.closerMutex.Lock()
	defer g.closerMutex.Unlock()
	g.Closer = closer
}

// closerText reads the session event tail through Closer, or LastCloser when
// no override is wired.
func (g *parkedGate) closerText(path string) string {
	g.closerMutex.RLock()
	closer := g.Closer
	g.closerMutex.RUnlock()
	if closer != nil {
		return closer(path)
	}
	return LastCloser(path)
}

// pendingBaseline is one movement's uncommitted baseline.
type pendingBaseline struct {
	sessionID   string
	declaration ParkedDeclaration
	observation ParkedObservation
	hash        string
	// forget asks Opened to DELETE the row's baseline instead of recording an
	// advanced one. The `held-no-park` hold sets it: its release must re-arm from
	// the transcript as it stands AFTER the reopen, because the reopen itself
	// appends a closer and an advanced baseline would read that growth as
	// movement on the next tick.
	forget bool
}

// rememberPending stashes a movement's baseline until the reopen is confirmed.
func (g *parkedGate) rememberPending(key string, p pendingBaseline) {
	g.pendingMutex.Lock()
	defer g.pendingMutex.Unlock()
	if g.pending == nil {
		g.pending = map[string]pendingBaseline{}
	}
	g.pending[key] = p
}

// takePending removes and returns the row's pending baseline.
func (g *parkedGate) takePending(key string) (pendingBaseline, bool) {
	g.pendingMutex.Lock()
	defer g.pendingMutex.Unlock()
	p, ok := g.pending[key]
	if ok {
		delete(g.pending, key)
	}
	return p, ok
}

// Opened commits the advanced baseline a movement produced.
//
// A row with no pending baseline — one that was not moved this tick — keeps its
// baseline. Every open spends the session's release, whatever freed the row.
func (g *parkedGate) Opened(ctx context.Context, row FlaggedRow) {
	if row.SessionID != "" {
		if err := g.Store.Delete(ctx, releaseKey(row.SessionID)); err != nil {
			g.Logf("parked gate: clear release for %s failed: %v", row.Key(), err)
		}
	}
	pending, ok := g.takePending(row.Key())
	if !ok {
		return
	}
	if pending.forget {
		if err := g.Store.Delete(ctx, row.Key()); err != nil {
			g.Logf("parked gate: clear baseline for %s failed: %v", row.Key(), err)
		}
		return
	}
	g.record(ctx, row.Key(), pending.sessionID, pending.declaration, pending.observation, pending.hash)
}

// Hold answers whether the row is parked on something that has not happened
// yet, running at most one probe. A pull request probe reads every pull request
// the declaration names.
func (g *parkedGate) Hold(ctx context.Context, row FlaggedRow) (string, bool) {
	if row.SessionID == "" || !uuidPattern.MatchString(row.SessionID) {
		return "", false
	}
	// The row's own open question is checked BEFORE the closer, because a worker
	// whose last message names no `⏰ Ends:` is still waiting on the operator: it
	// ended its turn on an `approve:` / `pick —` card. The stop path already keeps
	// that worker (`keeping worker — open-card`); waking it back up or reopening
	// its row re-runs work the operator has not released yet.
	if reason, held := g.ownOpenQuestion(ctx, row); held {
		return reason, true
	}
	closer := g.closerText(filepath.Join(g.SessionsDir, row.SessionID, sessionEventsName))
	if closer == "" {
		return "", false
	}
	declaration, parked := ClassifyParked(closer)
	if g.released(ctx, row, closer, declaration) {
		// Consumed only by the open itself, so a row the caps refuse keeps it. The
		// return comes before the defer write: the page's date was just cleared.
		g.rememberPending(row.Key(), pendingBaseline{sessionID: row.SessionID, forget: true})
		return "", false
	}
	if !parked {
		// No wait at all is not "nothing to do": the row would otherwise reopen on
		// the resume-delay clock whether or not anything changed. It is held on
		// movement instead, under its own token.
		return g.holdNoDeclaration(ctx, row)
	}
	observation, err := g.probe(ctx, row, declaration)
	if err != nil {
		if g.unreadableExpired(ctx, row, declaration, closer) {
			return "", false
		}
		return string(declaration.Class) + ": " + err.Error(), true
	}
	if observation.Satisfied && !declaration.Bounded {
		return "", false
	}
	// ⚠️ The write belongs HERE — after the probe says the clock has not passed, and
	// only for `parked-until` with a parsed deadline. A `parked-on-card` or
	// `parked-on-pr` row is released by a probe, not by a clock, so deferring it would
	// park it past the event that would have freed it. A nil deadline is the
	// "cannot address safely" fallback in ClassifyParked and must write nothing.
	if declaration.Class == ParkedUntil && declaration.Deadline != nil &&
		!g.alreadyDeferred(row) {
		// The probe takes time, and a release may have landed since the check above.
		if g.released(ctx, row, closer, declaration) {
			g.rememberPending(row.Key(), pendingBaseline{sessionID: row.SessionID, forget: true})
			return "", false
		}
		g.writeDefer(ctx, row, *declaration.Deadline)
	}
	return g.holdOrRecord(ctx, row, declaration, observation, closer)
}

// questionClass reports whether an attention card's interrupt class asks the
// operator for a decision: `approve` or `pick`. `ack` and `routine` cards only
// inform, and an absent class is not a decision.
func questionClass(class string) bool {
	return class == "approve" || class == "pick"
}

// ownOpenQuestion reports whether the row's own session has an open attention
// card that still asks the operator something.
//
// The card is the one the session posted when its turn ended on a waiting verb
// (`approve:`, `pick —`, `you run:`, `review:`): the worker waits on the
// operator, so the tick must not wake it or reopen its row until the card is
// answered — whatever the closer's last line says, and in particular when it
// carries no `⏰ Ends:` line at all.
//
// Three exclusions keep the hold from freezing a row it should not:
//   - A card the store already holds an answer for (`answered_at` set) is
//     settled even while it still reads open: the store keeps a permission
//     answer open until an arm observes delivery. The answer is on its way, so
//     the card holds nothing.
//   - An `ack` / `routine` card only informs and is not a question; nor is a
//     card with no class, which is not a decision.
//   - A card naming another session's producer id is not the row's own question.
//
// A reader that cannot list cards, or a store that cannot be read, holds
// nothing: the tick behaves as it did before this check existed, so an
// unreadable store can never freeze every row.
func (g *parkedGate) ownOpenQuestion(ctx context.Context, row FlaggedRow) (string, bool) {
	lister, ok := g.Cards.Cards.(OpenCardsLister)
	if !ok {
		return "", false
	}
	cards, err := lister.OpenCards(ctx)
	if err != nil {
		if g.Logf != nil {
			g.Logf("parked gate: own-card read failed row=%s: %v", row.Key(), err)
		}
		return "", false
	}
	for _, card := range cards {
		if card.ProducerID != row.SessionID {
			continue
		}
		if card.AnsweredAt != "" || card.Answer != nil {
			continue
		}
		if !questionClass(card.InterruptClass) {
			continue
		}
		return string(ParkedOnCard), true
	}
	return "", false
}

// Declaration returns the row's classified `⏰ Ends:` declaration. It reads the
// session's event tail and runs no probe, so it is side-effect-free.
func (g *parkedGate) Declaration(_ context.Context, row FlaggedRow) (ParkedDeclaration, bool) {
	if row.SessionID == "" || !uuidPattern.MatchString(row.SessionID) {
		return ParkedDeclaration{}, false
	}
	closer := g.closerText(filepath.Join(g.SessionsDir, row.SessionID, sessionEventsName))
	if closer == "" {
		return ParkedDeclaration{}, false
	}
	return ClassifyParked(closer)
}

// Evaluate answers whether the row is parked WITHOUT any write or record.
//
// The read endpoint GET /api/1.0/openable must report the same park verdict the
// tick does, but Hold writes defer_date and records the observation. Evaluate
// runs the same classify+probe and returns the class token, so the endpoint and
// the tick agree on a parked row while the endpoint stays side-effect-free.
func (g *parkedGate) Evaluate(ctx context.Context, row FlaggedRow) (string, bool) {
	if row.SessionID == "" || !uuidPattern.MatchString(row.SessionID) {
		return "", false
	}
	// Same own-card hold as Hold, so the read endpoint reports the verdict the
	// tick reaches.
	if reason, held := g.ownOpenQuestion(ctx, row); held {
		return reason, true
	}
	closer := g.closerText(filepath.Join(g.SessionsDir, row.SessionID, sessionEventsName))
	if closer == "" {
		return "", false
	}
	declaration, parked := ClassifyParked(closer)
	if g.released(ctx, row, closer, declaration) {
		return "", false
	}
	if !parked {
		return g.evaluateNoDeclaration(ctx, row)
	}
	key := row.Key()
	hash := sha256hex(closer)
	baseline := g.Store.Load(ctx, key)
	matches := baseline != nil && baseline.SessionID == row.SessionID && baseline.CloserHash == hash
	observation, err := g.probe(ctx, row, declaration)
	if err != nil {
		if matches && g.boundedExpired(declaration, baseline) {
			return "", false
		}
		return string(declaration.Class) + ": " + err.Error(), true
	}
	if observation.Satisfied && !declaration.Bounded {
		return "", false
	}
	// Mirror holdOrRecord's baseline read WITHOUT writing: a matching baseline with
	// a moved fingerprint means the tick would reopen the row (not held), and a
	// parked-until row whose baseline has aged past MAX_AGE_S is released. Without
	// this the endpoint reports held for rows the tick opens.
	if matches {
		if g.boundedExpired(declaration, baseline) {
			return "", false
		}
		_, moved := mergeReadings(baseline.Fingerprint, observation.Fingerprint)
		if moved && baseline.Fingerprint != unreadFingerprint {
			return "", false
		}
		return g.holdRecorded(declaration, baseline)
	}
	return string(declaration.Class), true
}

// alreadyDeferred reports whether the row carries a defer_date that has not expired.
//
// ⚠️ This is a CHECKED invariant, not a restatement of the query. The tick's own
// `DefaultVaultAPITaskQuery` (`due=now`) already excludes a future-dated row, so the
// guard normally never fires — but the write is the one thing here that destroys data
// someone else set, and an unguarded writer would silently re-park a row a human or
// another actor had just scheduled the moment that query loosened or a second source
// fed the gate. An unparseable or absent date is NOT deferred, matching
// `sweepgate.IsDeferred`, so a corrupt value cannot block the write forever.
func (g *parkedGate) alreadyDeferred(row FlaggedRow) bool {
	if row.DeferDate == "" || g.Now == nil {
		return false
	}
	return sweepgate.IsDeferred(g.Now.Now().Time(), sweepgate.Task{DeferDate: row.DeferDate})
}

// writeDefer records the deadline and never changes the hold.
//
// ⚠️ Fail-open on purpose: a missing `vault-cli`, an unwritable vault or a bad row
// name leaves the tick holding the row exactly as it did before this write existed.
// The cost of a failed write is one wasted reopen — the defect this fixes — while a
// hold that errored out would open a row whose wait has not passed.
func (g *parkedGate) writeDefer(ctx context.Context, row FlaggedRow, deadline time.Time) {
	if g.Defer == nil {
		return
	}
	if err := g.Defer.WriteDefer(ctx, row, deadline); err != nil {
		if g.Logf != nil {
			g.Logf("parked defer write failed row=%s: %v", row.Key(), err)
		}
		return
	}
	if g.Logf != nil {
		g.Logf("parked defer written row=%s defer_date=%s", row.Key(), deadline.Format(time.RFC3339))
	}
}

// probe runs the one probe the declaration's class selects.
func (g *parkedGate) probe(
	ctx context.Context,
	row FlaggedRow,
	declaration ParkedDeclaration,
) (ParkedObservation, error) {
	switch declaration.Class {
	case ParkedOnCard:
		return g.Cards.Probe(ctx, row, declaration)
	case ParkedOnPR:
		return g.PRs.Probe(ctx, row, declaration)
	case ParkedOnHost:
		return g.Hosts.Probe(ctx, row, declaration)
	case ParkedUntil:
		return g.Clocks.Probe(ctx, row, declaration)
	default:
		return ParkedObservation{}, errors.Errorf(ctx, "unknown park class %q", declaration.Class)
	}
}

// holdOrRecord compares the observation against the recorded baseline, or
// records a first sighting and holds.
func (g *parkedGate) holdOrRecord(
	ctx context.Context,
	row FlaggedRow,
	declaration ParkedDeclaration,
	observation ParkedObservation,
	closer string,
) (string, bool) {
	key := row.Key()
	hash := sha256hex(closer)
	baseline := g.Store.Load(ctx, key)
	if baseline != nil && baseline.SessionID == row.SessionID && baseline.CloserHash == hash {
		if g.boundedExpired(declaration, baseline) {
			// Deleting on open re-arms the hour, so a worker that repeats the
			// identical closer is held afresh instead of released on every tick.
			g.rememberPending(key, pendingBaseline{sessionID: row.SessionID, forget: true})
			return "", false
		}
		if baseline.Fingerprint == unreadFingerprint {
			// The park was recorded while its probe failed. This first readable
			// answer is the baseline, not movement, and the age keeps running.
			baseline.Fingerprint = observation.Fingerprint
			g.save(ctx, key, *baseline)
			return string(declaration.Class), true
		}
		merged, moved := mergeReadings(baseline.Fingerprint, observation.Fingerprint)
		observation.Fingerprint = merged
		if moved {
			// ⚠️ The advanced baseline is PENDING here, not written. Hold runs before
			// the caps and rate guards, so a row that is then refused must keep its
			// old fingerprint and retry next tick. The write happens in Opened, once
			// the reopen has actually succeeded.
			g.rememberPending(key, pendingBaseline{
				sessionID:   row.SessionID,
				declaration: declaration,
				observation: observation,
				hash:        hash,
			})
			return "", false
		}
		if merged != baseline.Fingerprint {
			// A reading that was unknown became known. Keep it, and keep the age.
			baseline.Fingerprint = merged
			g.save(ctx, key, *baseline)
		}
		return g.holdRecorded(declaration, baseline)
	}
	g.record(ctx, key, row.SessionID, declaration, observation, hash)
	return string(declaration.Class), true
}

// unreadFingerprint marks a bounded park recorded while its probe failed. No
// probe returns it: a readable pull request always yields the field separators.
const unreadFingerprint = ""

// boundedExpired reports whether a bounded park has reached MAX_AGE_S.
//
// The probe reads only head, review decision and state. A review that landed
// before the first probe, or a wait on CI, would never read as movement, and the
// worker did not declare the wait — so it is bounded rather than held forever.
func (g *parkedGate) boundedExpired(
	declaration ParkedDeclaration,
	baseline *ParkedBaseline,
) bool {
	return declaration.Bounded && g.now().Sub(baseline.FirstSeen) >= MAX_AGE_S
}

// unreadableExpired bounds a bounded park whose probe keeps failing, such as a
// mistyped pull request number. It records the first failure so the park has an
// age. A declared park is untouched: it holds for as long as its probe fails.
func (g *parkedGate) unreadableExpired(
	ctx context.Context,
	row FlaggedRow,
	declaration ParkedDeclaration,
	closer string,
) bool {
	if !declaration.Bounded {
		return false
	}
	key := row.Key()
	hash := sha256hex(closer)
	baseline := g.Store.Load(ctx, key)
	if baseline == nil || baseline.SessionID != row.SessionID || baseline.CloserHash != hash {
		g.record(
			ctx, key, row.SessionID, declaration,
			ParkedObservation{Fingerprint: unreadFingerprint}, hash,
		)
		return false
	}
	if !g.boundedExpired(declaration, baseline) {
		return false
	}
	g.rememberPending(key, pendingBaseline{sessionID: row.SessionID, forget: true})
	return true
}

// holdRecorded applies the expiry rule to a matching, unmoved baseline.
func (g *parkedGate) holdRecorded(
	declaration ParkedDeclaration,
	baseline *ParkedBaseline,
) (string, bool) {
	if declaration.Class == ParkedUntil && declaration.Deadline == nil &&
		g.now().Sub(baseline.FirstSeen) >= MAX_AGE_S {
		return "", false
	}
	return string(declaration.Class), true
}

// record writes a first-sighting baseline. A store failure is logged and never
// changes the answer: the next tick simply records again.
func (g *parkedGate) record(
	ctx context.Context,
	key string,
	sessionID string,
	declaration ParkedDeclaration,
	observation ParkedObservation,
	hash string,
) {
	baseline := ParkedBaseline{
		Class:       declaration.Class,
		Fingerprint: observation.Fingerprint,
		FirstSeen:   g.now(),
		SessionID:   sessionID,
		CloserHash:  hash,
	}
	g.save(ctx, key, baseline)
}

// save writes a baseline, logging a store failure.
func (g *parkedGate) save(ctx context.Context, key string, baseline ParkedBaseline) {
	if err := g.Store.Save(ctx, key, baseline); err != nil {
		g.Logf("parked gate: save baseline for %s failed: %v", key, err)
	}
}

// holdNoDeclaration holds a row whose closer declares no `⏰ Ends:` until
// something moved since the last open, or noDeclarationHold elapsed.
//
// The observable is the session's own event stream: a resumed turn appends to
// it, so a size that differs from the recorded baseline means the session did
// work this tick has not seen. The task page's `# Progress` hash is the second
// signal, because a sibling or the operator can move a page without the session
// writing anything at all.
//
// ⚠️ A first sighting holds. That is what makes the hold survive its own
// reopen: Opened deletes the baseline, so the tick after the reopen records the
// transcript as it then stands — including the closer the reopen appended — and
// only growth AFTER that point counts as movement.
func (g *parkedGate) holdNoDeclaration(ctx context.Context, row FlaggedRow) (string, bool) {
	if stallGateOwns(row) {
		return "", false
	}
	fingerprint, ok := g.transcriptSize(row)
	if !ok {
		// An unreadable event stream is not evidence that nothing changed, so the
		// row keeps the clock resume rather than being held on a failed read.
		return "", false
	}
	key := row.Key()
	baseline := g.Store.Load(ctx, key)
	if baseline == nil || baseline.Class != ParkedNoDeclaration ||
		baseline.SessionID != row.SessionID {
		g.recordNoDeclaration(ctx, key, row, fingerprint)
		return string(ParkedNoDeclaration), true
	}
	if baseline.Fingerprint != fingerprint || baseline.ProgressHash != row.ProgressHash {
		// Movement earned the row a turn. The baseline is cleared only once the
		// reopen succeeds (Opened), so a row refused by caps keeps the movement and
		// retries on the next tick instead of going dark for another hour.
		g.rememberPending(key, pendingBaseline{sessionID: row.SessionID, forget: true})
		return "", false
	}
	if g.now().Sub(baseline.FirstSeen) >= noDeclarationHold {
		g.rememberPending(key, pendingBaseline{sessionID: row.SessionID, forget: true})
		return "", false
	}
	return string(ParkedNoDeclaration), true
}

// evaluateNoDeclaration mirrors holdNoDeclaration without any write or pending
// entry, so GET /api/1.0/openable reports the verdict the tick would reach.
func (g *parkedGate) evaluateNoDeclaration(ctx context.Context, row FlaggedRow) (string, bool) {
	if stallGateOwns(row) {
		return "", false
	}
	fingerprint, ok := g.transcriptSize(row)
	if !ok {
		return "", false
	}
	baseline := g.Store.Load(ctx, row.Key())
	if baseline == nil || baseline.Class != ParkedNoDeclaration ||
		baseline.SessionID != row.SessionID {
		return string(ParkedNoDeclaration), true
	}
	if baseline.Fingerprint != fingerprint || baseline.ProgressHash != row.ProgressHash {
		return "", false
	}
	if g.now().Sub(baseline.FirstSeen) >= noDeclarationHold {
		return "", false
	}
	return string(ParkedNoDeclaration), true
}

// recordNoDeclaration writes a first sighting for a no-declaration hold. A
// store failure is logged and never changes the answer: the next tick records
// again, exactly as the parked baseline does.
func (g *parkedGate) recordNoDeclaration(
	ctx context.Context,
	key string,
	row FlaggedRow,
	fingerprint string,
) {
	baseline := ParkedBaseline{
		Class:        ParkedNoDeclaration,
		Fingerprint:  fingerprint,
		ProgressHash: row.ProgressHash,
		FirstSeen:    g.now(),
		SessionID:    row.SessionID,
	}
	if err := g.Store.Save(ctx, key, baseline); err != nil {
		g.Logf("parked gate: save no-declaration baseline for %s failed: %v", key, err)
	}
}

// transcriptSize returns the byte size of the row's session event stream as a
// fingerprint. A missing or unreadable file yields false, which the caller reads
// as "cannot tell" and never as "unchanged".
func (g *parkedGate) transcriptSize(row FlaggedRow) (string, bool) {
	if row.SessionID == "" || !uuidPattern.MatchString(row.SessionID) {
		return "", false
	}
	info, err := os.Stat(filepath.Join(g.SessionsDir, row.SessionID, sessionEventsName))
	if err != nil {
		return "", false
	}
	return strconv.FormatInt(info.Size(), 10), true
}

// stallGateOwns reports whether the progress-stall gate is the better holder for
// this row, in which case the no-declaration hold yields.
//
// The stall gate covers exactly a task row in execution with an open box, and it
// holds that row AND posts an escalation card once `# Progress` has not moved for
// progressStallThreshold. The park gate runs before it, so holding here would
// shadow the card and trade an operator signal for a silent hour. The predicates
// are deliberately the stall gate's own three clauses, not a re-derivation.
func stallGateOwns(row FlaggedRow) bool {
	return row.Kind == "task" &&
		row.Phase == "execution" &&
		sweepgate.OpenBoxCount(row.Met) >= 1
}

// now mirrors FlaggedTick.now().
func (g *parkedGate) now() time.Time {
	if g.Now == nil {
		return time.Now()
	}
	return g.Now.Now().Time()
}

// sha256hex returns the sha256 hex of text.
func sha256hex(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}
