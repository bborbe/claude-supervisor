// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

// SupervisorOption adjusts a supervisor at construction.
//
// Options exist so a dependency the supervisor can work without — the liveness
// probe today — does not widen the constructor for every caller. A supervisor
// built without one keeps its documented degradation rather than refusing to
// build.
type SupervisorOption func(*supervisor)

// WithLiveness gives the supervisor a liveness probe, so a resume of a session
// that is live but not held by this daemon is refused instead of starting a
// second writer on one conversation.
//
// Omitted, the foreign-live check in reserve is skipped: the supervisor then
// knows only its own children, which is exactly the gap this option closes.
func WithLiveness(liveness Liveness) SupervisorOption {
	return func(s *supervisor) {
		s.liveness = liveness
	}
}

// WithResumeHold gives the supervisor the session-holds check, so a resume of a
// session the operator holds — the durable mark a hand-resume writes before exec
// — is refused instead of spawning a competing headless child on the same
// conversation.
//
// Omitted, the hold check in reserve is skipped.
func WithResumeHold(hold ResumeHold) SupervisorOption {
	return func(s *supervisor) {
		s.hold = hold
	}
}

// WithResumeHoldBatch gives the supervisor the batched session-holds check, so a
// caller asking about many session ids pays one hold snapshot instead of one
// whole-registry read per id. Omitted, LaunchStates falls back to hold per id.
func WithResumeHoldBatch(hold ResumeHoldBatch) SupervisorOption {
	return func(s *supervisor) {
		s.holdBatch = hold
	}
}

// WithPsReader gives the supervisor a process-table reader, so a resume of a
// session held by a live process outside this daemon — a hand-resumed tab that
// neither the session registry nor the heartbeat store knows about — is refused
// instead of spawning a competing headless child on one conversation.
//
// Omitted, the process-holder check in reserve is skipped.
func WithPsReader(ps PsReader) SupervisorOption {
	return func(s *supervisor) {
		s.ps = ps
	}
}

// WithResumeLedger gives the supervisor the spawn-ledger lookup its resume path
// reads, so a resumed child starts in the configuration the session was spawned
// with — permission mode, allowed tools, launcher, model, policy and vault —
// instead of the wrapper defaults.
//
// Omitted, a resume keeps the defaults: the behaviour every build before this
// option had.
func WithResumeLedger(lookup LedgerLookup) SupervisorOption {
	return func(s *supervisor) {
		s.resumeLedger = lookup
	}
}

// WithTranscripts gives the supervisor the reader a restored park is reconciled
// against, so an adopt drops a park whose call already carries a result instead
// of listing it until its original deadline.
//
// Omitted, the supervisor builds the on-disk reader itself; a test supplies one
// so the reconciliation is exercised without a transcript tree.
func WithTranscripts(transcripts TranscriptReader) SupervisorOption {
	return func(s *supervisor) {
		s.transcripts = transcripts
	}
}

// WithAttentionURL gives the supervisor the attention controller's base URL, so
// a spawned child can be issued a token and the binding registered.
//
// Omitted, no token is minted and no registration is attempted: the child runs
// exactly as before and its answers read unverified. That degradation is
// deliberate — the controller is what makes a child verifiable, and a daemon
// that cannot reach it must still spawn.
func WithAttentionURL(url string) SupervisorOption {
	return func(s *supervisor) {
		s.attentionURL = url
	}
}

// WithSessionLocks gives the supervisor the lock set every other turn writer
// takes, so an inbox delivery is never written between two steps of a running
// sequence — where its result would be read as that step's close.
//
// It must be the same instance the handlers and the sequencer use. Omitted, a
// delivery respects no lock, which is correct only where nothing else writes
// turns.
func WithSessionLocks(locks *SessionLocks) SupervisorOption {
	return func(s *supervisor) {
		s.locks = locks
	}
}

// WithParkCauseReader gives the supervisor a reader for what the record says
// happened to a park, so a timeout denial names its cause instead of returning
// one sentence for two different failures.
//
// Omitted, the denial keeps its original wording: the cause is a measurement, and
// a daemon without the ledger still denies correctly.
func WithParkCauseReader(reader ParkCauseReader) SupervisorOption {
	return func(s *supervisor) {
		s.parkCauses = reader
	}
}

// WithSessionRecord gives the supervisor the writer that posts each child's
// observed record.
//
// ⚠️ The token the writer authenticates with is NOT supplied here: `childTokenEnv`
// already mints one per spawn and binds it at the controller for the child's
// answer arm, and the controller keeps exactly one token per session. A second
// mint would invalidate the first.
//
// Omitted, no record is written, which is the behaviour every build before this
// option had. A daemon with no attention URL mints no token either, so the two
// switch on together.
func WithSessionRecord(writer SessionRecordWriter) SupervisorOption {
	return func(s *supervisor) {
		s.recordWriter = writer
	}
}

// WithOwnerResolver gives the supervisor the resolver that fills each spawn's
// record owner (`goal:<title>`, `topic:<title>`, `fleet` or `operator`).
//
// Omitted, every spawn resolves to `fleet`, which is the owner today's routing
// falls back to for an unowned session.
func WithOwnerResolver(resolver OwnerResolver) SupervisorOption {
	return func(s *supervisor) {
		s.ownerResolver = resolver
	}
}
