package pkg

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"
)

// ParkWaker wakes a manager when a gate parks for a worker it spawned.
//
// ⚠️ **The pane wake cannot do this.** `claude-supervisor`'s `manager-wake.py`
// types into a WezTerm pane. A live manager has no pane when it runs headless
// (`scripts/manager-wake.py:520-527` prints `HEADLESS`), and a manager that is
// mid-turn is refused by `pane-wake-guard.py:157` (`skip:spinner`). The two
// populations this wake exists for — headless and busy — are exactly the two
// the pane path cannot reach. This daemon holds the child's stdin, so it can
// write a turn where no pane exists.
//
// ⚠️ **A wake is not an authorisation.** The text says so, and the wake never
// answers a gate: it only makes the manager's next turn happen sooner.
//
// The record matters as much as the wake. A wake that cannot be observed
// cannot be measured, so every decision — delivered, coalesced, no manager,
// dead manager, send failed — writes one line carrying `ts`, `manager_id`,
// `gate_id` and the coalesced count.
type ParkWaker interface {
	// Wake asks the manager of parkedSessionID to take a turn. It never returns
	// an error for a park it chose not to wake: a missing manager is a recorded
	// decision, not a failure of the park registration that called it.
	Wake(ctx context.Context, parkedSessionID, gateID string) error
}

const (
	// ParkWakeWindow is the per-manager coalescing window.
	//
	// A worker that parks three gates in a second must cost its manager one
	// turn, not three, and a wake that keeps re-firing is the hot loop the cap
	// exists to prevent. Wakes suppressed inside the window are counted, so a
	// suppressed wake is visible rather than invisible.
	ParkWakeWindow = 60 * time.Second

	// ParkWakeDelivered and its siblings name every outcome the record carries,
	// so a probe asserts on the same string the operator reads.
	ParkWakeDelivered        = "delivered"
	ParkWakeCoalesced        = "coalesced"
	ParkWakeNoManager        = "no-manager"
	ParkWakeDeadManager      = "dead-manager"
	ParkWakeSelfManager      = "self-manager"
	ParkWakeSendFailed       = "send-failed"
	ParkWakeRosterUnreadable = "roster-unreadable"
	// ParkWakeUnrecorded is the resolution outcome when the roster holds a row
	// for the parked session but no durable record of its spawner.
	//
	// It is NOT ParkWakeNoManager. A manager may well exist; the ledger simply
	// never recorded who spawned this session, so the resolver cannot say. The
	// two outcomes were one token until this split, which is why a 100 %
	// no-manager share read as "the fleet has no managers" rather than "the
	// roster drops the parent".
	ParkWakeUnrecorded = "unrecorded"
)

// WakeRecord is one line of the wake ledger.
//
// ⚠️ `gate_id` is the join to the park, `manager_id` is the session that was
// woken, and `coalesced` is how many wakes this delivery absorbed. Without the
// last field a suppressed wake is indistinguishable from a wake that never
// fired, which is the blindness this record exists to remove.
type WakeRecord struct {
	TS        time.Time `json:"ts"`
	ManagerID string    `json:"manager_id"`
	GateID    string    `json:"gate_id"`
	// SessionID is the parked session this wake was for.
	//
	// It is the join back to the roster row that resolves the manager. Without
	// it a record says a resolution failed but not for whom, so a replay cannot
	// attribute the outcome and the share is measurable only as a total.
	SessionID string `json:"session_id"`
	Result    string `json:"result"`
	Coalesced int    `json:"coalesced"`
	// Reason is the resolution token behind a FLEET-FALLBACK delivery:
	// `dead-manager`, `unrecorded` or `no-manager`.
	//
	// It exists because Result alone cannot tell a genuine spawner delivery from
	// a fallback one — both record `delivered` — so a fleet wake that arrived
	// because the spawner read dead was indistinguishable from a correct wake to
	// the spawner, and which branch fired was unrecoverable after the fact.
	// Empty for a spawner delivery, which needs no explanation.
	Reason string `json:"reason,omitempty"`
}

// WakeRecorder appends one WakeRecord.
type WakeRecorder interface {
	Record(ctx context.Context, record WakeRecord) error
}

// FileWakeRecorder appends JSON lines to Path, creating the directory on first
// write. It is the default recorder; a test passes its own.
type FileWakeRecorder struct {
	Path string
}

