// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bborbe/errors"
	"github.com/bborbe/run"
	libtime "github.com/bborbe/time"
)

// OpenRequestBudget bounds how long the open request faces (open_rows and
// POST /api/1.0/open) wait for the executor before answering with an
// in-progress verdict.
//
// The open path blocks synchronously on work that can outlast the caller's
// MCP tool-call timeout: the start-rate pacer sleeps up to MaxStartDelay (5m)
// inline (pkg/spawn_limits.go ReserveStart), a tab open waits up to
// openStartWait (60s) for its composer, a headless resume waits up to
// resumeOpeningTurnBound (60s) for the child's first turn, and a batch opens
// its rows one at a time. Measured 2026-12-18: a goal manager's open_rows call
// returned "The operation timed out." after 60.4s with no verdict and no
// record, and the row stayed unspawned. Answering inside this budget keeps the
// caller inside its own timeout while the daemon finishes the open in the
// background.
var OpenRequestBudget = 45 * time.Second

// OpenTimeoutLookupBudget bounds the best-effort task-identifier lookup the
// timeout path performs before it writes the failure records. The timeout path
// must still answer the caller inside its tool-call timeout, so a slow or large
// vault-api read may cost this bounded lookup only — the record still names the
// task by its key and title without it.
var OpenTimeoutLookupBudget = 2 * time.Second

// OpenTimeoutRecord is one failure record written when an open request outlives
// OpenRequestBudget. It names the task so a reader can find the row it was
// opening.
type OpenTimeoutRecord struct {
	At              string `json:"at"`
	BudgetMs        int64  `json:"budget_ms"`
	Task            string `json:"task"`
	TaskIdentifier  string `json:"task_identifier,omitempty"`
	Vault           string `json:"vault"`
	Kind            string `json:"kind"`
	Key             string `json:"key"`
	CallerSessionID string `json:"caller_session_id,omitempty"`
}

// OpenTimeoutRecordPath is where OpenSurface appends its timeout failure
// records. An empty stateDir falls back to the daemon's default wrapper state
// directory, the same base TierRefusalRecordPath uses.
func OpenTimeoutRecordPath(stateDir string) string {
	base := stateDir
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		base = filepath.Join(home, ".claude", "state", "claude-wrapper")
	}
	return filepath.Join(base, "open-timeouts.jsonl")
}

// openWithBudget runs the executor and waits up to OpenRequestBudget for its
// verdicts. A request that outlives the budget returns one in-progress verdict
// per row, writes a failure record naming each task, and lets the executor keep
// opening the rows on a detached context — the caller receives a verdict inside
// its own tool-call timeout instead of "The operation timed out.".
//
// A caller that cancels before the budget stops the wait at once: the work
// context follows the caller's cancellation until the budget fires (the
// executor's disconnect contract stops the batch before its next row), and
// once the budget expires the caller-cancel hook is disarmed so the background
// open keeps running.
func (s *OpenSurface) openWithBudget(
	ctx context.Context,
	rows []OpenRow,
	callerSessionID string,
) []OpenVerdict {
	if OpenRequestBudget <= 0 {
		return s.Executor.OpenRequest(ctx, rows, callerSessionID)
	}
	workCtx, cancelWork := context.WithCancel(context.WithoutCancel(ctx))
	disarmCallerCancel := context.AfterFunc(ctx, cancelWork)
	verdicts := make(chan []OpenVerdict, 1)
	work := run.Func(func(_ context.Context) error {
		defer cancelWork()
		verdicts <- s.Executor.OpenRequest(workCtx, rows, callerSessionID)
		return nil
	})
	budget := run.Func(func(runCtx context.Context) error {
		timer := time.NewTimer(OpenRequestBudget)
		defer timer.Stop()
		select {
		case <-timer.C:
			return errOpenRequestBudgetExpired
		case <-runCtx.Done():
			return runCtx.Err()
		}
	})
	err := run.CancelOnFirstFinish(ctx, work, budget)
	switch {
	case err == nil:
		return <-verdicts
	case errors.Is(err, errOpenRequestBudgetExpired):
		disarmCallerCancel()
		return s.openTimeoutVerdicts(ctx, rows, callerSessionID)
	default:
		// The caller disconnected before the budget: the batch stops before its
		// next row, and there is no caller left to answer.
		return []OpenVerdict{}
	}
}

