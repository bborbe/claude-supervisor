// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/parkevent"
)

const (
	// eventWakeMaxGitHubReads caps the GitHub reads of one probe cycle. With one
	// cycle per eventWakeProbeInterval that is at most 600 reads an hour, against
	// GitHub's 5 000.
	eventWakeMaxGitHubReads = 20
	// eventWakeReadTimeout bounds one GitHub or vault-cli read.
	eventWakeReadTimeout = 10 * time.Second
	// eventWakeTagWindow is how many of a repo's newest tags one release read
	// compares. Every later tag of a branch contains what an earlier one did, so
	// the newest tags answer for a repo with thousands.
	eventWakeTagWindow = 20
)

// eventWakePRFields are the fields every pull request event is decided from, so
// one read answers all watches on that pull request.
const eventWakePRFields = "headRefOid,mergeable,reviews,state"

// eventWakeReleaseQuery asks GitHub to compare the commit with each of the newest
// tags in ONE request, so neither the tag count nor a local clone matters.
var eventWakeReleaseQuery = `query($owner:String!,$name:String!,$sha:String!,$prefix:String!){` +
	`repository(owner:$owner,name:$name){` +
	`refs(refPrefix:"refs/tags/",first:` + strconv.Itoa(eventWakeTagWindow) + `,query:$prefix,orderBy:{field:TAG_COMMIT_DATE,direction:DESC}){` +
	`nodes{name compare(headRef:$sha){status}}}}}`

// errEventWakeReadCap reports that a cycle has spent its GitHub reads. The watch
// is probed first in the next cycle.
var errEventWakeReadCap = stderrors.New("github read cap of this cycle reached")

// eventWakePullRequest is the `gh pr view` answer.
type eventWakePullRequest struct {
	HeadRefOID string `json:"headRefOid"`
	Mergeable  string `json:"mergeable"`
	State      string `json:"state"`
	Reviews    []struct {
		State       string     `json:"state"`
		SubmittedAt *time.Time `json:"submittedAt"`
		Commit      struct {
			OID string `json:"oid"`
		} `json:"commit"`
	} `json:"reviews"`
}

// eventWakeReader answers one probe cycle's events, reading each distinct pull
// request, release and task once however many watches name it.
type eventWakeReader struct {
	runner   CommandRunner
	vaultCLI parkevent.VaultCLI

	githubReads int
	prs         map[PullRequestRef]eventWakeRead[eventWakePullRequest]
	releases    map[string]eventWakeRead[string]
	tasks       map[string]eventWakeRead[string]
}

// eventWakeRead is one memoised answer; a failed read is shared as well.
type eventWakeRead[T any] struct {
	value T
	err   error
}

func newEventWakeReader(runner CommandRunner, vaultCLI parkevent.VaultCLI) *eventWakeReader {
	return &eventWakeReader{
		runner:   runner,
		vaultCLI: vaultCLI,
		prs:      map[PullRequestRef]eventWakeRead[eventWakePullRequest]{},
		releases: map[string]eventWakeRead[string]{},
		tasks:    map[string]eventWakeRead[string]{},
	}
}

// Observe returns the occurrence of the event, or "" while it has not happened.
//
// ⚠️ Every doubt is an error, never an occurrence: a failed or timed-out read, an
// undecodable answer and a value outside the known set all hold the park.
func (r *eventWakeReader) Observe(ctx context.Context, wake parkevent.WakeOn) (string, error) {
	// The watch file is writable by any process, so the values are checked again
	// here, right before they become argv.
	if err := wake.Validate(ctx); err != nil {
		return "", errors.Wrap(ctx, err, "invalid wake_on")
	}
	switch wake.Kind {
	case parkevent.WakeKindPR:
		return r.observePR(ctx, wake)
	case parkevent.WakeKindRelease:
		return r.observeRelease(ctx, wake)
	case parkevent.WakeKindTask:
		return r.observeTask(ctx, wake)
	default:
		return "", errors.Errorf(ctx, "unknown event kind %q", wake.Kind)
	}
}

