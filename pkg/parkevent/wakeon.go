// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package parkevent

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/bborbe/errors"
)

// Kinds of structured event a park can name.
const (
	// WakeKindPR — a pull request reaches a state.
	WakeKindPR = "pr"
	// WakeKindRelease — a published tag contains a commit.
	WakeKindRelease = "release"
	// WakeKindTask — a blocking task reaches `status: completed`.
	WakeKindTask = "task"
)

// States a `pr` event can wait for.
const (
	// WakeStateReviewed — a review submitted after the registration, on the
	// pull request's current head.
	WakeStateReviewed = "reviewed"
	// WakeStateMerged — the pull request is merged.
	WakeStateMerged = "merged"
	// WakeStateClosed — the pull request is closed, merged or not.
	WakeStateClosed = "closed"
	// WakeStateConflicting — the open pull request no longer merges cleanly.
	WakeStateConflicting = "conflicting"
)

const wakeOnUsage = "expected pr:owner/repo#N:<reviewed|merged|closed|conflicting>, " +
	"release:owner/repo@<commit sha>[:<tag prefix>] or task:[<vault>/]<title>"

// maxTagPrefixLen bounds a tag prefix; no real one comes near it.
const maxTagPrefixLen = 100

var (
	// wakeRepoPattern starts both halves alphanumeric, so no value can be read as
	// a flag by the command it is handed to.
	wakeRepoPattern      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._-]*$`)
	wakeSHAPattern       = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
	wakeTagPrefixPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)
	// wakeFieldPattern is the suffix parkEventField appends to the event text.
	wakeFieldPattern = regexp.MustCompile(`\s*\[wake-on (?:pr|release|task):.*\]\s*$`)
	// namesPRPattern recognises free text that names a pull request.
	namesPRPattern = regexp.MustCompile(
		`(?i)[a-z0-9][a-z0-9._-]*/[a-z0-9][a-z0-9._-]*#[1-9][0-9]*|/pull/[1-9][0-9]*|\bPR\s*#?[1-9][0-9]*|\bpull request\s*#?[1-9][0-9]*`,
	)
)

// WakeOn is the machine-checkable event a park waits for. The daemon probes it
// while the re-check instant is still in the future.
//
// ⚠️ The values reach `gh` and `vault-cli` argv and come from a file any process
// can write, so a reader calls Validate before using them, not only the parser.
type WakeOn struct {
	Kind string `json:"kind"`
	// Repo is `owner/repo`, for pr and release.
	Repo string `json:"repo,omitempty"`
	// Number and State describe a pr event.
	Number int    `json:"number,omitempty"`
	State  string `json:"state,omitempty"`
	// SHA is the commit a published tag must contain; TagPrefix narrows the tags.
	SHA       string `json:"sha,omitempty"`
	TagPrefix string `json:"tag_prefix,omitempty"`
	// Vault and Task name the blocking task.
	Vault string `json:"vault,omitempty"`
	Task  string `json:"task,omitempty"`
	// Since is when this event was registered: a review older than it is one the
	// parking session had already seen.
	Since string `json:"since"`
}

// ParseWakeOn parses one `--wake-on` value.
func ParseWakeOn(ctx context.Context, raw string) (*WakeOn, error) {
	kind, rest, found := strings.Cut(strings.TrimSpace(raw), ":")
	if !found {
		return nil, errors.Errorf(ctx, "--wake-on '%s' is not an event — %s", raw, wakeOnUsage)
	}
	wake := &WakeOn{Kind: kind}
	switch kind {
	case WakeKindPR:
		ref, state, _ := strings.Cut(rest, ":")
		repo, number, _ := strings.Cut(ref, "#")
		wake.Repo, wake.State = repo, state
		parsed, err := strconv.Atoi(number)
		if err != nil {
			return nil, errors.Errorf(ctx, "--wake-on '%s' names no pull request number — %s", raw, wakeOnUsage)
		}
		wake.Number = parsed
	case WakeKindRelease:
		repo, commit, _ := strings.Cut(rest, "@")
		sha, prefix, _ := strings.Cut(commit, ":")
		wake.Repo, wake.SHA, wake.TagPrefix = repo, strings.ToLower(sha), prefix
	case WakeKindTask:
		wake.Task = strings.TrimSpace(rest)
		if vault, title, hasVault := strings.Cut(wake.Task, "/"); hasVault {
			wake.Vault, wake.Task = strings.TrimSpace(vault), strings.TrimSpace(title)
		}
	}
	if err := wake.Validate(ctx); err != nil {
		return nil, errors.Wrapf(ctx, err, "--wake-on '%s' — %s", raw, wakeOnUsage)
	}
	return wake, nil
}

// Validate refuses a value that is incomplete or unsafe to hand to a command.
func (w WakeOn) Validate(ctx context.Context) error {
	switch w.Kind {
	case WakeKindPR:
		if !wakeRepoPattern.MatchString(w.Repo) || w.Number < 1 {
			return errors.Errorf(ctx, "invalid pull request %q#%d", w.Repo, w.Number)
		}
		switch w.State {
		case WakeStateReviewed, WakeStateMerged, WakeStateClosed, WakeStateConflicting:
			return nil
		default:
			return errors.Errorf(ctx, "unknown pull request state %q", w.State)
		}
	case WakeKindRelease:
		if !wakeRepoPattern.MatchString(w.Repo) {
			return errors.Errorf(ctx, "invalid repository %q", w.Repo)
		}
		if !wakeSHAPattern.MatchString(w.SHA) {
			return errors.Errorf(ctx, "invalid commit sha %q", w.SHA)
		}
		if w.TagPrefix != "" &&
			(len(w.TagPrefix) > maxTagPrefixLen || !wakeTagPrefixPattern.MatchString(w.TagPrefix)) {
			return errors.Errorf(ctx, "invalid tag prefix %q", w.TagPrefix)
		}
		return nil
	case WakeKindTask:
		if !safePageName(w.Task) {
			return errors.Errorf(ctx, "invalid task title %q", w.Task)
		}
		if w.Vault != "" && !safePageName(w.Vault) {
			return errors.Errorf(ctx, "invalid vault name %q", w.Vault)
		}
		return nil
	default:
		return errors.Errorf(ctx, "unknown event kind %q", w.Kind)
	}
}

