// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"
)

// SubjectStateReader answers the one subject question the wake guard consumes:
// has this session's manager been retired — stood down, or date-gated asleep?
//
// It is a NARROW port of `manager-liveness --state`, not the whole classifier:
// the guard acts only on `STOPPED` (a deliberate retirement), `SLEEPING` (refuse
// the wake) and `UNREADABLE` (fail closed), so those are the three states this
// reader can produce. Every other manager state — OK, STALE, UNARMED — is reported
// as the empty string, which the guard treats exactly as it treats a session with
// no subject record: the screen decides.
type SubjectStateReader interface {
	// State returns the subject state for a session.
	//
	// The second result reports whether a subject RESOLVED at all. A session with
	// no worker-manager record — a hand-opened tab — resolves nothing, and the
	// guard must then read the screen rather than assume a state either way.
	State(ctx context.Context, sessionID string) (state string, resolved bool, err error)
}

// NewSubjectStateReader creates a reader over the worker-manager records and the
// sweep-gate state directory.
//
// Both directories default to the paths the Python tools use, so a session
// recorded by `fleet-register.py` resolves here without a second registration.
func NewSubjectStateReader(
	workerManagerDir string,
	stateDir string,
	now libtime.CurrentDateTimeGetter,
) SubjectStateReader {
	return &subjectStateReader{workerManagerDir: workerManagerDir, stateDir: stateDir, now: now}
}

// NewSubjectStateReaderWithVaults adds the page source to the reader.
//
// The page's `running` field is the preferred stand-down: an explicit false is the
// operator's retirement and outranks both markers. Without a lister the reader sees
// only the markers — the pre-cutover behaviour — so a caller that cannot resolve the
// vault keeps working exactly as before rather than failing.
func NewSubjectStateReaderWithVaults(
	workerManagerDir string,
	stateDir string,
	vaults VaultLister,
	now libtime.CurrentDateTimeGetter,
) SubjectStateReader {
	return NewSubjectStateReaderWithPages(workerManagerDir, stateDir, vaults, nil, now)
}

// NewSubjectStateReaderWithPages adds the vault-api client the page read uses.
//
// The client is what makes the page read a vault-api read rather than a directory
// scan. A nil client keeps the previous behaviour exactly: every vault read fails,
// the page decides nothing, and the markers decide — which is why the constructor
// above can stay in place for callers that never had a client.
func NewSubjectStateReaderWithPages(
	workerManagerDir string,
	stateDir string,
	vaults VaultLister,
	pages VaultScopedTaskLister,
	now libtime.CurrentDateTimeGetter,
) SubjectStateReader {
	return &subjectStateReader{
		workerManagerDir: workerManagerDir,
		stateDir:         stateDir,
		vaults:           vaults,
		pages:            pages,
		now:              now,
	}
}

// NewSubjectSleepStateReader creates a reader that ignores the stand-down and
// answers the date-gated sleep alone: `SLEEPING` or the empty string, never
// `STOPPED`.
//
// It is for the one caller that admits a stood-down subject — the manager drive.
// NewSubjectStateReader returns `STOPPED` before it reads the sleep marker, so a
// caller that sets the stand-down aside would never learn the subject is also
// asleep, nor that its sleep marker cannot be read.
func NewSubjectSleepStateReader(
	workerManagerDir string,
	stateDir string,
	now libtime.CurrentDateTimeGetter,
) SubjectStateReader {
	return &subjectStateReader{
		workerManagerDir: workerManagerDir,
		stateDir:         stateDir,
		now:              now,
		ignoreStandDown:  true,
	}
}

type subjectStateReader struct {
	workerManagerDir string
	stateDir         string
	// vaults is the page source for `running`; nil means the markers alone decide,
	// which is the pre-cutover behaviour.
	vaults VaultLister
	// pages reads the page through vault-api. nil means every page read fails, so
	// the markers alone decide — the same fallback a caller without a client had
	// before the conversion.
	pages VaultScopedTaskLister
	now   libtime.CurrentDateTimeGetter
	// ignoreStandDown skips the stand-down marker, so the sleep marker is read for
	// a stood-down subject too.
	ignoreStandDown bool
	// vaultCache holds the resolved vault list; it is read once per reader rather
	// than once per State call, because the pusher asks per session. Only a
	// successful read is cached — see vaultList.
	vaultMu    sync.Mutex
	vaultCache []Vault
	vaultRead  bool
}

// workerManagerRecord is the part of a worker-manager record this reader needs.
type workerManagerRecord struct {
	Subject string `json:"subject"`
	Branch  string `json:"branch"`
}

