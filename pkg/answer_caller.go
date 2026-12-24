// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
)

// AnswerCaller is what local state — the per-session manager registration and the
// session registry — says about a session that calls answer_permission.
//
// It is read WITHOUT the vault index, so it still answers when the vault index
// cannot be read: the cannot-tell fallback uses it to decide whether a caller is
// a live, registered manager session.
type AnswerCaller struct {
	// Registered is true when the caller has a manager registration whose branch
	// is a manager tier: goal, topic or fleet.
	Registered bool
	// Branch is the registration's branch (`goal`, `topic`, `fleet`), read even
	// when the branch is not a manager tier so a refusal can name it.
	Branch string
	// Subject is the registration's subject (the goal or topic title, or
	// `Fleet Manager`).
	Subject string
	// Live is true when the session registry lists the caller and its process is
	// proven alive.
	Live bool
}

// localAnswerCaller is the local-state reader behind LocalAnswerCaller. The two
// reads are fields so a spec can drive the registration and liveness verdicts
// without a live registration directory or session registry; a nil field falls
// back to the live read.
type localAnswerCaller struct {
	registration func(sessionID string) (subject, branch, reason string)
	liveness     func() (map[string]sessionidentity.Entry, bool)
}

// resolve reads the caller's manager registration and liveness. The caller's
// context bounds the liveness read: a cancelled answer must not start a
// registry walk, and the walk it does start is cut short with it.
func (c localAnswerCaller) resolve(ctx context.Context, callerID string) (AnswerCaller, string) {
	if ctx == nil {
		return AnswerCaller{}, "the local manager read has no context"
	}
	if ctx.Err() != nil {
		return AnswerCaller{}, "the local manager read was cancelled"
	}
	registration := c.registration
	if registration == nil {
		registration = ManagerRegistration
	}
	liveness := c.liveness
	if liveness == nil {
		liveness = func() (map[string]sessionidentity.Entry, bool) {
			return sessionidentity.NewRegistry("").ReadContext(ctx)
		}
	}
	if strings.TrimSpace(callerID) == "" {
		return AnswerCaller{}, "the caller session id is empty"
	}
	subject, branch, why := registration(callerID)
	if why != "" {
		return AnswerCaller{}, fmt.Sprintf(
			"the caller's manager registration could not be read: %s", why,
		)
	}
	switch branch {
	case "goal", "topic", "fleet":
	default:
		return AnswerCaller{Branch: branch, Subject: subject}, fmt.Sprintf(
			"the caller's registration branch %q is not a manager tier", branch,
		)
	}
	entries, ok := liveness()
	if !ok {
		return AnswerCaller{}, "the session registry could not be read"
	}
	entry, found := entries[callerID]
	if !found {
		return AnswerCaller{}, "the session registry does not list the caller"
	}
	if entry.Alive == nil || !*entry.Alive {
		return AnswerCaller{}, "the caller's session is not proven live"
	}
	return AnswerCaller{Registered: true, Branch: branch, Subject: subject, Live: true}, ""
}

// LocalAnswerCaller reads a caller's manager registration and liveness from local
// state only: the registration file under the manager state dir and the session
// registry. It returns a non-empty failure reason when that local read cannot be
// made — a failed local read refuses, never accepts.
//
// A registration counts only when its session is live: a registration file whose
// session is absent from the registry, or whose registry entry is not proven
// alive, is refused.
func LocalAnswerCaller(ctx context.Context, callerID string) (AnswerCaller, string) {
	return localAnswerCaller{}.resolve(ctx, callerID)
}

// callerResolver returns the injected caller resolver, or the live local reader.
func (s *RosterToolServer) callerResolver() func(context.Context, string) (AnswerCaller, string) {
	if s.CallerResolver != nil {
		return s.CallerResolver
	}
	return LocalAnswerCaller
}

// callerAnswersTarget reports whether the caller is the manager the card's
// current target names: the Fleet Manager for `fleet`, the topic manager for
// `topic:<title>`, the goal manager for `goal:<title>`.
//
// The target is the store's own tier vocabulary, read from local state (the
// caller's manager registration), so no vault index is needed.
func (s *RosterToolServer) callerAnswersTarget(
	ctx context.Context,
	target string,
	callerID string,
) bool {
	target = strings.TrimSpace(target)
	callerID = strings.TrimSpace(callerID)
	if target == "" || callerID == "" {
		return false
	}
	caller, failure := s.callerResolver()(ctx, callerID)
	if failure != "" || !caller.Registered || !caller.Live {
		return false
	}
	switch {
	case target == "fleet":
		return caller.Branch == "fleet"
	case strings.HasPrefix(target, "goal:"):
		return caller.Branch == "goal" &&
			strings.EqualFold(
				strings.TrimSpace(caller.Subject),
				strings.TrimSpace(strings.TrimPrefix(target, "goal:")),
			)
	case strings.HasPrefix(target, "topic:"):
		return caller.Branch == "topic" &&
			strings.EqualFold(
				strings.TrimSpace(caller.Subject),
				strings.TrimSpace(strings.TrimPrefix(target, "topic:")),
			)
	}
	return false
}

// refuseUnconfirmedAnswer returns the refusal text when a caller may not settle a
// park whose owner tier could not be read (cannot-tell), or "" when it may.
//
// On cannot-tell the answer is recorded only from a live, registered manager
// session (goal, topic or fleet) read from local state that does not need the
// vault index, and never from the parked worker itself. A failed local read
// refuses too.
func (s *RosterToolServer) refuseUnconfirmedAnswer(
	ctx context.Context,
	session *Session,
	callerID string,
	reason string,
) string {
	callerID = strings.TrimSpace(callerID)
	if callerID == "" {
		return fmt.Sprintf(
			"the owner tier could not be read (%s) and the caller session id is empty", reason,
		)
	}
	if callerID == session.ID {
		return fmt.Sprintf(
			"the parked worker %q cannot answer its own park while the owner tier could not be read (%s)",
			session.ID, reason,
		)
	}
	caller, failure := s.callerResolver()(ctx, callerID)
	if failure != "" {
		return fmt.Sprintf(
			"the owner tier could not be read (%s) and the caller's local manager state could not be read (%s)",
			reason, failure,
		)
	}
	if !caller.Registered || !caller.Live {
		return fmt.Sprintf(
			"the owner tier could not be read (%s) and the caller %q is not a live registered manager session",
			reason, callerID,
		)
	}
	return ""
}
