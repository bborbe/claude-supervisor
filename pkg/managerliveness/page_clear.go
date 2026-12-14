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
		// A key already absent, and a page that does not exist, are both the state
		// we want — only a page that exists and refuses the clear is a failure.
		if pageAbsent(reason) {
			continue
		}
		reasons = append(reasons, key+": "+reason)
	}
	return reasons
}

// pageAbsent reports whether a `vault-cli` failure means "there is no such page",
// rather than "the write failed". Only vault-cli's own page-absence messages count:
// a bare "not found" would also match `exec`'s missing-binary error, which must fail
// loudly instead — it means the clear never ran.
func pageAbsent(reason string) bool {
	lower := strings.ToLower(reason)
	return strings.Contains(lower, "not found in any vault") ||
		strings.Contains(lower, "no page for branch")
}

// subjectPageStopped reports whether the subject's own-tier page reads as stood
// down — `stopped: true` OR `running: false` — plus its `stop_date` when present.
// `running: false` is the Go stop path's mark (`pkg/managerfleet/stop.go`), which
// writes no `stopped`/`stop_date`; the fleet reads `running` ahead of everything,
// so a `running: false` page with no marker IS the stopped state a re-arm must
// clear. ok is false when there is no page, no stand-down field, or it is
// unreadable — a subject with no page has no disagreement to name.
func subjectPageStopped(subject, vault, kind string) (stopped bool, stopDate string, ok bool) {
	page, found := pagePath(subject, vault, kind)
	if !found {
		return false, "", false
	}
	raw, err := os.ReadFile(page)
	if err != nil {
		return false, "", false
	}
	text := string(raw)
	stoppedField, hasStopped := frontmatterValue(text, "stopped")
	runningField, hasRunning := frontmatterValue(text, "running")
	pageStopped := (hasStopped && strings.EqualFold(strings.TrimSpace(stoppedField), "true")) ||
		(hasRunning && strings.EqualFold(strings.TrimSpace(runningField), "false"))
	if !pageStopped {
		return false, "", false
	}
	stopDate, _ = frontmatterValue(text, "stop_date")
	return true, stopDate, true
}

// subjectPageHasStanddownField reports whether the subject's page carries any of
// the stand-down fields. The clear is skipped when it does not: a clear that would
// write nothing must leave the page byte-identical, and the loop-start clear runs
// on the hot path.
func subjectPageHasStanddownField(subject, vault, kind string) bool {
	page, found := pagePath(subject, vault, kind)
	if !found {
		return false
	}
	raw, err := os.ReadFile(page)
	if err != nil {
		return false
	}
	text := string(raw)
	for _, key := range standdownPageFields {
		if _, present := frontmatterValue(text, key); present {
			return true
		}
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
