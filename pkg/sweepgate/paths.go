// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// nonSlug mirrors the reference's `re.sub(r"[^a-z0-9]+", "-", ...)`.
var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// Slug turns a vault-authored subject name into a file-name component.
//
// It reproduces the reference's
// `re.sub(r"[^a-z0-9]+", "-", topic.lower()).strip("-")` exactly, then refuses a
// result that is empty, is `.` or `..`, or contains a path separator. This is the
// only thing between a vault-authored subject and a path, so a refusal here is a
// caller error rather than a silent fallback.
// RefuseUnsafeSubject refuses a subject that would traverse a path.
//
// It is the SINGLE HOME for this rule. Two functions join a subject into a path —
// Slug (state-dir files) and ResolveSubject (vault pages) — and validating in one
// only leaves the other open. That asymmetry was a real defect: Slug refused
// `../../x` while ResolveSubject joined it straight into `24 Goals/`, so a
// subject reaching ResolveSubject could read a file outside the vault.
func RefuseUnsafeSubject(ctx context.Context, subject string) error {
	if strings.Contains(subject, "..") || strings.ContainsAny(subject, `/\`) {
		return errors.Errorf(ctx, "subject %q contains a path traversal", subject)
	}
	return nil
}

func Slug(ctx context.Context, subject string) (string, error) {
	// Refuse a traversal attempt before slugging. The reference's slug would
	// flatten `../../etc/x` to `etc-x` and produce a safe name, but a subject that
	// carries a separator or a parent reference is a caller error, not a name to
	// normalise.
	if err := RefuseUnsafeSubject(ctx, subject); err != nil {
		return "", err
	}
	slug := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(subject), "-"), "-")
	if slug == "" || slug == "." || slug == ".." {
		return "", errors.Errorf(ctx, "subject %q does not slug to a safe file name", subject)
	}
	if strings.ContainsAny(slug, `/\`) || strings.ContainsRune(slug, filepath.Separator) {
		return "", errors.Errorf(ctx, "subject %q slugs to a path separator", subject)
	}
	return slug, nil
}

// StatePath is `<OutputDir>/<slug>.json` — the stored digest record.
func StatePath(ctx context.Context, cfg Config, subject string) (string, error) {
	return sluggedPath(ctx, cfg.outputDir(), subject, ".json")
}

// TickPath is `<OutputDir>/<slug>.tick.txt` — the operator-facing frame.
func TickPath(ctx context.Context, cfg Config, subject string) (string, error) {
	return sluggedPath(ctx, cfg.outputDir(), subject, ".tick.txt")
}

// RowsPath is `<OutputDir>/<slug>.rows.json` — the classified rows as DATA.
//
// The tick file is the rendered frame; this is the same tick's classification in
// a form a reader can serve without re-running Prepare. It exists because the
// sweep is expensive (a full vault scan, measured at 3m12s across three roots)
// and an HTTP route that re-ran it per request timed out before answering.
//
// ⚠️ The frame is never parsed to recover this: it is a rendered box table, and
// parsing it would reintroduce the "derive it again" defect the cached rows
// exist to remove.
func RowsPath(ctx context.Context, cfg Config, subject string) (string, error) {
	return sluggedPath(ctx, cfg.outputDir(), subject, ".rows.json")
}

// CardPath is `<OutputDir>/<slug>.card.json` — the card payload side file.
func CardPath(ctx context.Context, cfg Config, subject string) (string, error) {
	return sluggedPath(ctx, cfg.outputDir(), subject, ".card.json")
}

// RowsPathForRead returns the newest cached rows file for a subject.
//
// The READER and the WRITER hold different configs: a consolidated daemon gives
// each gate its own `<StateDir>/vaults/<vault>` root, while /api/1.0/sweep is
// built from the flags alone and knows no family. Reading the primary path alone
// would answer 503 for every subject on a consolidated daemon, and a consumer that
// gets 503 re-derives the classification — the defect this cache exists to remove.
//
// So: the NEWEST existing candidate across the flat primary and the per-vault
// roots. It used to return the primary whenever that file existed at all,
// however old, and that ordering was the whole bug (measured 2026-12-11): the
// legacy flat files stopped being written when the per-family split landed, yet
// they shadowed every fresh per-family file, so the route answered 503 with a
// four-day-old age while a fresh copy sat one directory away.
//
// A config that carries its own OutputDir is already family-scoped and reads only
// its own file — that is what `?vault=` selects, and it is how a duplicated slug
// stops cross-serving.
func RowsPathForRead(ctx context.Context, cfg Config, subject string) (string, error) {
	return newestForRead(ctx, cfg, subject, ".rows.json")
}

// stateReadPathInDir resolves a file in dir for reading: moved first, then the
// pre-move dir when the moved file is missing.
func stateReadPathInDir(cfg Config, dir, name string) string {
	primary := filepath.Join(dir, name)
	if _, err := os.Stat(primary); err == nil {
		return primary
	}
	if cfg.LegacyStateDir != "" && cfg.LegacyStateDir != dir {
		candidates := []string{filepath.Join(cfg.LegacyStateDir, name)}
		if rel, relErr := filepath.Rel(cfg.StateDir, dir); relErr == nil &&
			rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			candidates = append([]string{filepath.Join(cfg.LegacyStateDir, rel, name)}, candidates...)
		}
		for _, candidate := range candidates {
			if _, err := os.Stat(candidate); err == nil {
				return candidate
			}
		}
	}
	return primary
}

// stateReadPath resolves a StateDir file for reading: moved first, then the
// pre-move dir when the moved file is missing.
func stateReadPath(cfg Config, name string) string {
	return stateReadPathInDir(cfg, cfg.StateDir, name)
}

// stateReadDirs returns the dirs a read-only scan should visit: the moved dir
// first, then the pre-move dir when it differs.
func stateReadDirs(cfg Config) []string {
	dirs := []string{cfg.StateDir}
	if cfg.LegacyStateDir != "" && cfg.LegacyStateDir != cfg.StateDir {
		dirs = append(dirs, cfg.LegacyStateDir)
	}
	return dirs
}

// statePathForLoad resolves the state file for a read, falling back to the
// pre-move dir when the moved file is missing; writes still use StatePath.
func statePathForLoad(ctx context.Context, cfg Config, subject string) (string, error) {
	primary, err := StatePath(ctx, cfg, subject)
	if err != nil {
		return "", err
	}
	slug, slugErr := Slug(ctx, subject)
	if slugErr != nil {
		return primary, nil
	}
	return stateReadPathInDir(cfg, cfg.outputDir(), slug+".json"), nil
}

// StatePathForRead returns the state file a READER should open for a subject.
//
// It is the same reader/writer split RowsPathForRead exists for, and the same
// defect appears without it: a consolidated daemon gives each gate its own
// `<StateDir>/vaults/<vault>` root, while /api/1.0/sweep/verdict is built from
// the flags alone and knows no family.
//
// Same ordering as RowsPathForRead — the newest candidate wins — because a
// primary-first short-circuit here leaves the verdict route (the one every live
// 503 came from) answering from the flat directory.
func StatePathForRead(ctx context.Context, cfg Config, subject string) (string, error) {
	return newestForRead(ctx, cfg, subject, ".json")
}

// newestForRead is the one reader-side resolution both ForRead functions use.
//
// Candidates are the flat primary and every `<StateDir>/vaults/<vault>/` match;
// the newest existing one wins. When none exists it returns the primary path, so
// the caller's own stat fails and its "nothing has written this" reason survives
// instead of being replaced by an empty success.
func newestForRead(ctx context.Context, cfg Config, subject, suffix string) (string, error) {
	primary, err := sluggedPath(ctx, cfg.outputDir(), subject, suffix)
	if err != nil {
		return "", err
	}
	// An explicit OutputDir means the reader already knows its family: serve that
	// family's file and never fall through to another family's copy of the slug.
	if strings.TrimSpace(cfg.OutputDir) != "" {
		return stateReadPathInDir(cfg, cfg.OutputDir, filepath.Base(primary)), nil
	}
	candidates := []string{primary}
	if matches, globErr := filepath.Glob(
		filepath.Join(cfg.StateDir, "vaults", "*", filepath.Base(primary)),
	); globErr == nil {
		candidates = append(candidates, matches...)
	}
	if cfg.LegacyStateDir != "" && cfg.LegacyStateDir != cfg.StateDir {
		legacyPrimary := filepath.Join(cfg.LegacyStateDir, filepath.Base(primary))
		candidates = append(candidates, legacyPrimary)
		if matches, globErr := filepath.Glob(
			filepath.Join(cfg.LegacyStateDir, "vaults", "*", filepath.Base(primary)),
		); globErr == nil {
			candidates = append(candidates, matches...)
		}
	}
	newest, newestMod := "", time.Time{}
	for _, candidate := range candidates {
		info, statErr := os.Stat(candidate)
		if statErr != nil {
			continue
		}
		if info.ModTime().After(newestMod) {
			newest, newestMod = candidate, info.ModTime()
		}
	}
	if newest == "" {
		return primary, nil
	}
	return newest, nil
}

// GateOutputDirName turns a vault name into the directory name a gate writes its
// per-family files under.
//
// Anything outside the safe alphabet becomes a dash, and a name that had to be
// changed gets a short suffix of its original, so two vault names can never
// sanitize onto one directory and share a digest.
//
// It lives here rather than in the daemon's wiring because the READER needs the
// same mapping as the writer: `?vault=<family>` resolves to this directory, and a
// second copy of the rule would let the selector name a directory the gates never
// write to.
func GateOutputDirName(vaultName string) string {
	trimmed := strings.TrimSpace(vaultName)
	safe := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return r
		case r == '-', r == '_', r == '.':
			return r
		default:
			return '-'
		}
	}, trimmed)
	if safe == "" || safe == "." || safe == ".." {
		return "unknown-vault"
	}
	if safe == trimmed {
		return safe
	}
	digest := sha256.Sum256([]byte(trimmed))
	return safe + "-" + hex.EncodeToString(digest[:3])
}

// WithFamilyOutput scopes a reader config to one family's output directory.
//
// It is what `?vault=<family>` applies, and it exists so a subject slug that two
// families both track cannot be answered with the other family's rows: the
// scoped config reads exactly one file.
func WithFamilyOutput(ctx context.Context, cfg Config, family string) (Config, error) {
	name := strings.TrimSpace(family)
	if name == "" {
		return cfg, errors.Errorf(ctx, "family name is empty")
	}
	if err := RefuseUnsafeSubject(ctx, name); err != nil {
		return cfg, err
	}
	cfg.OutputDir = filepath.Join(cfg.StateDir, "vaults", GateOutputDirName(name))
	return cfg, nil
}

// FamilyFromPath names the family a resolved reader path belongs to, or "" when
// the path is the flat primary.
//
// The flat primary is `<StateDir>/<slug>.<suffix>`, whose directory is the PARENT
// of `<StateDir>/vaults`, so `filepath.Rel` answers `..` for it. That is not a
// family name and must not be reported as one: a caller echoing the answer would
// name a family that does not exist, and a caller scoping a second read by it
// would resolve `<StateDir>/vaults/..`, i.e. the flat directory again.
func FamilyFromPath(cfg Config, path string) string {
	rel, err := filepath.Rel(filepath.Join(cfg.StateDir, "vaults"), filepath.Dir(path))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	if strings.ContainsRune(rel, filepath.Separator) {
		return ""
	}
	return rel
}

// SettledPath is `<SettledDir>/<slug>.json` — the settled-ask memory.
func SettledPath(ctx context.Context, cfg Config, subject string) (string, error) {
	return sluggedPath(ctx, cfg.SettledDir, subject, ".json")
}

// CadencePath is `<StateDir>/<branch>--<slug>.cadence`.
//
// The branch prefix is load-bearing: a topic and a goal may share a name, and the
// two cadence records must not collide.
func CadencePath(ctx context.Context, cfg Config, branch, subject string) (string, error) {
	slug, err := Slug(ctx, subject)
	if err != nil {
		return "", err
	}
	return filepath.Join(cfg.StateDir, branch+"--"+slug+".cadence"), nil
}

// sluggedPath joins a slugged subject and a suffix under a directory.
func sluggedPath(ctx context.Context, dir, subject, suffix string) (string, error) {
	slug, err := Slug(ctx, subject)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, slug+suffix), nil
}