// spendGitHubRead takes one read off the cycle's cap.
func (r *eventWakeReader) spendGitHubRead(ctx context.Context) error {
	if r.runner == nil {
		return errors.New(ctx, "command runner is not configured")
	}
	if r.githubReads >= eventWakeMaxGitHubReads {
		return errEventWakeReadCap
	}
	r.githubReads++
	return nil
}

func (r *eventWakeReader) observePR(ctx context.Context, wake parkevent.WakeOn) (string, error) {
	owner, repo, _ := strings.Cut(wake.Repo, "/")
	ref := PullRequestRef{Owner: owner, Repo: repo, Number: wake.Number}
	read, known := r.prs[ref]
	if !known {
		if err := r.spendGitHubRead(ctx); err != nil {
			return "", err
		}
		read.value, read.err = r.readPR(ctx, ref)
		r.prs[ref] = read
	}
	if read.err != nil {
		return "", read.err
	}
	return prOccurrence(ctx, wake, read.value)
}

func (r *eventWakeReader) readPR(ctx context.Context, ref PullRequestRef) (eventWakePullRequest, error) {
	readCtx, cancel := context.WithTimeout(ctx, eventWakeReadTimeout)
	defer cancel()
	var pr eventWakePullRequest
	if err := viewPullRequest(ctx, readCtx, r.runner, ref, eventWakePRFields, &pr); err != nil {
		return eventWakePullRequest{}, withCommandStderr(ctx, err)
	}
	if pr.HeadRefOID == "" {
		return eventWakePullRequest{}, errors.New(ctx, "pull request answer names no head commit")
	}
	switch pr.State {
	case "OPEN", "CLOSED", "MERGED":
		return pr, nil
	default:
		return eventWakePullRequest{}, errors.Errorf(ctx, "unknown pull request state %q", pr.State)
	}
}

// prOccurrence decides one pull request event.
//
// ⚠️ A merged or closed pull request ends EVERY wait on it. No review, conflict or
// merge follows, so holding out for the named state would sleep until the clock.
func prOccurrence(ctx context.Context, wake parkevent.WakeOn, pr eventWakePullRequest) (string, error) {
	if pr.State != "OPEN" {
		return strings.ToLower(pr.State), nil
	}
	switch wake.State {
	case parkevent.WakeStateConflicting:
		// UNKNOWN means GitHub is still computing it, so it is not a conflict yet.
		if pr.Mergeable == "CONFLICTING" {
			return "conflicting@" + pr.HeadRefOID, nil
		}
	case parkevent.WakeStateReviewed:
		since, err := parkevent.ParseInstant(wake.Since, "wake_on.since")
		if err != nil {
			return "", errors.Wrap(ctx, err, "no baseline for reviews")
		}
		return reviewOccurrence(pr, since), nil
	}
	return "", nil
}

// reviewOccurrence names the newest review submitted after since on the current
// head, or "". An approval the parking session had already seen, or one of an
// older head, is not news.
func reviewOccurrence(pr eventWakePullRequest, since time.Time) string {
	var newest time.Time
	for _, review := range pr.Reviews {
		switch review.State {
		case "APPROVED", "CHANGES_REQUESTED", "COMMENTED":
		default:
			continue
		}
		if review.SubmittedAt == nil || review.Commit.OID != pr.HeadRefOID {
			continue
		}
		if review.SubmittedAt.After(since) && review.SubmittedAt.After(newest) {
			newest = *review.SubmittedAt
		}
	}
	if newest.IsZero() {
		return ""
	}
	return "reviewed@" + newest.UTC().Format(time.RFC3339)
}

func (r *eventWakeReader) observeRelease(ctx context.Context, wake parkevent.WakeOn) (string, error) {
	key := wake.Spec()
	read, known := r.releases[key]
	if !known {
		if err := r.spendGitHubRead(ctx); err != nil {
			return "", err
		}
		read.value, read.err = r.readRelease(ctx, wake)
		r.releases[key] = read
	}
	return read.value, read.err
}

