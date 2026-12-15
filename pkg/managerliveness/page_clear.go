// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness

import (
	"context"
	stderrors "errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// PageClearer clears the stand-down fields a subject's page carries.
//
// It exists because removing `<slug>.stopped` is only HALF a stand-down. The
// page's `running: false` / `stopped: true` / `stop_date` outrank the marker for
// every running-preferring reader (the wake guard, `pkg/open_park.go`, vault-cli
// `isStopped`), so a resume that cleared only the marker left the subject
// stopped, reading its own page. The Python this package was ported from called
// `page_resume` on both the resume and the clear-standdown path; the port
// dropped it, and this restores it.
type PageClearer interface {
	// ClearStanddownFields clears `running`, `stopped` and `stop_date` on the
	// subject's page and returns the reasons a clear failed. A subject with no
	// page is not a failure — only a page that exists and refuses the write is.
	ClearStanddownFields(ctx context.Context, kind, vault, subject string) []string
}

// standdownPageFields is the clear order. `running` is cleared FIRST: while it
// survives, the subject stays stopped whatever else the page says, so it is the
// failure worth reporting first.
var standdownPageFields = []string{"running", "stopped", "stop_date"}

// VaultCLIPageClearer shells `vault-cli [--vault <v>] <kind> clear <subject> <key>`,
// one call per field — the same writer `VaultCLIRunningSetter` uses, so there is
// one implementation of the field's semantics.
type VaultCLIPageClearer struct {
	// Binary defaults to `vault-cli`.
	Binary string
}

// ClearStanddownFields clears the three stand-down fields on the page.
//
// ⚠️ `vault` is manager-liveness's `--vault` (a vault ROOT path); `vault-cli`'s
// `--vault` takes a NAME. The Python this replaces passed neither — it let
// `vault-cli` resolve the subject across the registered vaults — and passing the
// path here would make every clear fail with "not found in any vault", silently
// turning a resume into an UNARMED report. So the root is accepted for the
// caller's clarity and deliberately not forwarded.
func (c VaultCLIPageClearer) ClearStanddownFields(
	ctx context.Context,
	kind, _, subject string,
) []string {
	switch kind {
	case "task", "goal", "topic":
	default:
		// The fleet tier has a marker and no page; that is not a failed write.
		return nil
	}
	if strings.TrimSpace(subject) == "" {
		return []string{"empty subject"}
	}
	if strings.HasPrefix(subject, "-") {
		// A leading dash would be parsed as an option by vault-cli's flag parser.
		return []string{"subject must not start with '-'"}
	}
	binary := c.Binary
	if binary == "" {
		binary = "vault-cli"
	} else if !filepath.IsAbs(binary) {
		// A relative override would resolve against PATH, so a caller could be made
		// to exec an unrelated binary of the same name.
		return []string{"binary " + binary + " is not an absolute path"}
	}
	var reasons []string
	for _, key := range standdownPageFields {
		// A cancellation mid-clear is a real reason, not a silent success: the
		// caller asked for the fields gone and they are not all gone.
		select {
		case <-ctx.Done():
			reasons = append(reasons, "cancelled: "+ctx.Err().Error())
			return reasons
		default:
		}
		// argv, no shell: the page name is vault-controlled and never interpolated.
		argv := []string{kind, "clear", subject, key}
		out, err := exec.CommandContext(ctx, binary, argv...).CombinedOutput() //nolint:gosec // argv is fixed; the name is one argv element
		if err == nil {
			continue
		}
		// A missing `vault-cli` is NOT "no page": the clear cannot run, and reporting
		// success would silently defeat the fix. Report it as a failure. Two shapes:
		// a bare name fails LookPath (ErrNotFound), an absolute path fails the stat
		// (ErrNotExist) — a non-zero EXIT from a present binary is neither, and is
		// handled below as vault-cli's own verdict.
		if stderrors.Is(err, exec.ErrNotFound) || stderrors.Is(err, os.ErrNotExist) {
			reasons = append(reasons, "vault-cli not found on PATH")
			return reasons
		}
		reason := strings.TrimSpace(string(out))
		if reason == "" {
			reason = err.Error()
		}
		// A key already absent is the state we want. A refusal is only a failure when
		// the field is still present afterwards — verified by re-reading. The read
		// answers "absent" only on a clean exit with empty output; a read that cannot
		// answer (non-zero exit, exec error) fails closed and keeps the reason.
		present, readOK := fieldPresent(ctx, binary, kind, subject, key)
		if readOK && !present {
			continue
		}
		reasons = append(reasons, key+": "+reason)
	}
	return reasons
}

// fieldPresent reports whether `key` still resolves on the subject — the clear's
// own verification. `vault-cli <kind> get <subject> <key>` exits 0 with EMPTY
// output for an absent field, so presence is "exit 0 AND non-empty output". ok is
// false when the read could not answer (non-zero exit or exec error): callers fail
// closed on that.
func fieldPresent(ctx context.Context, binary, kind, subject, key string) (present bool, ok bool) {
	argv := []string{kind, "get", subject, key}
	out, err := exec.CommandContext(ctx, binary, argv...).Output() //nolint:gosec // argv is fixed; the name is one argv element
	if err != nil {
		return true, false
	}
	return strings.TrimSpace(string(out)) != "", true
}

// subjectPageStopped reports whether the subject's own-tier page reads as stood
// down — `stopped: true` OR `running: false` — plus its `stop_date` when present.
// `running: false` is the Go stop path's mark (`pkg/managerfleet/stop.go`), which
// writes no `stopped`/`stop_date`; the fleet reads `running` ahead of everything,
// so a `running: false` page with no marker IS the stopped state a re-arm must
// clear. ok is false when there is no page or no stand-down field. err is non-nil
// when the page exists but cannot be read — callers must fail closed, never treat
// an unreadable page as a missing one.
func subjectPageStopped(subject, vault, kind string) (stopped bool, stopDate string, ok bool, err error) {
	page, found := pagePath(subject, vault, kind)
	if !found {
		return false, "", false, nil
	}
	raw, readErr := os.ReadFile(page)
	if readErr != nil {
		return false, "", false, readErr
	}
	text := string(raw)
	stoppedField, hasStopped := frontmatterValue(text, "stopped")
	runningField, hasRunning := frontmatterValue(text, "running")
	stopDate, hasStopDate := frontmatterValue(text, "stop_date")
	// `running: true` is the fleet's "a session should be alive here" — it wins over
	// a stale `stopped: true`, so an active page is never cleared. A leftover
	// `stop_date` counts as stood down too, so a partial clear that left only the
	// date is retried rather than skipped.
	pageStopped := !(hasRunning && truthy(runningField)) &&
		((hasStopped && truthy(stoppedField)) ||
			(hasRunning && falsy(runningField)) ||
			(hasStopDate && strings.TrimSpace(stopDate) != ""))
	if !pageStopped {
		return false, "", false, nil
	}
	return true, stopDate, true, nil
}

// truthy and falsy match the Python predecessor's value spellings (true/yes/1 and
// false/no/0, case-insensitive) — a page spelling `running: no` must read stopped.
func truthy(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "true", "yes", "1":
		return true
	}
	return false
}

func falsy(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "false", "no", "0":
		return true
	}
	return false
}

// noopPageClearer is the default when no clearer was injected: a unit test that
// builds a Runner literal must not shell out to the host's `vault-cli`.
type noopPageClearer struct{}

func (noopPageClearer) ClearStanddownFields(
	context.Context, string, string, string,
) []string {
	return nil
}

// pageClearer is the injected clearer, or a no-op.
func (r *Runner) pageClearer() PageClearer {
	if r.Pages == nil {
		return noopPageClearer{}
	}
	return r.Pages
}
