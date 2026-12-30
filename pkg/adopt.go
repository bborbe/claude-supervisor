// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"log"
	"os"
	"time"

	"github.com/bborbe/errors"
)

// AdoptReport is what one re-adoption pass did: the children it took over and
// the records it left behind, each with the reason it was not taken.
//
// A bare count cannot tell a clean restart from one that dropped rows — a
// successor that logged only "re-adopted 34" left the seven it pruned
// indistinguishable from seven that had already exited.
type AdoptReport struct {
	// Adopted is the id of every child this pass took over.
	Adopted []string
	// Skipped is one row per record this pass did not adopt.
	Skipped []AdoptSkip
}

// AdoptSkip names one record a re-adoption pass left behind.
type AdoptSkip struct {
	// ID is the record's own id. It is empty when the record carries none, in
	// which case Dir is the only name that identifies it.
	ID string
	// Dir is the store directory the record was read from.
	Dir string
	// Reason is why the record was not adopted.
	Reason string
}

// skip records one non-adoption and logs it, so the per-record line and the
// returned report can never disagree.
func (r *AdoptReport) skip(id, dir, reason string) {
	r.Skipped = append(r.Skipped, AdoptSkip{ID: id, Dir: dir, Reason: reason})
	log.Printf("job=adopt action=skip session=%q reason=%q dir=%s", id, reason, dir)
}

// SkippedSessions returns the name of every skipped record, falling back to the
// store directory where the record has no id. It is the summary line's payload.
func (r AdoptReport) SkippedSessions() []string {
	names := make([]string, 0, len(r.Skipped))
	for _, skipped := range r.Skipped {
		if skipped.ID != "" {
			names = append(names, skipped.ID)
			continue
		}
		names = append(names, skipped.Dir)
	}
	return names
}