// Record appends one line. The file is opened per write rather than held open,
// because a daemon that keeps a descriptor across a log rotation writes to the
// rotated file for ever.
func (r *FileWakeRecorder) Record(ctx context.Context, record WakeRecord) error {
	if r == nil || r.Path == "" {
		return nil
	}
	// ⚠️ A relative path writes wherever the daemon's cwd happens to be — under
	// launchd that is `/`, where the mkdir fails and every record is lost. The
	// resolver below returns an absolute path; anything else is refused loudly
	// rather than dropped, because a record that cannot be written is not
	// evidence and must not read as one.
	if !filepath.IsAbs(r.Path) {
		err := errors.Errorf(ctx, "park-wake record path %q is not absolute", r.Path)
		log.Printf("park wake record refused: %v", err)
		return err
	}
	if err := os.MkdirAll(filepath.Dir(r.Path), 0o750); err != nil {
		return errors.Wrapf(ctx, err, "create park-wake directory for %s failed", r.Path)
	}
	file, err := os.OpenFile(r.Path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return errors.Wrapf(ctx, err, "open park-wake record %s failed", r.Path)
	}
	defer file.Close()
	encoded, err := json.Marshal(record)
	if err != nil {
		return errors.Wrapf(ctx, err, "encode park-wake record failed")
	}
	if _, err := file.Write(append(encoded, '\n')); err != nil {
		return errors.Wrapf(ctx, err, "write park-wake record %s failed", r.Path)
	}
	return nil
}

// TurnSender writes one turn to a session this daemon holds.
//
// It is the Supervisor's `Send`, narrowed to what a wake needs, so a test can
// supply a real recorder of turns instead of a mock of the supervisor.
type TurnSender interface {
	Send(ctx context.Context, id string, text string) error
}

// ParkWake is the concrete ParkWaker: resolve the spawner, coalesce, write.
type ParkWake struct {
	Sender   TurnSender
	Roster   Roster
	Liveness Liveness
	Clock    libtime.CurrentDateTimeGetter
	Recorder WakeRecorder
	// ExpectedTier resolves the manager that MUST answer the park (goal → topic →
	// fleet). The wake targets it, not the spawner: the answer path refuses a
	// non-tier caller, so waking the spawner would leave the expected tier
	// unwoken and strand the worker on the 15-minute deny. Nil keeps the spawner
	// wake, which is the pre-enforcement behaviour.
	ExpectedTier AnswerTierResolver
	// Window defaults to ParkWakeWindow when zero.
	Window time.Duration

	mutex sync.Mutex
	// last holds the newest delivery per manager, and the count suppressed
	// since it. Guarded by mutex: wakes run on the park's own goroutine and
	// parks arrive concurrently.
	last map[string]wakeState
}

type wakeState struct {
	at        time.Time
	coalesced int
}

// Wake resolves the manager of the parked session and writes one turn to it,
// coalescing inside Window.
func (w *ParkWake) Wake(ctx context.Context, parkedSessionID, gateID string) error {
	if w == nil || w.Sender == nil {
		return nil
	}
	now := w.clock().Now().Time()
	managerID, result, fallbackReason, err := w.resolveManager(ctx, parkedSessionID)
	if err != nil {
		w.record(ctx, WakeRecord{
			TS: now, SessionID: parkedSessionID, GateID: gateID, Result: ParkWakeRosterUnreadable,
		})
		return nil
	}
	if result != "" {
		w.record(ctx, WakeRecord{
			TS: now, ManagerID: managerID, SessionID: parkedSessionID, GateID: gateID, Result: result,
		})
		return nil
	}

	w.mutex.Lock()
	state, seen := w.last[managerID]
	if seen && now.Sub(state.at) < w.window() {
		state.coalesced++
		w.last[managerID] = state
		w.mutex.Unlock()
		w.record(ctx, WakeRecord{
			TS: now, ManagerID: managerID, SessionID: parkedSessionID, GateID: gateID,
			Result: ParkWakeCoalesced, Coalesced: state.coalesced, Reason: fallbackReason,
		})
		return nil
	}
	// Reserve the slot BEFORE releasing the lock. Two parks arriving together
	// both read "no recent wake" if the check and the write are not one step, and
	// both send — the cap would then hold only for sequential parks, which is not
	// the case it exists for.
	if w.last == nil {
		w.last = map[string]wakeState{}
	}
	w.last[managerID] = wakeState{at: now, coalesced: 0}
	w.mutex.Unlock()

	// A fallback recipient did not spawn this worker, so the text must not claim
	// it did: the recipient's own-park-check refuses that worker, and a wake
	// saying "a worker you spawned" sends it looking for an ownership it has not
	// got. Measured 2026-12-11 — a fleet manager woken this way refused every one.
	text := ParkWakeMessageText(parkedSessionID, gateID)
	if fallbackReason != "" {
		text = ParkWakeSpawnerlessMessageText(parkedSessionID, gateID, fallbackReason)
	}
	if err := w.Sender.Send(ctx, managerID, text); err != nil {
		// Release the reservation so the next park retries instead of being
		// coalesced against a wake that never landed. The record is written and
		// the error is NOT returned: the park itself registered successfully, and
		// failing the caller would make a wake failure look like a park failure.
		w.mutex.Lock()
		delete(w.last, managerID)
		w.mutex.Unlock()
		w.record(ctx, WakeRecord{
			TS: now, ManagerID: managerID, SessionID: parkedSessionID, GateID: gateID,
			Result: ParkWakeSendFailed, Reason: fallbackReason,
		})
		return nil
	}

	w.record(ctx, WakeRecord{
		TS: now, ManagerID: managerID, SessionID: parkedSessionID, GateID: gateID,
		Result: ParkWakeDelivered, Reason: fallbackReason,
	})
	return nil
}

