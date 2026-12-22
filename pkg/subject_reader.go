// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// standdownPageKinds are the page kinds a manager can have been stood down on.
//
// ⚠️ All three are checked, because the exited session is a MANAGER and a manager
// can have been stopped as a goal, a topic or a task. A same-named subject on
// another tier therefore also skips this one, and that is the deliberate
// direction: over-skipping costs an adoption the next round repeats,
// under-skipping costs the operator's decision. The fleet tier has no page.
var standdownPageKinds = []string{OpenKindGoal, OpenKindTopic, OpenKindTask}

// VaultAllLister is the optional half of a page lister that reads one kind
// across every vault in a single call.
//
// It exists because ListVault downloads the UNFILTERED list for the goal and
// topic kinds and filters in Go (vault-api serves no vault filter on those
// routes), so a per-vault loop repeated the same all-vault download once per
// vault — 28 full goal/topic downloads for one Stopped call across 14 vaults.
type VaultAllLister interface {
	ListAll(ctx context.Context, kind string) ([]VaultAPIRow, error)
}

// FileSubjectReader is the SubjectReader backed by the on-disk stores and the
// vault pages.
type FileSubjectReader struct {
	// SubjectsDir holds `<session-id>.json`, each recording its session's subject.
	SubjectsDir string
	// Vaults lists the configured vaults whose pages are searched.
	Vaults VaultLister
	// Pages reads the pages through vault-api.
	Pages VaultScopedTaskLister
	// StanddownCache memoises the stand-down row reads across ticks. nil means
	// every Stopped call reads fresh rows.
	StanddownCache *StanddownReadCache
}

// NewFileSubjectReader builds the reader.
func NewFileSubjectReader(
	subjectsDir string,
	vaults VaultLister,
	pages VaultScopedTaskLister,
) *FileSubjectReader {
	return &FileSubjectReader{
		SubjectsDir: subjectsDir,
		Vaults:      vaults,
		Pages:       pages,
	}
}

// NewAdoptFileSubjectReader builds the adopt tick's reader with the shared
// stand-down row cache wired, so consecutive ticks reuse one row read instead
// of re-listing every vault.
func NewAdoptFileSubjectReader(
	subjectsDir string,
	vaults VaultLister,
	pages VaultScopedTaskLister,
) *FileSubjectReader {
	reader := NewFileSubjectReader(subjectsDir, vaults, pages)
	reader.StanddownCache = defaultStanddownReadCache
	return reader
}

// Subject returns the subject sessionID recorded, folded, or "" when it recorded none.
//
// ⚠️ A malformed record is "no subject", never an error: the subject file is
// written by another process and a half-written one must not stop the tick. The
// caller's fail-closed guard covers the read error it does return.
func (r *FileSubjectReader) Subject(ctx context.Context, sessionID string) (string, error) {
	if sessionID == "" || r.SubjectsDir == "" {
		return "", nil
	}
	raw, err := os.ReadFile(filepath.Join(r.SubjectsDir, sessionID+".json"))
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", errors.Wrap(ctx, err, "read subject record")
	}
	var record map[string]interface{}
	if err := json.Unmarshal(raw, &record); err != nil {
		return "", nil
	}
	subject, _ := record["subject"].(string)
	return normaliseSubject(subject), nil
}

// Stopped reports whether the subject's page says it is stood down, and names
// the page that says so.
//
// The page's `running: false` is the only stand-down signal — the `.stopped`
// markers are no longer read, because the stop path stopped writing them. An
// absent `running` is never a stand-down.
//
// ⚠️ Only "no page" means "not stopped". A vault-list or page read error is
// returned, so the caller's guard fails CLOSED: swallowing it would read as "no
// stand-down" and adopt a worker whose subject the operator explicitly stood down.
func (r *FileSubjectReader) Stopped(
	ctx context.Context,
	subject string,
) (string, bool, error) {
	if subject == "" {
		return "", false, nil
	}
	if r.Vaults == nil || r.Pages == nil {
		return "", false, errors.Errorf(ctx, "no page source wired")
	}
	vaults, err := r.Vaults.List(ctx)
	if err != nil {
		return "", false, errors.Wrapf(ctx, err, "list vaults for stand-down read")
	}
	// Kind outer, vault inner. For goal and topic one unfiltered read covers
	// every vault (ListVault downloads the all-vault list and filters in Go for
	// those kinds), so a vault-major loop paid one full download per vault for
	// nothing; task stays per vault because its route filters server-side.
	for _, kind := range standdownPageKinds {
		if narrow, ok := r.Pages.(StanddownRowLister); ok {
			rows, listErr := r.listStanddownRows(ctx, narrow, kind)
			if listErr != nil {
				return "", false, errors.Wrapf(
					ctx, listErr, "read %s rows for stand-down read", kind,
				)
			}
			if page, found := standdownPageFromStanddownRows(
				vaults, subject, rows,
			); found {
				return page.Path, true, nil
			}
			continue
		}
		if all, ok := r.Pages.(VaultAllLister); ok && kind != OpenKindTask {
			rows, listErr := all.ListAll(ctx, kind)
			if listErr != nil {
				return "", false, errors.Wrapf(ctx, listErr, "read %s pages for stand-down read", kind)
			}
			if page, found := standdownPageFromRows(vaults, kind, subject, rows); found {
				return page.Path, true, nil
			}
			continue
		}
		for _, vault := range vaults {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return "", false, errors.Wrapf(ctx, ctxErr, "read %s page %q", kind, subject)
			}
			page, pageErr := r.subjectPage(ctx, vault, kind, subject)
			if pageErr != nil {
				return "", false, errors.Wrapf(
					ctx, pageErr, "read %s page %q in %s", kind, subject, vault.Name,
				)
			}
			if page.Found && pageStoodDown(page.Fields, time.Now()) {
				return page.Path, true, nil
			}
		}
	}
	return "", false, nil
}