// Adopt registers every child a previous daemon left running.
//
// It is what makes a restart cost a turn boundary rather than a turn. Each
// record names a pid and two endpoint paths; a pid that is still alive is a child
// that survived, and its state is rebuilt by replaying the event file from the
// beginning — state is derived from events, so a replay reconstructs exactly what
// the previous daemon reported, including a turn left open across the restart.
func (s *supervisor) Adopt(ctx context.Context) (AdoptReport, error) {
	report := AdoptReport{}
	records, err := s.store.List(ctx)
	if err != nil {
		return report, errors.Wrapf(ctx, err, "list session records failed")
	}
	for _, record := range records {
		if record.ID == "" {
			// A record with no id cannot be named, and Dir("") is the sessions
			// root — deriving a path from it would delete the whole store. It is
			// reported by the directory it was read from and left untouched.
			report.skip("", record.Dir, "record has no id")
			continue
		}
		if !processAlive(record.ChildPID) {
			// The child left while no daemon was watching. Before its record goes it
			// has one last thing to say: that the session ENDED. A dead child posts
			// nothing, so its last write is whatever it was doing when it died — a
			// `busy` that never ends reads as a stuck session rather than a finished
			// one. The token persisted at spawn is the only thing that authorises
			// this write.
			s.postExitedRecord(ctx, record)
			// Its local record has nothing left to serve — no stream, no stdin — so
			// keeping it would make every later list report a session that cannot be
			// reached.
			if removeErr := s.store.Remove(ctx, record.ID); removeErr != nil {
				log.Printf("WARNING: prune session %s failed: %v", record.ID, removeErr)
			}
			report.skip(record.ID, record.Dir, "child pid is not alive")
			continue
		}
		currentStart, stale := s.staleRecordStart(ctx, record)
		if stale {
			report.skip(record.ID, record.Dir, "record start time does not match the live pid")
			continue
		}
		if record.Multiplexer != nil {
			// A wrapper-owned PTY session has no stream to replay: the tmux server
			// surviving the restart is the live session. A missing socket means the
			// server is gone even if its pid was reused.
			if _, statErr := os.Stat(record.Multiplexer.Socket); statErr != nil {
				s.postExitedRecord(ctx, record)
				if removeErr := s.store.Remove(ctx, record.ID); removeErr != nil {
					log.Printf("WARNING: prune PTY session %s failed: %v", record.ID, removeErr)
				}
				report.skip(record.ID, record.Dir, "multiplexer socket is gone")
				continue
			}
			c := s.adoptedPTYChild(record, currentStart)
			s.mutex.Lock()
			s.sessions[record.ID] = c
			s.mutex.Unlock()
			//nolint:gosec // the multiplexer outlives every request; there is no request ctx to inherit
			go s.watchPTY(
				record.ID,
				record.Multiplexer.Socket,
				record.Multiplexer.SessionName,
				record.Multiplexer.ServerPID,
				nil,
			)
			//nolint:gosec // the watcher follows the child for its lifetime, not the request
			go s.watchPTYState(record.ID, record.Cwd)
			report.Adopted = append(report.Adopted, record.ID)
			continue
		}
		files, openErr := s.store.Open(ctx, record.ID)
		if openErr != nil {
			// Already named by a WARNING and not a silent path: the record stays
			// on disk for the next pass, so it is not counted as a skip.
			log.Printf("WARNING: adopt session %s failed: %v", record.ID, openErr)
			continue
		}
		// Re-resolved from the same options the spawn used, because an adopted child
		// parks on the same policy the spawning daemon applied. A zero PolicyContext
		// is not "no opinion" — it carries no rules, and the decider escalates
		// everything it cannot match, so every adopted park would wait for a manager
		// and then be denied by the timeout. That is the opposite of the in-process
		// behaviour, and it would apply to every session after every restart.
		policy, policyErr := s.resolvePolicy(ctx, record.Options)
		if policyErr != nil {
			// The child is already running. Refusing to adopt would orphan it, which
			// is the failure this path exists to remove, so it is adopted with no
			// rules and the loss is named — an empty rule set escalates rather than
			// silently allowing.
			log.Printf("WARNING: adopt session %s: policy unavailable: %v", record.ID, policyErr)
		}
		c := s.adoptedChild(record, files, policy, currentStart)
		s.wireInbox(c, record.Inbox)
		adoptedQuestion := s.restoreAdoptedQuestion(ctx, record, c)
		s.mutex.Lock()
		s.sessions[record.ID] = c
		s.mutex.Unlock()
		if adoptedQuestion != nil {
			// The deny timer is re-armed here, with the time remaining to the
			// ORIGINAL deadline (RequestedAt + PermissionTimeout). Without it the
			// adopted park has no daemon-side timeout at all: the child's own tool
			// hold runs out and returns its default, which grants an unapproved
			// permission — the defect this successor exists to prevent. The timer
			// loses to an answer by construction: the pending registry refuses a
			// second resolve, so a park already answered is never overwritten.
			s.scheduleTimeout(record.ID, c, *adoptedQuestion)
		}
		// The record poster starts before the tailer so the replayed events'
		// publishes have a consumer: without it an adopted child never posts its
		// record again, and its last record (from the previous daemon) ages out
		// while the session is still live.
		if s.recordWriter != nil {
			go c.runRecordPoster()
		}
		//nolint:gosec // the child outlives every request; there is no request ctx to inherit
		go c.tail(false)
		go c.watch()
		report.Adopted = append(report.Adopted, record.ID)
	}
	return report, nil
}