// openTimeoutVerdicts answers one in-progress verdict per row and writes the
// failure record for each row naming its task.
func (s *OpenSurface) openTimeoutVerdicts(
	ctx context.Context,
	rows []OpenRow,
	callerSessionID string,
) []OpenVerdict {
	verdicts := make([]OpenVerdict, 0, len(rows))
	now := s.nowGetter().Now().Time().UTC().Format(time.RFC3339)
	path := s.openTimeoutRecordPath()
	// Resolve identifiers once per (kind, vault) inside one bounded lookup, never
	// per row: the timeout path must not let a slow or large vault-api read blow
	// the caller's tool-call timeout it just escaped.
	identifiers := s.timeoutTaskIdentifiers(ctx, rows)
	for _, row := range rows {
		identifier := ""
		if byTitle, ok := identifiers[openRowLookupKey{kind: row.Kind, vault: row.Vault}]; ok {
			identifier = byTitle[strings.TrimSpace(row.Name)]
		}
		record := OpenTimeoutRecord{
			At:              now,
			BudgetMs:        OpenRequestBudget.Milliseconds(),
			Task:            row.Name,
			TaskIdentifier:  identifier,
			Vault:           row.Vault,
			Kind:            row.Kind,
			Key:             openRowKey(row),
			CallerSessionID: callerSessionID,
		}
		if err := appendOpenTimeoutRecord(ctx, path, record); err != nil {
			log.Printf(
				"WARNING: open timeout: write failure record for %s failed: %v",
				record.Key, err,
			)
		}
		log.Printf(
			"open timeout: row=%s budget=%s task_identifier=%s record=%s",
			record.Key, OpenRequestBudget, identifierOrDash(identifier), path,
		)
		verdicts = append(verdicts, openTimeoutVerdict(row))
	}
	return verdicts
}

// openRowLookupKey names one (kind, vault) page list the timeout path reads.
type openRowLookupKey struct {
	kind  string
	vault string
}

// timeoutTaskIdentifiers resolves title → task id per (kind, vault), listing
// each pair once under a single OpenTimeoutLookupBudget deadline. Any error or
// expiry leaves that pair's identifiers empty rather than blocking the answer.
func (s *OpenSurface) timeoutTaskIdentifiers(
	ctx context.Context,
	rows []OpenRow,
) map[openRowLookupKey]map[string]string {
	identifiers := map[openRowLookupKey]map[string]string{}
	if s.Pages == nil || OpenTimeoutLookupBudget <= 0 {
		return identifiers
	}
	lookupCtx, cancel := context.WithTimeout(
		context.WithoutCancel(ctx), OpenTimeoutLookupBudget,
	)
	defer cancel()
	seen := map[openRowLookupKey]struct{}{}
	for _, row := range rows {
		key := openRowLookupKey{kind: row.Kind, vault: row.Vault}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		list, err := s.Pages.ListVault(lookupCtx, row.Kind, row.Vault)
		if err != nil {
			continue
		}
		byTitle := make(map[string]string, len(list))
		for _, pageRow := range list {
			byTitle[strings.TrimSpace(pageRow.Title)] = strings.TrimSpace(pageRow.ID)
		}
		identifiers[key] = byTitle
	}
	return identifiers
}

// nowGetter returns the injected clock, or a real one when none was supplied.
func (s *OpenSurface) nowGetter() libtime.CurrentDateTimeGetter {
	if s.Now == nil {
		return libtime.NewCurrentDateTime()
	}
	return s.Now
}

// openTimeoutRecordPath resolves the failure record path, honouring an
// explicit override set on the surface.
func (s *OpenSurface) openTimeoutRecordPath() string {
	if strings.TrimSpace(s.TimeoutRecordPath) != "" {
		return s.TimeoutRecordPath
	}
	return OpenTimeoutRecordPath("")
}

// appendOpenTimeoutRecord appends one JSON line to the failure record file,
// creating its directory and file when absent.
func appendOpenTimeoutRecord(ctx context.Context, path string, record OpenTimeoutRecord) error {
	if strings.TrimSpace(path) == "" {
		return errors.Errorf(ctx, "open timeout record path is empty")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return errors.Wrapf(ctx, err, "create record dir %q failed", filepath.Dir(path))
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return errors.Wrapf(ctx, err, "marshal open timeout record failed")
	}
	// #nosec G304 -- path is the daemon's own state file or a test temp path.
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return errors.Wrapf(ctx, err, "open record file %q failed", path)
	}
	defer func() {
		_ = file.Close()
	}()
	if _, err := file.Write(append(raw, '\n')); err != nil {
		return errors.Wrapf(ctx, err, "append open timeout record failed")
	}
	return nil
}

// openTimeoutVerdict is the verdict for a row still being opened when the
// budget expired: the work continues in the daemon, so it is neither opened nor
// refused.
func openTimeoutVerdict(row OpenRow) OpenVerdict {
	return OpenVerdict{
		Kind:   row.Kind,
		Vault:  row.Vault,
		Name:   row.Name,
		Branch: OpenBranchInProgress,
		Path:   OpenPathNone,
		Message: fmt.Sprintf(
			"open still in progress after %s — the daemon keeps opening this row in the background; "+
				"a failure record naming the task was written; re-run open_rows to read its live state",
			OpenRequestBudget,
		),
	}
}

// identifierOrDash renders an empty task identifier as a dash for the log line.
func identifierOrDash(identifier string) string {
	if identifier == "" {
		return "-"
	}
	return identifier
}
