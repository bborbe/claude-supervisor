// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package flaggedtriage

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/attentionaskpoll"
	"github.com/bborbe/claude-supervisor/pkg/declaredwait"
	"github.com/bborbe/claude-supervisor/pkg/observablereprobe"
	"github.com/bborbe/claude-supervisor/pkg/paneclient"
	"github.com/bborbe/claude-supervisor/pkg/sessionholds"
	"github.com/bborbe/claude-supervisor/pkg/statehome"
	"github.com/bborbe/claude-supervisor/pkg/transcriptage"
)

// pullRequestFields is everything pullRequestFinding reads, in one call.
const pullRequestFields = "state,isDraft,labels,headRefOid,mergeable,reviews,statusCheckRollup"

// releaseQuery compares the commit with the newest tags in one call. GitHub
// compares tag → commit, so a commit the tag contains is BEHIND or IDENTICAL.
const releaseQuery = `query($owner:String!,$name:String!,$commit:String!){` +
	`repository(owner:$owner,name:$name){refs(refPrefix:"refs/tags/",first:20,` +
	`orderBy:{field:TAG_COMMIT_DATE,direction:DESC}){nodes{name compare(headRef:$commit){status}}}}}`

// releaseTagRe is a released version and preReleaseTagRe one that is not out yet.
var (
	releaseTagRe    = regexp.MustCompile(`^v?\d+\.\d+\.\d+$`)
	preReleaseTagRe = regexp.MustCompile(`^v?\d+\.\d+\.\d+-`)
)

// readCensus fetches the openable census from the daemon.
func readCensus(ctx context.Context) ([]byte, error) {
	base := strings.TrimSpace(os.Getenv(paneclient.EnvBaseURL))
	if base == "" {
		base = paneclient.DefaultBaseURL
	}
	status, body, err := httpGet(ctx, strings.TrimRight(base, "/")+"/api/1.0/openable", "")
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, errors.Errorf(ctx, "openable answered %d", status)
	}
	return body, nil
}

func readCard(ctx context.Context, id string) (map[string]any, bool, error) {
	var card map[string]any
	found, err := readStore(ctx, "/api/1.0/attention/"+id, &card)
	if err != nil || !found {
		return nil, false, err
	}
	if card == nil {
		return nil, false, errors.Errorf(ctx, "card %s answered no object", id)
	}
	return card, true, nil
}

func readOpenCards(ctx context.Context) ([]map[string]any, error) {
	var cards []map[string]any
	found, err := readStore(ctx, "/api/1.0/attention", &cards)
	if err != nil {
		return nil, err
	}
	if !found || cards == nil {
		return nil, errors.New(ctx, "attention store served no open-card list")
	}
	return cards, nil
}

// readStore reads one attention-store route; found is false for a 404.
func readStore(ctx context.Context, path string, out any) (bool, error) {
	cfg := attentionaskpoll.ConfigFromEnv()
	status, body, err := httpGet(ctx, cfg.StoreURL+path, cfg.Token)
	if err != nil {
		return false, err
	}
	if status == http.StatusNotFound {
		return false, nil
	}
	if status != http.StatusOK {
		return false, errors.Errorf(ctx, "attention store answered %d for %s", status, path)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return false, errors.Wrapf(ctx, err, "decode attention store answer for %s", path)
	}
	return true, nil
}

func httpGet(ctx context.Context, url, token string) (int, []byte, error) {
	//nolint:gosec // G704: the base URL is the operator's own configuration.
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, nil, errors.Wrapf(ctx, err, "build request for %s", url)
	}
	request.Header.Set("Accept", "application/json")
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := http.DefaultClient.Do(request) //nolint:gosec // G704: see above.
	if err != nil {
		return 0, nil, errors.Wrapf(ctx, err, "read %s", url)
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(http.MaxBytesReader(nil, response.Body, 16<<20)) // the largest seen is 150 KB
	if err != nil {
		return 0, nil, errors.Wrapf(ctx, err, "read body of %s", url)
	}
	return response.StatusCode, body, nil
}