// adoptedChild rebuilds the in-memory child for a record that survived a
// restart. State is derived from events, so a replay reconstructs exactly what
// the previous daemon reported, including a turn left open across the restart.
func (s *supervisor) adoptedChild(
	record SessionRecord,
	files *SessionFiles,
	policy PolicyContext,
	currentStart time.Time,
) *child {
	return &child{
		id:           record.ID,
		owner:        s,
		pid:          record.ChildPID,
		procStart:    currentStart,
		now:          s.now,
		stdin:        files.Stdin,
		eventsPath:   files.EventsPath,
		subscribers:  map[int]chan Event{},
		tailDone:     make(chan struct{}),
		policy:       policy,
		ledger:       s.ledger,
		exitRecorder: s.exitRecorder,
		ctx:          s.ctx,
		taskResolver: s.policy.TaskResolver,
		openCards:    s.policy.OpenCards,
		// An adopted child posts its record through the same writer and the token
		// the previous daemon persisted at spawn — the controller keeps that
		// binding, so the successor needs no new registration. Leaving these unset
		// made publishRecord a no-op for every adopted child: after a restart the
		// session's record froze at the last write the dead daemon made, aged out
		// of the freshness window, and read `unknown` for the rest of its life.
		recordWriter:  s.recordWriter,
		ownerResolver: s.ownerResolver,
		ownerSourceID: record.ID,
		recordQueue:   make(chan ObservedRecord, 1),
		recordToken:   record.RecordToken,
		session: Session{
			ID:       record.ID,
			State:    StateStarting,
			Stall:    &Stall{},
			Controls: []Control{ControlMessage},
			Cwd:      record.Cwd,
			// Mode is what a board answer is checked against: a permission gate
			// releases only for a headless producer. Leaving it empty made every
			// adopted headless worker look like a tab worker, so an answer that
			// arrived during the restart gap was refused — the exact case this
			// change exists to make deliverable.
			Mode:      sessionMode(record.Options.Mode),
			Role:      RoleOrDefault(record.Options.Role),
			Owner:     record.Options.Owner,
			Launcher:  record.Options.Launcher,
			StartedAt: record.StartedAt,
		},
	}
}

// restoreAdoptedQuestion rebuilds a park that was open when the previous daemon
// died and registers it so a late answer is still deliverable.
//
// The tool that asked is a grandchild of the child, so it survived the restart
// too and is still polling for its answer — that is the case this restore exists
// for. It is not every case: a park can also be settled while no daemon is
// watching (the harness answers the prompt itself, or the child's tool releases
// it and its DELETE lands on the daemon that is stopping). Rebuilding that park
// lists a gate the child has already moved past, so the record alone is not
// enough to restore one — the transcript has to agree the call is still open.
func (s *supervisor) restoreAdoptedQuestion(
	ctx context.Context,
	record SessionRecord,
	c *child,
) *Question {
	if record.Question == nil {
		return nil
	}
	question := *record.Question
	if question.Kind == "" {
		// A record written before Kind was persisted carries none. The park is a
		// permission prompt, and leaving the kind empty makes the timeout's deny
		// fail the registry's kind check — so the timer would fire and write
		// nothing, handing the verdict back to the tool.
		question.Kind = AnswerKindPermission
	}
	if s.parkSettledWhileUnwatched(ctx, record, question) {
		// The call already carries a result, so nothing is waiting on this park.
		// Clearing the record here — rather than restoring the park and letting its
		// original deadline deny it much later — is what keeps pending_permissions
		// from listing a gate the child has moved past.
		if err := s.persistQuestion(ctx, record.ID, nil); err != nil {
			log.Printf(
				"WARNING: clear settled park %s for %s failed: %v",
				question.RequestID, record.ID, err,
			)
		}
		return nil
	}
	c.session.Question = &question
	c.session.Controls = []Control{ControlAnswer, ControlMessage}
	s.pending.Register(question.RequestID, question)
	return &question
}

// parkSettledWhileUnwatched reports whether a restored park's call already has a
// result in the child's transcript.
//
// The transcript is the authority because it is the child's own record of what
// happened while this daemon was not running: a tool_result carrying the park's
// tool_use id means the prompt was settled, whichever layer settled it. That is
// the same rule the roster derives state from — evidence from the stream, never
// a timestamp — applied to the one question a session record cannot answer.
//
// Every failure direction keeps the park. A read that errors, a record with no
// tool_use id, and a missing cwd are all "not settled": keeping a gate whose
// state could not be read costs a ghost, while dropping one that was still open
// would deny a live call — and the timeout still denies a restored park, so
// keeping it is the direction that cannot fail open.
func (s *supervisor) parkSettledWhileUnwatched(
	ctx context.Context,
	record SessionRecord,
	question Question,
) bool {
	if s.transcripts == nil || question.ToolUseID == "" || record.Cwd == "" {
		return false
	}
	cwd := record.Cwd
	answered, err := s.transcripts.Answered(ctx, record.ID, &cwd, question.ToolUseID)
	if err != nil {
		log.Printf(
			"WARNING: reconcile restored park %s for %s failed: %v",
			question.RequestID, record.ID, err,
		)
		return false
	}
	return answered
}
