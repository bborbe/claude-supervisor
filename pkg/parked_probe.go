// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"
)

// parkedProbeTimeout bounds one probe that shells out or reads the store.
const parkedProbeTimeout = 10 * time.Second

// parkedDialTimeout bounds one TCP dial of a declared host.
const parkedDialTimeout = 2 * time.Second

// ParkedObservation is one probe's reading of its observable.
type ParkedObservation struct {
	// Fingerprint identifies the observable's current state. The gate records
	// it and re-probes on a later tick; a changed fingerprint means the
	// observable moved.
	Fingerprint string
	// Satisfied reports that the observable the closer waits on has happened,
	// independent of any recorded fingerprint.
	Satisfied bool
}

// ParkedProbe observes one class's observable.
//
// An error means the observable could not be read. The caller holds the row
// on an error and never opens it.
type ParkedProbe interface {
	Probe(
		ctx context.Context,
		row FlaggedRow,
		declaration ParkedDeclaration,
	) (ParkedObservation, error)
}

// OpenCardsLister is the optional read half of an OpenCardReader that returns
// the open card items themselves. The card probe needs the item ids to match a
// card the closer names by id; an OpenCardReader that does not implement it
// still serves the session-keyed fallback.
type OpenCardsLister interface {
	OpenCards(ctx context.Context) ([]BoardItem, error)
}

// CardProbe observes whether the attention card a parked row waits on is still
// open.
type CardProbe struct {
	Cards OpenCardReader
}

// Probe reports whether the card the row waits on is still open.
//
// A declaration that names one or more card item ids is answered by those ids,
// so a card posted by another session (a manager, the fleet manager) holds the
// row just as the row session's own card does. A declaration naming no item id
// falls back to the row's own session, exactly as before.
//
// A nil reader, a named card with no lister to read it, or an empty session id
// on the fallback is an error rather than an "answered" observation: each means
// there is no card to look for, and holding on that basis would be a guess. A
// store read error is wrapped and returned, so the caller fails closed.
func (p CardProbe) Probe(
	ctx context.Context,
	row FlaggedRow,
	declaration ParkedDeclaration,
) (ParkedObservation, error) {
	if p.Cards == nil {
		return ParkedObservation{}, errors.Errorf(ctx, "attention store is not configured")
	}
	if len(declaration.CardIDs) > 0 {
		return p.probeNamedCards(ctx, declaration.CardIDs)
	}
	if row.SessionID == "" {
		return ParkedObservation{}, errors.Errorf(ctx, "row has no session id to look for a card")
	}
	ids, err := p.Cards.OpenSessionIDs(ctx)
	if err != nil {
		return ParkedObservation{}, errors.Wrapf(ctx, err, "read open attention cards failed")
	}
	if _, open := ids[row.SessionID]; open {
		return ParkedObservation{Fingerprint: "open"}, nil
	}
	return ParkedObservation{Fingerprint: "answered", Satisfied: true}, nil
}

// probeNamedCards reports whether any of the named cards is still open.
//
// The wait is satisfied only when every named card has left the open set, so a
// declaration naming two cards holds until both are answered.
func (p CardProbe) probeNamedCards(
	ctx context.Context,
	cardIDs []string,
) (ParkedObservation, error) {
	lister, ok := p.Cards.(OpenCardsLister)
	if !ok {
		return ParkedObservation{}, errors.Errorf(ctx, "card reader cannot list open cards by id")
	}
	cards, err := lister.OpenCards(ctx)
	if err != nil {
		return ParkedObservation{}, errors.Wrapf(ctx, err, "read open attention cards failed")
	}
	for _, card := range cards {
		for _, id := range cardIDs {
			if card.ItemID == id {
				return ParkedObservation{Fingerprint: "open"}, nil
			}
		}
	}
	return ParkedObservation{Fingerprint: "answered", Satisfied: true}, nil
}

// parkedReadingSeparator joins the readings of a declaration's pull requests.
const parkedReadingSeparator = ","

// unreadableReading stands in for a further pull request that could not be read.
const unreadableReading = "?"

// mergeReadings compares a recorded fingerprint with a new one, reading by
// reading. An unreadable reading on either side is unknown, not movement; merged
// keeps the known value of the two, so a later change is still seen.
func mergeReadings(recorded, observed string) (merged string, moved bool) {
	was := strings.Split(recorded, parkedReadingSeparator)
	now := strings.Split(observed, parkedReadingSeparator)
	if len(was) != len(now) {
		return observed, true
	}
	for i := range now {
		switch {
		case now[i] == unreadableReading:
			now[i] = was[i]
		case was[i] != unreadableReading && was[i] != now[i]:
			moved = true
		}
	}
	return strings.Join(now, parkedReadingSeparator), moved
}

// PRProbe observes the head, review decision and state of each pull request a
// declaration names.
type PRProbe struct {
	Runner CommandRunner
}