func pageReader() func(ctx context.Context, key Key) (pkg.VaultWaitPage, bool, error) {
	client := pkg.VaultAPIClientFromEnv(pkg.VaultAPIURL())
	client.Timeout = defaultProbeTimeout
	return func(ctx context.Context, key Key) (pkg.VaultWaitPage, bool, error) {
		return client.WaitPage(ctx, key.Vault, key.Kind, key.Name)
	}
}

func readPullRequest(ctx context.Context, repo string, number int) (map[string]any, error) {
	return observablereprobe.ProbePRFields(ctx, repo, number, pullRequestFields)
}

func readReleaseTag(ctx context.Context, repo, commit string) (string, error) {
	owner, name, _ := strings.Cut(repo, "/")
	//nolint:gosec // fixed argv; the values are GraphQL variables, never shell text.
	cmd := exec.CommandContext(ctx, "gh", "api", "graphql", "-f", "query="+releaseQuery,
		"-f", "owner="+owner, "-f", "name="+name, "-f", "commit="+commit)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	// See observablereprobe.ProbePRFields.
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return "", errors.Wrapf(ctx, err, "gh api graphql: %s", strings.TrimSpace(stderr.String()))
	}
	return parseReleaseTag(ctx, out)
}

// parseReleaseTag picks the first release tag that contains the commit. "" means that
// the commit is ahead of a release. Anything that does not show that is an error: a
// missing repo, no release tag, a failed comparison, or only tags of other branches.
func parseReleaseTag(ctx context.Context, raw []byte) (string, error) {
	var body struct {
		Data struct {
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
	if err := json.Unmarshal(raw, &body); err != nil {
		return "", errors.Wrap(ctx, err, "decode tag comparison")
	}
	if body.Data.Repository == nil || body.Data.Repository.Refs == nil {
		return "", errors.New(ctx, "tag comparison names no repository")
	}
	// Newest first. Only the newest release can show that a commit is not out yet: a
	// commit it diverged from may have reached it squashed.
	newest := ""
	for _, node := range body.Data.Repository.Refs.Nodes {
		if preReleaseTagRe.MatchString(node.Name) {
			continue
		}
		if node.Compare == nil {
			return "", errors.Errorf(ctx, "tag %s could not be compared with the commit", node.Name)
		}
		release := releaseTagRe.MatchString(node.Name)
		switch status := node.Compare.Status; {
		case status != "BEHIND" && status != "IDENTICAL" && status != "AHEAD" && status != "DIVERGED":
			return "", errors.Errorf(ctx, "tag %s compares as %q", node.Name, status)
		case release && newest == "":
			newest = status
		}
		if node.Compare.Status == "BEHIND" || node.Compare.Status == "IDENTICAL" {
			if !release {
				return "", errors.Errorf(ctx, "tag %s contains the commit and is no plain version", node.Name)
			}
			return node.Name, nil
		}
	}
	if newest != "AHEAD" {
		return "", errors.New(ctx, "the newest release tag is not on the commit's branch")
	}
	return "", nil
}

// holdReader answers from one snapshot of the hold store and the Hold window.
//
// ⚠️ Probe runs first: the snapshot itself reads a corrupt store as an empty one,
// which here would restart a session the operator parked.
func holdReader() func(ctx context.Context, sessionID string) (string, bool, error) {
	var snapshot *sessionholds.Snapshot
	return func(ctx context.Context, sessionID string) (string, bool, error) {
		if snapshot == nil {
			deps := sessionholds.DefaultDeps()
			if err := sessionholds.Probe(ctx, deps); err != nil {
				return "", false, errors.Wrap(ctx, err, "probe hold store")
			}
			snapshot = sessionholds.NewSnapshot(deps)
		}
		verdict, reason := snapshot.State(ctx, sessionID)
		switch verdict {
		case sessionholds.Held:
			return reason, true, nil
		case sessionholds.NotHeld:
			return "", false, nil
		}
		return "", false, errors.Errorf(ctx, "hold state of session %s is unknown", sessionID)
	}
}

// releasePark writes the release into the daemon's own park store.
func releasePark(ctx context.Context, sessionID string, now time.Time) error {
	sessionsDir, parkedDir, err := pkg.StateDirs("")
	if err != nil {
		return errors.Wrap(ctx, err, "resolve daemon state directories")
	}
	return pkg.ReleasePark(ctx, sessionsDir, parkedDir, sessionID, now)
}

// sessionReader joins the session registry, the transcripts and the declared
// waits for the sessions asked about.
func sessionReader(
	now libtime.CurrentDateTimeGetter,
) func(ctx context.Context, ids []string) (map[string]SessionState, error) {
	return func(ctx context.Context, ids []string) (map[string]SessionState, error) {
		live, err := pkg.NewSessionRegistry("").Live(ctx)
		if err != nil {
			return nil, errors.Wrap(ctx, err, "read session registry")
		}
		entries := make(map[string]pkg.RegistryEntry, len(live))
		for _, entry := range live {
			// A resumed session can hold two entries; the working one is the session.
			if held, ok := entries[entry.SessionID]; !ok || held.Status == "idle" {
				entries[entry.SessionID] = entry
			}
		}
		clock := func() time.Time { return now.Now().Time() }
		ages := transcriptage.New(transcriptage.Config{Now: clock})
		transcripts := pkg.NewTranscriptReader(now)
		states := make(map[string]SessionState, len(ids))
		for _, id := range ids {
			entry, ok := entries[id]
			if !ok {
				continue
			}
			states[id] = sessionState(ctx, entry, clock(), ages, transcripts)
		}
		return states, nil
	}
}

// sessionStart reads when a session's process started from its registry file, which
// Claude Code names after the pid. Zero means unknown, which never counts as new.
func sessionStart(pid int) time.Time {
	home, err := statehome.HomeDir()
	if err != nil {
		return time.Time{}
	}
	raw, err := os.ReadFile(filepath.Join(home, ".claude", "sessions", strconv.Itoa(pid)+".json"))
	if err != nil {
		return time.Time{}
	}
	var record struct {
		StartedAt int64 `json:"startedAt"`
	}
	if err := json.Unmarshal(raw, &record); err != nil || record.StartedAt <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(record.StartedAt)
}

func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return errors.Wrap(ctx, ctx.Err(), "wait")
	case <-timer.C:
		return nil
	}
}

// sessionState reads what one live session's transcript and closer say.
func sessionState(
	ctx context.Context,
	entry pkg.RegistryEntry,
	now time.Time,
	ages *transcriptage.Reader,
	transcripts pkg.TranscriptReader,
) SessionState {
	state := SessionState{Live: true, Status: entry.Status, StartedAt: sessionStart(entry.PID)}
	if age, failed := ages.Age(entry.SessionID); !failed {
		state.TranscriptRead = true
		state.TranscriptAge = time.Duration(math.MaxInt64)
		if !math.IsInf(age, 1) {
			state.TranscriptAge = time.Duration(age * float64(time.Second))
		}
	}
	if entry.Status == "waiting" {
		read, err := transcripts.State(ctx, entry.SessionID, &entry.Cwd)
		if err == nil && read.CurrentToolCall != nil {
			state.PendingCall = read.CurrentToolCall.Name + ": " + read.CurrentToolCall.InputSummary
		}
	}
	record, ok, err := declaredwait.ReadWait(declaredwait.Config{Now: now}, entry.SessionID)
	state.EndsFailed = err != nil
	if ok && record.Verdict == declaredwait.VerdictDeclared {
		state.Ends = record.Ends
	}
	return state
}