// readRelease reports whether one of the repo's newest tags contains the commit.
//
// The comparison's base is the tag and its head the commit, so a commit the tag
// contains reads BEHIND, and the tagged commit itself IDENTICAL.
func (r *eventWakeReader) readRelease(ctx context.Context, wake parkevent.WakeOn) (string, error) {
	readCtx, cancel := context.WithTimeout(ctx, eventWakeReadTimeout)
	defer cancel()
	owner, name, _ := strings.Cut(wake.Repo, "/")
	// `-f` sends a literal string; `-F` would read a value starting with `@` as a
	// file name.
	out, err := r.runner.Run(readCtx, "gh", "api", "graphql",
		"-f", "query="+eventWakeReleaseQuery,
		"-f", "owner="+owner,
		"-f", "name="+name,
		"-f", "sha="+wake.SHA,
		"-f", "prefix="+wake.TagPrefix,
	)
	if err != nil {
		return "", withCommandStderr(ctx, errors.Wrapf(ctx, err, "read tags of %s failed", wake.Repo))
	}
	if err := readCtx.Err(); err != nil {
		return "", errors.Wrapf(ctx, err, "read tags of %s timed out", wake.Repo)
	}
	var payload struct {
		Errors []json.RawMessage `json:"errors"`
		Data   struct {
			Repository *struct {
				Refs *struct {
					Nodes []struct {
						Name    string `json:"name"`
						Compare *struct {
							Status string `json:"status"`
						} `json:"compare"`
					} `json:"nodes"`
				} `json:"refs"`
			} `json:"repository"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out, &payload); err != nil {
		return "", errors.Wrapf(ctx, err, "decode tags of %s failed", wake.Repo)
	}
	if len(payload.Errors) > 0 || payload.Data.Repository == nil || payload.Data.Repository.Refs == nil {
		return "", errors.Errorf(ctx, "tags of %s are incomplete", wake.Repo)
	}
	for _, tag := range payload.Data.Repository.Refs.Nodes {
		// GitHub's `query` matches anywhere in the name, so the prefix is checked here.
		if tag.Compare == nil || !strings.HasPrefix(tag.Name, wake.TagPrefix) {
			continue
		}
		if tag.Compare.Status == "BEHIND" || tag.Compare.Status == "IDENTICAL" {
			return "released", nil
		}
	}
	return "", nil
}

func (r *eventWakeReader) observeTask(ctx context.Context, wake parkevent.WakeOn) (string, error) {
	key := wake.Spec()
	read, known := r.tasks[key]
	if !known {
		read.value, read.err = r.readTask(ctx, wake)
		r.tasks[key] = read
	}
	return read.value, read.err
}

func (r *eventWakeReader) readTask(ctx context.Context, wake parkevent.WakeOn) (string, error) {
	readCtx, cancel := context.WithTimeout(ctx, eventWakeReadTimeout)
	defer cancel()
	page, err := parkevent.ReadTaskPage(readCtx, r.vaultCLI, wake.Task, wake.Vault)
	if err != nil {
		return "", errors.Wrap(ctx, err, "read blocking task failed")
	}
	if page.Name != wake.Task {
		return "", errors.Errorf(ctx, "blocking task '%s' resolved to '%s'", wake.Task, page.Name)
	}
	if strings.EqualFold(strings.TrimSpace(page.Status), "completed") {
		return "completed", nil
	}
	return "", nil
}

// withCommandStderr adds the first line a failed command printed, so a hold names
// a rate limit or a missing login instead of only "exit status 1".
func withCommandStderr(ctx context.Context, err error) error {
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		return err
	}
	line, _, _ := strings.Cut(strings.TrimSpace(string(exitErr.Stderr)), "\n")
	if line == "" {
		return err
	}
	return errors.Wrapf(ctx, err, "gh: %.200s", strings.TrimPrefix(line, "gh: "))
}
