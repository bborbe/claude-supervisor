// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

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

// FileSubjectReader is the SubjectReader backed by the on-disk stores and the
// vault pages.
type FileSubjectReader struct {
	// SubjectsDir holds `<session-id>.json`, each recording its session's subject.
	SubjectsDir string
	// Vaults lists the configured vaults whose pages are searched.
	Vaults VaultLister
	// Pages reads the pages through vault-api.
	Pages VaultScopedTaskLister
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
	for _, vault := range vaults {
		for _, kind := range standdownPageKinds {
			page := ReadOpenPage(ctx, r.Pages, vault, kind, subject)
			if page.ReadErr != nil {
				return "", false, errors.Wrapf(
					ctx, page.ReadErr, "read %s page %q in %s", kind, subject, vault.Name,
				)
			}
			if page.Found && pageSaysNotRunning(page.Fields) {
				return page.Path, true, nil
			}
		}
	}
	return "", false, nil
}

// normaliseSubject folds a subject for comparison: casefolded and
// whitespace-collapsed, exactly as `adopt-orphans.py`'s `normalise` does.
func normaliseSubject(text string) string {
	return strings.ToLower(strings.Join(strings.Fields(text), " "))
}