// standdownPageFromRows matches subject against rows from every vault and
// returns the first page that says the subject is not running.
func standdownPageFromRows(
	vaults []Vault,
	kind, subject string,
	rows []VaultAPIRow,
) (OpenPage, bool) {
	byName := make(map[string]Vault, len(vaults))
	for _, vault := range vaults {
		byName[vault.Name] = vault
	}
	for i := range rows {
		if !strings.EqualFold(strings.TrimSpace(rows[i].Title), strings.TrimSpace(subject)) {
			continue
		}
		page := openPageFromRow(byName[rows[i].Vault], kind, rows[i])
		if pageStoodDown(page.Fields, time.Now()) {
			return page, true
		}
	}
	return OpenPage{}, false
}

// listStanddownRows reads one kind's stand-down rows through the cache when one
// is wired, and straight from the reader otherwise.
func (r *FileSubjectReader) listStanddownRows(
	ctx context.Context,
	reader StanddownRowLister,
	kind string,
) ([]StanddownRow, error) {
	return r.StanddownCache.Rows(
		ctx, kind, func(ctx context.Context) ([]StanddownRow, error) {
			return reader.ListStanddownRows(ctx, kind)
		},
	)
}

// standdownPageFromStanddownRows matches subject against the narrow rows from
// every vault and returns the first page that says the subject is not running.
func standdownPageFromStanddownRows(
	vaults []Vault,
	subject string,
	rows []StanddownRow,
) (OpenPage, bool) {
	byName := make(map[string]Vault, len(vaults))
	for _, vault := range vaults {
		byName[vault.Name] = vault
	}
	for i := range rows {
		if !strings.EqualFold(strings.TrimSpace(rows[i].Title), strings.TrimSpace(subject)) {
			continue
		}
		page := OpenPage{
			Found:  true,
			Path:   openPagePath(byName[rows[i].Vault], rows[i].Path),
			Fields: standdownFieldsFromRow(rows[i]),
		}
		if pageStoodDown(page.Fields, time.Now()) {
			return page, true
		}
	}
	return OpenPage{}, false
}

// standdownFieldsFromRow renders the narrow row's running pair and flag as the
// scalar map the stand-down predicate reads. An unset `running` stays absent, so a
// page that never carried the key is not read as a stand-down.
func standdownFieldsFromRow(row StanddownRow) map[string]string {
	fields := map[string]string{"flag": strconv.FormatBool(row.Flag)}
	setFieldIfPresent(fields, "flag_set_by", row.FlagSetBy)
	setFieldIfPresent(fields, "status", row.Status)
	setFieldIfPresent(fields, "defer_date", row.DeferDate)
	if row.RunningSet {
		fields["running"] = strconv.FormatBool(row.Running)
	}
	return fields
}

// openPageFromRow renders one vault-api row as the page a stand-down read checks.
func openPageFromRow(vault Vault, kind string, row VaultAPIRow) OpenPage {
	pagePath := openPagePath(vault, row.Path)
	if kind != OpenKindTask {
		return OpenPage{Found: true, Path: pagePath, Fields: openPageFieldsFromRow(row)}
	}
	return OpenPage{Found: true, Path: pagePath, Fields: openPageFieldsFromTaskRow(row)}
}

// subjectPage reads the subject's page of one kind in one vault, matching the
// title case-insensitively.
//
// The subject this reader receives is folded (lowercased) by Subject(), so an
// exact-case title lookup would miss a mixed-case page and silently read a
// stood-down subject as not stopped.
func (r *FileSubjectReader) subjectPage(
	ctx context.Context,
	vault Vault,
	kind, subject string,
) (OpenPage, error) {
	list, err := r.Pages.ListVault(ctx, kind, vault.Name)
	if err != nil {
		return OpenPage{}, err
	}
	var matched *VaultAPIRow
	for i := range list {
		if strings.EqualFold(strings.TrimSpace(list[i].Title), strings.TrimSpace(subject)) {
			matched = &list[i]
			break
		}
	}
	if matched == nil {
		return OpenPage{}, nil
	}
	return openPageFromRow(vault, kind, *matched), nil
}

// normaliseSubject folds a subject for comparison: casefolded and
// whitespace-collapsed, exactly as `adopt-orphans.py`'s `normalise` does.
func normaliseSubject(text string) string {
	return strings.ToLower(strings.Join(strings.Fields(text), " "))
}
