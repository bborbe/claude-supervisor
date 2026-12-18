// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost

import "strings"

// ReloadRouteVerdict returns (refusal, note) for a card that offers /reload-plugins.
//
// Four outcomes:
//   - no /reload-plugins anywhere            → (nil, nil)
//   - /reload-plugins, no --subject          → refusal
//   - /reload-plugins, subject live          → refusal: the manager can run /supervisor:restart itself
//   - /reload-plugins, subject absent/unknown → accepted, with the "no addressable session" note
//
// subjectLive is the result of SubjectLive(subject, rows): true → live, false/nil → not live.
func ReloadRouteVerdict(options []Option, payload, subject string, subjectLive *bool) (*string, *string) {
	if !NamesReloadRoute(options, payload) {
		return nil, nil
	}
	subject = strings.TrimSpace(subject)
	if subject == "" {
		refusal := "--subject is required when an option or payload names /reload-plugins: " +
			"the route rule cannot tell whether the target session is addressable without it. " +
			"Pass --subject <sid>, or drop the reload option."
		return &refusal, nil
	}
	if subjectLive != nil && *subjectLive {
		refusal := "session " + subject + " is addressable, so the route is /supervisor:restart " +
			subject + " — a script the asking manager runs itself. Offering /reload-plugins " +
			"spends the operator's attention on a route the manager could have taken. Replace " +
			"the option, or re-run with --force if the reload really is the only route."
		return &refusal, nil
	}
	note := "no addressable session for " + subject + " — /reload-plugins is the remaining route"
	return nil, &note
}

// WideReachRefusal refuses a deciding card when the asking task waits on a wide-reach
// decision.
//
// The resolver returns four verdicts and this maps them: pending → refuse; scan-failed
// → refuse (the lookup failed, so we do not know); no-task / none / accepted → allow.
//
// ⚠️ Refusing `no-task` blocks every script- and cron-posted card fleet-wide; allowing
// `scan-failed` is the fail-open hole this exists to close.
func WideReachRefusal(options []Option, result ResolverResult, resolverAvailable bool) *string {
	// A card with no options asks nothing — the announcement route.
	if len(options) == 0 {
		return nil
	}
	if !resolverAvailable {
		refusal := "the wide-reach decision resolver is unavailable, so this card " +
			"cannot be checked. Re-run with --force if the card is deliberate."
		return &refusal
	}
	switch result.Status {
	case StatusNoTask, StatusNone, StatusAccepted:
		return nil
	case StatusPending:
		refusal := "this card asks for a decision, and the asking task has a " +
			"wide-reach decision pending (" + result.Record + "). A " +
			"one-way door with wide reach gets a written decision record and " +
			"an interactive talk-through, never a board card — see " +
			"`One-Way and Two-Way Door Decisions` § Where the decision is " +
			"made. Post the wait-only announcement instead, or re-run with " +
			"--force if the card is deliberate."
		return &refusal
	default:
		refusal := "the wide-reach decision check could not run (" + result.Reason + "), " +
			"so this card cannot be verified against the rule. Re-run with " +
			"--force if the card is deliberate."
		return &refusal
	}
}