// resolveManager returns the live manager of the parked session, or the result
// token that explains why there is none. An empty result means "wake this id".
//
// The third value is the FALLBACK REASON: empty when the manager came from the
// roster's recorded spawner or from a non-fleet tier, and the result token when
// the fleet session is being used because the roster yielded no usable parent.
// It is carried separately from the result so a fallback delivery keeps BOTH its
// `delivered`/`send-failed` outcome and the reason it fell back — returning the
// token as the result instead would have made a sent wake read as a decision not
// to send, which is what the record looked like before this split.
func noParentAnswer(fleetFallback, result string) (string, string, string, error) {
	if fleetFallback != "" {
		return fleetFallback, "", result, nil
	}
	return "", result, "", nil
}

// rosterParent returns the roster row's recorded spawner, and whether a row was found.
// A nil roster and an absent row are both "cannot say", which the caller records as
// ParkWakeUnrecorded rather than as "no manager".
func (w *ParkWake) rosterParent(ctx context.Context, parkedSessionID string) (*string, bool, error) {
	if w.Roster == nil {
		return nil, false, nil
	}
	rows, err := w.Roster.List(ctx)
	if err != nil {
		return nil, false, errors.Wrapf(ctx, err, "list roster for park wake failed")
	}
	for _, row := range rows {
		if row.SessionID == parkedSessionID {
			return row.ParentSession, true, nil
		}
	}
	return nil, false, nil
}

func (w *ParkWake) resolveManager(
	ctx context.Context,
	parkedSessionID string,
) (managerID string, result string, fallbackReason string, err error) {
	// The manager that MUST answer the park is the wake target. Waking the spawner
	// is what let it answer, and the answer path now refuses it, so an unresolved
	// tier falls back to the spawner below rather than waking the wrong session.
	//
	// ⚠️ A `fleet` answer from the resolver is a FALLBACK, not a measurement of ownership.
	// `resolve()` answers `fleet` on three different inputs — no task row names the worker,
	// a row exists but no goal or topic manager keeps it, and the goal/topic rung is not
	// live — so it never proves the fleet tier is right. The roster's recorded spawner is
	// the better answer whenever there is a usable one: measured 2026-12-04 on worker
	// `bd67ad5c`, whose spawn named a vault and a label but no task, so its row gained
	// `claude_session_id` only 16 minutes later and the fleet answer won before the roster
	// was ever consulted. The fleet session is therefore held and used wherever the roster
	// yields no usable parent — including a DEAD spawner, which is the strongest argument
	// for the fleet rung rather than against it.
	fleetFallback := ""
	if w.ExpectedTier != nil {
		probeCtx, cancel := context.WithTimeout(ctx, answerTierProbeTimeout)
		tier, readFailure := w.ExpectedTier.Resolve(probeCtx, parkedSessionID, parkedSessionID)
		cancel()
		if readFailure == "" && tier.Expected != "" {
			if tier.Tier != AnswerTierFleet {
				return tier.Expected, "", "", nil
			}
			fleetFallback = tier.Expected
		}
	}
	parent, found, rosterErr := w.rosterParent(ctx, parkedSessionID)
	if rosterErr != nil {
		return "", "", "", rosterErr
	}
	if !found {
		// No roster row, or no roster to read: the parent cannot be resolved, which is
		// not the same as knowing there is none.
		return noParentAnswer(fleetFallback, ParkWakeUnrecorded)
	}
	if parent == nil {
		// A present row with no parent is genuinely parentless — nobody to wake, and
		// that is a measurement rather than a gap.
		return noParentAnswer(fleetFallback, ParkWakeNoManager)
	}
	if *parent == ParentSessionUnrecorded {
		// The roster holds the row but the ledger never recorded its spawner. That is
		// not "no manager" — one may well exist — it is "cannot say", and folding it
		// into no-manager is what hid this defect behind a 100 % share.
		return noParentAnswer(fleetFallback, ParkWakeUnrecorded)
	}
	if *parent == parkedSessionID {
		return *parent, ParkWakeSelfManager, "", nil
	}
	if w.Liveness != nil {
		live, liveErr := w.Liveness.Live(ctx)
		// A nil map with a nil error means the probe could not run; it is never
		// read as "nothing is live". An unreadable probe does not suppress the
		// wake — a missed wake re-arms through the gate, and suppressing on a
		// blind probe would silence the whole mechanism during a store outage.
		if liveErr == nil && live != nil {
			if _, ok := live[*parent]; !ok {
				return noParentAnswer(fleetFallback, ParkWakeDeadManager)
			}
		}
	}
	return *parent, "", "", nil
}