// State returns the subject state, or the empty string when the subject is awake.
func (r *subjectStateReader) State(
	ctx context.Context,
	sessionID string,
) (string, bool, error) {
	if sessionID == "" {
		return "", false, nil
	}
	dir, err := r.workerDir(ctx)
	if err != nil {
		return "", false, err
	}
	raw, err := os.ReadFile(filepath.Join(dir, sessionID+".json"))
	if err != nil {
		if os.IsNotExist(err) {
			// No record: no subject resolved. Not an error — a hand-opened tab has
			// none, and the guard must fall through to the screen.
			return "", false, nil
		}
		return "", false, errors.Wrapf(ctx, err, "read worker-manager record for %s", sessionID)
	}
	var record workerManagerRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		// A malformed record resolves no subject; the Python treats a record
		// without subject/branch the same way.
		return "", false, nil
	}
	if record.Subject == "" || record.Branch == "" {
		return "", false, nil
	}
	slug := record.Branch + "--" + baseSlug(record.Subject)
	stateDir, err := r.stateDirectory(ctx)
	if err != nil {
		return "", true, err
	}
	// A stand-down outranks a sleep. It is a deliberate retirement the keeper
	// already refuses to restart, so the pusher must not wake it. The page's
	// `running` is the preferred source; the marker is the fallback while the
	// writers still write it.
	if !r.ignoreStandDown {
		running, present, err := r.pageRunning(ctx, record.Branch, record.Subject)
		if err != nil {
			return "", true, err
		}
		switch {
		case present && !running:
			// An explicit `running: false` retires the subject outright.
			return SubjectStateStopped, true, nil
		case present && running:
			// An explicit `running: true` outranks a stale marker: the operator
			// re-armed, and the file the old writer left behind must not keep the
			// subject asleep. The cutover deletes those files.
		default:
			marker, err := readStoppedMarker(ctx, stateDir, record.Branch, baseSlug(record.Subject))
			if err != nil {
				return "", true, err
			}
			if marker != "" {
				return SubjectStateStopped, true, nil
			}
		}
	}
	until, ok, err := readSleepMarker(ctx, stateDir, slug)
	if err != nil {
		return "", true, err
	}
	if ok && r.now.Now().Time().Before(until) {
		return SubjectStateSleeping, true, nil
	}
	return "", true, nil
}

// workerDir resolves the worker-manager record directory.
func (r *subjectStateReader) workerDir(ctx context.Context) (string, error) {
	if r.workerManagerDir != "" {
		return r.workerManagerDir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", errors.Wrapf(ctx, err, "resolve home dir failed")
	}
	return filepath.Join(home, ".claude", "state", "worker-manager"), nil
}

// stateDirectory resolves the sweep-gate state directory.
func (r *subjectStateReader) stateDirectory(ctx context.Context) (string, error) {
	if r.stateDir != "" {
		return r.stateDir, nil
	}
	root := defaultStateRoot()
	if root == "" {
		return "", errors.Errorf(ctx, "resolve state root failed: home directory unavailable")
	}
	return filepath.Join(root, "sweep-gate"), nil
}

// pageRunning reads the subject's page and returns its stand-down state.
//
// The second result is "the page decided at all". An ABSENT value is not a stand-down
// and not a wake: the cutover writes the field, so a pre-cutover page must fall back to
// the markers exactly as it does today.
//
// ⚠️ **Neither an unreadable vault nor an unreadable page is an error.** The marker is
// still the live stop source, and returning an error here fails the guard closed — the
// whole fleet would stop waking because one vault, or one page, could not be read. Both
// are reported as "this page decided nothing", so the marker decides, exactly as the
// vault-list fallback above does.
func (r *subjectStateReader) pageRunning(
	ctx context.Context,
	kind, name string,
) (bool, bool, error) {
	if r.vaults == nil {
		return false, false, nil
	}
	vaults, err := r.vaultList(ctx)
	if err != nil {
		return false, false, nil
	}
	for _, vault := range vaults {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return false, false, errors.Wrapf(ctx, ctxErr, "read %s page %q", kind, name)
		}
		page := ReadOpenPage(ctx, r.pages, vault, kind, name)
		if page.ReadErr != nil {
			// Skip THIS vault; another may hold a readable copy, and if none does the
			// markers decide. Propagating would fail the guard closed fleet-wide.
			continue
		}
		if !page.Found {
			continue
		}
		running, present := explicitRunning(page.Fields)
		return running, present, nil
	}
	return false, false, nil
}