// Spec renders the event the way `--wake-on` accepts it.
func (w WakeOn) Spec() string {
	switch w.Kind {
	case WakeKindPR:
		return WakeKindPR + ":" + w.Repo + "#" + strconv.Itoa(w.Number) + ":" + w.State
	case WakeKindRelease:
		spec := WakeKindRelease + ":" + w.Repo + "@" + w.SHA
		if w.TagPrefix != "" {
			spec += ":" + w.TagPrefix
		}
		return spec
	case WakeKindTask:
		if w.Vault == "" {
			return WakeKindTask + ":" + w.Task
		}
		return WakeKindTask + ":" + w.Vault + "/" + w.Task
	default:
		return w.Kind
	}
}

// safePageName reports whether a title or vault name can be handed to vault-cli
// as one argument: not a flag, not a path, no control character.
func safePageName(name string) bool {
	if strings.TrimSpace(name) == "" || strings.HasPrefix(name, "-") {
		return false
	}
	return !strings.ContainsAny(name, `/\`) && !strings.ContainsFunc(name, unicode.IsControl)
}

// parkEventField is the task page's `park_event` value: the event text, plus the
// structured event while the watch is still armed for it.
func parkEventField(record *Watch, event string) string {
	if record.WakeOn == nil || record.FiredAt != "" {
		return event
	}
	return event + " [wake-on " + record.WakeOn.Spec() + "]"
}

// stripWakeField removes the suffix parkEventField appends, so a `park_event`
// value read off a page still names its watch.
func stripWakeField(event string) string {
	return wakeFieldPattern.ReplaceAllString(event, "")
}

// applyWakeOn updates an existing record's structured event for one register.
//
// Without --wake-on, a re-park on a NEW event text drops the old structured
// event: "PR merged" followed by "24 h window" must not wake at the merge. The
// same text — the tick's own re-park, or a peer joining — keeps it.
//
// With it, the event is armed again. FiredEvent survives when the event is the
// same one, so re-parking on a pull request that already merged does not fire
// for that merge a second time.
//
// Another task waiting on the watch keeps its event: a register that would change
// or drop it is refused, a re-park included.
func applyWakeOn(
	ctx context.Context,
	record *Watch,
	wake *WakeOn,
	previousEvent string,
	session string,
	task string,
	now time.Time,
) error {
	peers := hasPeers(record, session, task)
	if wake == nil {
		if normaliseKey(record.Event) != normaliseKey(previousEvent) {
			if peers && record.WakeOn != nil && record.FiredAt == "" {
				return sharedWatchError(ctx, record, session, "is still waiting on "+record.WakeOn.Spec())
			}
			record.WakeOn, record.FiredAt, record.FiredEvent = nil, "", ""
		}
		return nil
	}
	same := record.WakeOn != nil && record.WakeOn.Spec() == wake.Spec()
	if peers && !same {
		return sharedWatchError(ctx, record, session, "did not ask to wake on "+wake.Spec())
	}
	armed := *wake
	armed.Since = Iso(now)
	if same && peers {
		// A joining session must not move the baseline past a review its peer is
		// still waiting to be woken for.
		armed.Since = record.WakeOn.Since
	}
	if !same {
		record.FiredEvent = ""
	}
	record.WakeOn = &armed
	record.FiredAt = ""
	return nil
}

// sharedWatchError refuses to change an event another task on the watch relies on.
func sharedWatchError(ctx context.Context, record *Watch, session string, why string) error {
	return errors.Errorf(ctx, "watch '%s' is shared with other tasks and one of them %s — register under "+
		"a different --event text (a member leaves first: park-event release --event %s --session %s)",
		record.Slug, why, record.Slug, session)
}

// hasPeers reports whether another session is on the watch for another task.
func hasPeers(record *Watch, session string, task string) bool {
	if task == "" {
		task = record.Tasks[session]
	}
	for _, member := range record.Sessions {
		if member != session && record.Tasks[member] != task {
			return true
		}
	}
	return false
}

// resolveWakeTask pins a blocking task to the vault and title vault-cli resolves
// now, so the daemon — which has no vault of its own — reads the same page later.
func resolveWakeTask(ctx context.Context, cli VaultCLI, wake *WakeOn, task string, vault string) error {
	if wake.Vault == "" {
		wake.Vault = strings.TrimSpace(vault)
	}
	page, err := ReadTaskPage(ctx, cli, wake.Task, wake.Vault)
	if err != nil {
		return errors.Wrapf(ctx, err, "--wake-on names a task that cannot be read")
	}
	wake.Task = page.Name
	if page.Vault != "" {
		wake.Vault = page.Vault
	}
	if err := wake.Validate(ctx); err != nil {
		return err
	}
	if wake.Vault == "" {
		return errors.Errorf(ctx, "--wake-on task '%s' resolved no vault — pass --vault", wake.Task)
	}
	if wake.Task == strings.TrimSpace(task) {
		return errors.Errorf(ctx, "--wake-on names the parked task itself ('%s')", wake.Task)
	}
	return nil
}