// Probe asks `gh pr view` for the three fields that make up the observable, once
// per named pull request, all inside one parkedProbeTimeout.
//
// The fingerprint joins every reading, so a change on any of them is movement. A
// further pull request that cannot be read contributes unreadableReading instead
// of failing the probe: a mistyped or inaccessible second reference must not hide
// the first one's review.
//
// Only the first pull request's terminal state satisfies the wait: a further one
// may be merged before the park began, and must not release the row every tick.
//
// The argv is fixed: the declaration contributes three separate elements and
// never a shell, so no token can become a flag. A runner failure, an
// undecodable body or an expired bound is an error and never a satisfied
// observation.
func (p PRProbe) Probe(
	ctx context.Context,
	_ FlaggedRow,
	declaration ParkedDeclaration,
) (ParkedObservation, error) {
	if p.Runner == nil {
		return ParkedObservation{}, errors.Errorf(ctx, "command runner is not configured")
	}
	probeCtx, cancel := context.WithTimeout(ctx, parkedProbeTimeout)
	defer cancel()
	observation, err := p.probeOne(ctx, probeCtx, declaration.PR)
	if err != nil {
		return ParkedObservation{}, err
	}
	for _, ref := range declaration.OtherPRs {
		other, err := p.probeOne(ctx, probeCtx, ref)
		if err != nil {
			other.Fingerprint = unreadableReading
		}
		observation.Fingerprint += parkedReadingSeparator + other.Fingerprint
	}
	return observation, nil
}

// probeOne reads one pull request. probeCtx carries the shared bound; ctx is the
// caller's, used to build errors.
func (p PRProbe) probeOne(
	ctx context.Context,
	probeCtx context.Context,
	ref PullRequestRef,
) (ParkedObservation, error) {
	var payload struct {
		HeadRefOID     string `json:"headRefOid"`
		ReviewDecision string `json:"reviewDecision"`
		State          string `json:"state"`
	}
	if err := viewPullRequest(
		ctx, probeCtx, p.Runner, ref, "headRefOid,reviewDecision,state", &payload,
	); err != nil {
		return ParkedObservation{}, err
	}
	return ParkedObservation{
		Fingerprint: payload.HeadRefOID + "|" + payload.ReviewDecision + "|" + payload.State,
		Satisfied:   payload.State == "MERGED" || payload.State == "CLOSED",
	}, nil
}

// viewPullRequest reads fields of one pull request into payload through a fixed
// `gh pr view` argv. probeCtx bounds the read; ctx is used to build errors.
func viewPullRequest(
	ctx context.Context,
	probeCtx context.Context,
	runner CommandRunner,
	ref PullRequestRef,
	fields string,
	payload any,
) error {
	out, err := runner.Run(
		probeCtx,
		"gh", "pr", "view",
		strconv.Itoa(ref.Number),
		"--repo", ref.Owner+"/"+ref.Repo,
		"--json", fields,
	)
	if err != nil {
		return errors.Wrapf(
			ctx, err, "read pull request %s/%s#%d failed",
			ref.Owner, ref.Repo, ref.Number,
		)
	}
	if probeErr := probeCtx.Err(); probeErr != nil {
		return errors.Wrapf(ctx, probeErr, "probe pull request timed out")
	}
	if err := json.Unmarshal(out, payload); err != nil {
		return errors.Wrapf(
			ctx, err, "decode pull request %s/%s#%d failed",
			ref.Owner, ref.Repo, ref.Number,
		)
	}
	return nil
}

// HostProbe observes whether a declared host accepts a TCP connection.
type HostProbe struct{}

// Probe dials the declared host once, bounded by parkedDialTimeout.
//
// The dial writes no bytes and a refused or timed-out connection is NOT an
// error: an unreachable host is the declared state, and the gate holds on the
// unsatisfied observation.
func (HostProbe) Probe(
	ctx context.Context,
	_ FlaggedRow,
	declaration ParkedDeclaration,
) (ParkedObservation, error) {
	if declaration.Host == "" {
		return ParkedObservation{}, errors.Errorf(ctx, "host declaration names no host")
	}
	address := net.JoinHostPort(declaration.Host, strconv.Itoa(declaration.Port))
	dialer := &net.Dialer{Timeout: parkedDialTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return ParkedObservation{Fingerprint: "unreachable"}, nil
	}
	_ = conn.Close()
	return ParkedObservation{Fingerprint: "reachable", Satisfied: true}, nil
}

// ClockProbe observes whether a declared clock has passed.
type ClockProbe struct {
	Now libtime.CurrentDateTimeGetter
}

// Probe compares the declared deadline against the injected clock.
//
// A nil deadline is reported as unprobeable with a nil error: the one-hour
// expiry that applies to such a declaration is the gate's rule, not the
// probe's. The clock is always read from the injected getter.
func (p ClockProbe) Probe(
	ctx context.Context,
	_ FlaggedRow,
	declaration ParkedDeclaration,
) (ParkedObservation, error) {
	if p.Now == nil {
		return ParkedObservation{}, errors.Errorf(ctx, "clock is not configured")
	}
	if declaration.Deadline == nil {
		return ParkedObservation{Fingerprint: "unprobeable"}, nil
	}
	now := p.Now.Now().Time()
	return ParkedObservation{
		Fingerprint: declaration.Deadline.Format(time.RFC3339),
		Satisfied:   !now.Before(*declaration.Deadline),
	}, nil
}