// explicitRunning reads a page's stand-down state, reporting whether the page decided.
//
// `running` wins when present. When it is absent the LEGACY pair decides: a page
// stamped `stopped: true` by the pre-cutover writers (a topic stop wrote no `running`
// at all) must read stopped, or it reads awake and the fleet restarts it.
//
// An unparseable `running` is treated as absent rather than as a guess — the legacy
// pair and then the markers decide, which is the pre-cutover behaviour for that page.
func explicitRunning(fields map[string]string) (bool, bool) {
	if raw, ok := fields["running"]; ok {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "true", "yes", "1":
			return true, true
		case "false", "no", "0":
			return false, true
		}
	}
	// ⚠️ CUTOVER-DELETABLE: the legacy page pair, removed with the fields.
	if truthy(fields["stopped"]) {
		return false, true
	}
	return false, false
}

// vaultList resolves the configured vaults, caching only a SUCCESS.
//
// The pusher asks per session, so an uncached `vault-cli config list` would be one
// exec per session per tick. An ERROR is deliberately not cached: `vault-cli` can fail
// transiently (a restart, a locked config), and caching that failure would wedge the
// wake guard for the life of the process — every subject reading as "no page" and
// falling back to the marker forever. A failed call is retried on the next State().
func (r *subjectStateReader) vaultList(ctx context.Context) ([]Vault, error) {
	r.vaultMu.Lock()
	defer r.vaultMu.Unlock()
	if r.vaultRead {
		return r.vaultCache, nil
	}
	vaults, err := r.vaults.List(ctx)
	if err != nil {
		return nil, err
	}
	r.vaultCache = vaults
	r.vaultRead = true
	return vaults, nil
}

// readStoppedMarker returns the stand-down marker that retires this subject, or ""
// when none exists.
//
// It probes ONE tier — the subject's own branch — then its pre-split twin, exactly
// as `manager-liveness`'s `resolve()` does. ⚠️ Probing every tier would be the
// same defect this fix removes, mirrored: a topic and a goal may share a name, so a
// `goal--foo.stopped` marker would then skip the live `topic--foo` manager that the
// keeper, asked `--branch topic`, correctly considers armed. Over-skipping is cheap
// in an adopt loop (`FileSubjectReader.Stopped` probes all four on purpose) and
// permanent here, because nothing else re-wakes an idle session.
//
// ⚠️ Only "not found" means "not stood down". Any other stat error is returned so
// the caller's guard fails CLOSED: swallowing it would read as "still live" and
// wake a subject the operator deliberately retired.
func readStoppedMarker(
	ctx context.Context,
	stateDir, branch, subjectSlug string,
) (string, error) {
	// Prefixed first, then the bare pre-split record: `resolve()`'s order, so a
	// subject that never re-armed after the goal/topic split is still recognised.
	dirs := []string{stateDir}
	if legacy := legacySweepGateDir(stateDir); legacy != "" {
		dirs = append(dirs, legacy)
	}
	for _, dir := range dirs {
		for _, name := range []string{branch + "--" + subjectSlug, subjectSlug} {
			marker := name + ".stopped"
			_, err := os.Stat(filepath.Join(dir, marker))
			if err == nil {
				return marker, nil
			}
			if !os.IsNotExist(err) {
				return "", errors.Wrapf(ctx, err, "stat stand-down marker %s", marker)
			}
		}
	}
	return "", nil
}

// legacySweepGateDir is the pre-move sweep-gate dir when stateDir is the moved
// default, else "". A custom stateDir has no legacy twin.
func legacySweepGateDir(stateDir string) string {
	root := defaultStateRoot()
	if root == "" || stateDir != filepath.Join(root, "sweep-gate") {
		return ""
	}
	home, err := userHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".claude", "state", "sweep-gate")
}

// readSleepMarker returns the instant a `<slug>.sleeping` marker names.
//
// An absent, empty, or unparseable marker is reported as absent, never as a
// future instant: an unreadable sleep must not suppress a real lapse. The
// boolean is "a future instant was recorded", the instant is that instant.
func readSleepMarker(ctx context.Context, stateDir, slug string) (time.Time, bool, error) {
	raw, err := os.ReadFile(filepath.Join(stateDir, slug+".sleeping"))
	if err != nil && os.IsNotExist(err) {
		if legacy := legacySweepGateDir(stateDir); legacy != "" {
			raw, err = os.ReadFile(filepath.Join(legacy, slug+".sleeping"))
		}
	}
	if err != nil {
		if os.IsNotExist(err) {
			return time.Time{}, false, nil
		}
		return time.Time{}, false, errors.Wrapf(ctx, err, "read sleep marker %s", slug)
	}
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return time.Time{}, false, nil
	}
	until, err := time.Parse(time.RFC3339, text)
	if err != nil {
		return time.Time{}, false, nil
	}
	return until, true, nil
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// baseSlug mirrors `manager-liveness` `base_slug`.
func baseSlug(subject string) string {
	return strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(subject), "-"), "-")
}