func (w *ParkWake) window() time.Duration {
	if w.Window > 0 {
		return w.Window
	}
	return ParkWakeWindow
}

func (w *ParkWake) clock() libtime.CurrentDateTimeGetter {
	if w.Clock != nil {
		return w.Clock
	}
	return libtime.NewCurrentDateTime()
}

// record writes one line and never fails the wake: a wake that happened must
// not be reported as failed because its ledger was unwritable. It does LOG the
// failure — a record that vanishes silently is how a broken path went unnoticed
// through a release.
func (w *ParkWake) record(ctx context.Context, record WakeRecord) {
	if w.Recorder == nil {
		return
	}
	if err := w.Recorder.Record(ctx, record); err != nil {
		log.Printf("park wake record failed: %v", err)
	}
}

// ParkWakeMessageText formats the wake turn for the manager that SPAWNED the
// parked worker. It is deliberately narrow: it names the worker and the gate, it
// does not answer the gate, and it says a wake is not an authorisation — the same
// rule the fleet pusher's message follows.
func ParkWakeMessageText(parkedSessionID, gateID string) string {
	return "Parked gate wake: a permission gate is parked for a worker you spawned (" +
		shortSessionID(parkedSessionID) + ", gate " + gateID + "). Answer it from your gate feed. " +
		"Nothing was authorised on your behalf and this is not a green light past any gate."
}

// ParkWakeSpawnerlessMessageText formats the wake turn for a recipient that did
// NOT spawn the parked worker — the fleet fallback, used when the roster yields
// no live spawner.
//
// It must not say "a worker you spawned". The recipient's own-park-check refuses
// a worker the ledger does not attribute to it, so the claim points it at an
// ownership it does not hold — measured 2026-12-11, a fleet manager woken this
// way refused every one of the four it received. It names the worker, the gate
// and why the spawner was not woken, so the recipient can judge whether the
// fallback is its to answer.
func ParkWakeSpawnerlessMessageText(parkedSessionID, gateID, reason string) string {
	return "Parked gate wake: a permission gate is parked for worker " +
		shortSessionID(parkedSessionID) + " (gate " + gateID + "), whose spawner could not be woken (" +
		reason + "). Answer it from your gate feed if it is yours to answer. Nothing was authorised " +
		"on your behalf and this is not a green light past any gate."
}

// ParkWakeRecordPath resolves the wake ledger's absolute path.
//
// ⚠️ `-state-dir` defaults to "" and the launchd job passes no flag, so a bare
// `filepath.Join(stateDir, …)` yields a RELATIVE path. Under launchd the daemon's
// cwd is `/`, the mkdir fails, and every wake decision is lost. Measured
// 2026-11-28 on v0.71.0: a held park produced no record and no log line, while
// the fix itself was live.
func ParkWakeRecordPath(stateDir string) string {
	base := stateDir
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		base = filepath.Join(home, ".claude", "state", "claude-wrapper")
	}
	return filepath.Join(base, "park-wake", "wakes.jsonl")
}

// SetParkWaker installs the manager wake. It is set after construction because
// the waker needs the roster, which is built on top of this supervisor.
func (s *supervisor) SetParkWaker(waker ParkWaker) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.parkWaker = waker
}

// wakeParkOwner asks the parked session's manager to take a turn.
//
// It runs only for a park the policy did NOT release: a park answered in-process
// has nobody waiting, and waking a manager for it would spend a turn on work
// that is already done.
func (s *supervisor) wakeParkOwner(ctx context.Context, id string, question Question) {
	s.mutex.RLock()
	waker := s.parkWaker
	s.mutex.RUnlock()
	if waker == nil {
		return
	}
	if err := waker.Wake(ctx, id, question.RequestID); err != nil {
		log.Printf("park wake for session %s gate %s failed: %v", id, question.RequestID, err)
	}
}
