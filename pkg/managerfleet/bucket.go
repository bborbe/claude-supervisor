// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet

import (
	"fmt"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// Bucket is the lifecycle bucket of one manager.
type Bucket string

// The five buckets, as they appear on the wire.
const (
	// BucketWorking is a manager with a live worker or a task an agent can run.
	BucketWorking Bucket = "WORKING"
	// BucketWaitOperator is a manager only the operator can move: a deliberate
	// stand-down over runnable work, or nothing runnable and a task in the
	// operator's hands.
	BucketWaitOperator Bucket = "WAIT-OPERATOR"
	// BucketWaitExternal is a manager with nothing runnable and nothing for the
	// operator: every open task waits on a date, a blocker, a hold or the backlog.
	BucketWaitExternal Bucket = "WAIT-EXTERNAL"
	// BucketReadyClose is a manager whose subject page is completed or aborted.
	BucketReadyClose Bucket = "READY-CLOSE"
	// BucketUnresolved is a manager whose subject, vault or tasks could not be
	// read. It is a refusal to answer, never a guess.
	BucketUnresolved Bucket = "UNRESOLVED"
)

// Class is what one tracked task means for its manager's bucket.
type Class string

// The four classes every tracked task folds into.
const (
	// ClassRunnable is a task an agent can advance now — and the default for
	// anything this package cannot place with confidence.
	ClassRunnable Class = "runnable"
	// ClassOperator is a task waiting on the operator: a review or an approval.
	ClassOperator Class = "operator"
	// ClassExternal is a task waiting on something outside the fleet.
	ClassExternal Class = "external"
	// ClassTerminal is a completed or aborted task.
	ClassTerminal Class = "terminal"
)

// keyClasses maps every bucket key sweepgate.Classify can return to its class.
//
// Every key in sweepgate.BucketOrder is listed on purpose, including the ones
// that take the default, so that a key added there shows up here as a decision
// to make rather than as a silent fall-through. The table and the reason for
// each row are in docs/manager-census.md.
var keyClasses = map[string]Class{
	// An agent is on it, or can be put on it.
	"progressing": ClassRunnable,
	"ready":       ClassRunnable,
	// A stalled worker is the manager's to nudge, respawn or escalate.
	"problem": ClassRunnable,
	// An ownerless in_progress row with a dead owner: the manager's to resume or
	// hold (the sweep reader's orphan candidate).
	"orphaned": ClassRunnable,
	// A live worker parked on a gate nobody registered: someone must go and look,
	// and that someone is the manager.
	"unregistered": ClassRunnable,
	// A status or phase the sweep gate itself could not place.
	"other": ClassRunnable,

	// A raised review gate; FactsOf narrows the parked-worker half of this key.
	"waiting": ClassOperator,
	// The operator's approval boundary.
	"approval": ClassOperator,
	// A human's own work; FactsOf narrows the `role: manager` half of this key.
	"yours": ClassOperator,

	// A stopped worker with a machine-watched wait.
	"external": ClassExternal,
	// A wait the task page declares.
	"declared": ClassExternal,
	// `status: hold` — parked by the operator, with no ask outstanding.
	"hold": ClassExternal,
	// Someday work.
	"backlog": ClassExternal,
	// An unmet `blocked_by`.
	"upstream": ClassExternal,

	"done": ClassTerminal,
}

// ClassOfKey returns the class of one sweep-gate bucket key.
//
// A key this package does not know is runnable. The census fails toward
// WORKING: a consumer that closes or parks managers acts on the buckets that are
// NOT working, so the safe misreading of an unknown row is "there is still work".
func ClassOfKey(key string) Class {
	if class, ok := keyClasses[key]; ok {
		return class
	}
	return ClassRunnable
}

// TaskFacts is everything the reduction reads of one tracked task.
type TaskFacts struct {
	// Name is the task page's name.
	Name string
	// Key is the sweep gate's bucket key for the row.
	Key string
	// Class is the row's class, after the overlays and the two narrowed keys.
	Class Class
	// Live reports a live session on the row — a worker, whatever the row's class.
	Live bool
	// Parked reports a session on the row that is alive and sitting on an open
	// gate. It is still a session, but it decides no bucket: see Counts.
	Parked bool
	// Status, Phase and DeferDate are the task page's own frontmatter values, as
	// written. No rule reads them; they are what StateKey hashes.
	Status    string
	Phase     string
	DeferDate string
}

// FactsOf folds one enriched sweep-gate task into its census facts.
//
// The key is sweepgate.Bucket's, and the overlays are applied in Bucket's own
// order: a terminal row stays terminal, then a held session reads as held, then a
// future defer_date reads as deferred wherever Bucket would render it so. Two keys
// carry two different facts each and are narrowed here, both toward runnable:
//
//   - `waiting` is a raised review (`phase: human_review`) or a parked worker. A
//     parked worker's gate may be its manager's to answer, so only the review is
//     the operator's.
//   - `yours` is `role: human` or `role: manager`. A manager's own task is not
//     the operator's.
//
// It is pure: the task must already carry the enrichment sweepgate.Prepare sets.
func FactsOf(now time.Time, holds map[string]sweepgate.Hold, task sweepgate.Task) TaskFacts {
	_, key := sweepgate.Bucket(now, holds, task)
	facts := TaskFacts{
		Name:   task.Name,
		Key:    key,
		Class:  ClassOfKey(key),
		Live:   task.Liveness == sweepgate.LivenessLive,
		Parked: task.Liveness == sweepgate.LivenessParked,

		Status:    task.Status,
		Phase:     task.Phase,
		DeferDate: task.DeferDate,
	}
	if facts.Class == ClassTerminal {
		return facts
	}
	if _, held := sweepgate.HeldReason(holds, task.Session); held {
		facts.Class = ClassExternal
		return facts
	}
	if sweepgate.DeferredOverlay(now, task, key) {
		facts.Class = ClassExternal
		return facts
	}
	if key == "waiting" && task.Phase != "human_review" {
		facts.Class = ClassRunnable
	}
	if key == "yours" && task.Role != "human" {
		facts.Class = ClassRunnable
	}
	return facts
}

// Counts is the per-class tally of one manager's tracked tasks.
type Counts struct {
	Runnable int `json:"runnable"`
	Operator int `json:"operator"`
	External int `json:"external"`
	Terminal int `json:"terminal"`
	// LiveWorkers counts every tracked task with a live session, of any class.
	LiveWorkers int `json:"live_workers"`
	// ParkedWorkers counts every tracked task whose session is alive and parked
	// on an open gate, of any class. It is a fact for a consumer and decides no
	// bucket: a manager's workers are all closed only when LiveWorkers and
	// ParkedWorkers are both zero.
	ParkedWorkers int `json:"parked_workers"`
}

// Input is everything BucketFor reads of one manager.
type Input struct {
	// Kind is `goal` or `topic`. It only words the reason.
	Kind string
	// Unreadable is why the subject, its vault or its tasks could not be read.
	// Non-empty makes the verdict UNRESOLVED whatever else is set.
	Unreadable string
	// SubjectStatus is the subject page's own `status`.
	SubjectStatus string
	// Stopped reports a stand-down marker on the subject.
	Stopped bool
	// Tasks are the subject's tracked tasks.
	Tasks []TaskFacts
	// SubjectDeferDate and SubjectFlagged are the subject page's own `defer_date`
	// and operator flag. No rule reads them; the census carries them to the park.
	SubjectDeferDate string
	SubjectFlagged   bool
}

// Verdict is one manager's bucket, the sentence that explains it, and the tally
// it was decided from.
type Verdict struct {
	Bucket Bucket
	Reason string
	Counts Counts
}

// BucketFor reduces one manager to exactly one bucket. The first rule that
// matches wins:
//
//  1. UNRESOLVED — an input could not be read. Checked first because every rule
//     below would otherwise be answering from a guess.
//  2. READY-CLOSE — the subject page is completed or aborted.
//  3. WAIT-OPERATOR — a stand-down marker AND at least one runnable task: a
//     deliberate stop only the operator releases.
//  4. WORKING — a live worker, or at least one runnable task.
//  5. WAIT-OPERATOR — nothing runnable and at least one task in the operator's
//     hands.
//  6. WAIT-EXTERNAL — nothing runnable and nothing for the operator.
//
// It is pure and takes no clock: the same input always gives the same verdict.
func BucketFor(in Input) Verdict {
	counts := tally(in.Tasks)
	switch {
	case in.Unreadable != "":
		return Verdict{Bucket: BucketUnresolved, Reason: in.Unreadable, Counts: counts}
	case in.SubjectStatus == "completed" || in.SubjectStatus == "aborted":
		return Verdict{
			Bucket: BucketReadyClose,
			Reason: pageNoun(in.Kind) + " is " + in.SubjectStatus,
			Counts: counts,
		}
	case in.Stopped && counts.Runnable > 0:
		return Verdict{
			Bucket: BucketWaitOperator,
			Reason: "stood down with " + plural(counts.Runnable, "runnable task") +
				" — only you release it",
			Counts: counts,
		}
	case counts.LiveWorkers > 0 || counts.Runnable > 0:
		return Verdict{Bucket: BucketWorking, Reason: workingReason(counts), Counts: counts}
	case counts.Operator > 0:
		return Verdict{
			Bucket: BucketWaitOperator,
			Reason: operatorReason(in.Tasks, counts),
			Counts: counts,
		}
	default:
		return Verdict{
			Bucket: BucketWaitExternal,
			Reason: externalReason(in, counts),
			Counts: counts,
		}
	}
}

// tally counts the tasks per class.
func tally(tasks []TaskFacts) Counts {
	var counts Counts
	for _, task := range tasks {
		switch task.Class {
		case ClassOperator:
			counts.Operator++
		case ClassExternal:
			counts.External++
		case ClassTerminal:
			counts.Terminal++
		default:
			// ClassRunnable and any class this switch does not name: the same
			// fail-toward-WORKING default ClassOfKey applies to an unknown key.
			counts.Runnable++
		}
		if task.Live {
			counts.LiveWorkers++
		}
		if task.Parked {
			counts.ParkedWorkers++
		}
	}
	return counts
}

// workingReason names what makes the manager WORKING.
func workingReason(counts Counts) string {
	parts := make([]string, 0, 2)
	if counts.LiveWorkers > 0 {
		parts = append(parts, plural(counts.LiveWorkers, "live worker"))
	}
	if counts.Runnable > 0 {
		parts = append(parts, plural(counts.Runnable, "runnable task"))
	}
	return strings.Join(parts, ", ")
}

// operatorReason names the task the operator holds, or the first of several.
func operatorReason(tasks []TaskFacts, counts Counts) string {
	first := TaskFacts{}
	for _, task := range tasks {
		if task.Class == ClassOperator {
			first = task
			break
		}
	}
	if counts.Operator > 1 {
		return fmt.Sprintf("%d tasks wait on you, first: %s", counts.Operator, first.Name)
	}
	switch first.Key {
	case "waiting":
		return "waits on your review: " + first.Name
	case "approval":
		return "waits on your approval: " + first.Name
	default:
		return "waits on you: " + first.Name
	}
}

// externalReason says why nothing is runnable and nothing is the operator's.
func externalReason(in Input, counts Counts) string {
	switch {
	case counts.External > 1:
		return fmt.Sprintf("all %d open tasks are deferred, blocked or held", counts.External)
	case counts.External == 1:
		return "the only open task is deferred, blocked or held"
	case counts.Terminal > 0:
		return fmt.Sprintf("no open task: all %d are done and the %s is not",
			counts.Terminal, pageNoun(in.Kind))
	default:
		return "no tracked tasks"
	}
}

// pageNoun is `goal page`, `topic page`, or `subject page` when the kind is unknown.
func pageNoun(kind string) string {
	if kind == "" {
		return "subject page"
	}
	return kind + " page"
}

// plural renders a count with its noun, adding an `s` unless the count is one.
func plural(count int, noun string) string {
	if count == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", count, noun)
}
