// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// classifierRowsArtifact is the classifier output for one tick, written beside
// the bucket record so the saved store can be compared against the classifier's
// own rows rather than against itself.
type classifierRowsArtifact struct {
	Subject      string          `json:"subject"`
	Vault        string          `json:"vault"`
	ClassifiedAt string          `json:"classified_at"`
	Rows         []sweepgate.Row `json:"rows"`
}

// runWriteBuckets computes the subject's bucket classification from the Go
// classifier (pkg/sweepgate) and writes it to the gate's bucket path.
//
// The typed classification that used to arrive on stdin is gone: the classifier
// runs on demand for the subject — watched by the sweep gate or not, including a
// takeover goal with no cached rows file — and its rows are mapped onto the
// vault's declared runbook bucket names. A malformed, empty or stale result
// writes nothing.
func runWriteBuckets(
	ctx context.Context,
	vault, subject, runbook string,
	stdout, stderr io.Writer,
) int {
	declared, declarationErr := declaredBucketNamesFor(ctx, vault, runbook)
	if declarationErr != "" {
		fmt.Fprintln(stderr, declarationErr)
		return exitUsage
	}
	tracked, trackedErr := stagedTrackedNamesForSubject(subject)
	if trackedErr != nil {
		fmt.Fprintf(stderr,
			"no staged tracked set to classify (%s) — run --write-tracked first\n", trackedErr.Error())
		return exitUsage
	}
	cfg, configErr := sweepgateConfigFor(ctx, vault, subject)
	if configErr != nil {
		fmt.Fprintf(stderr, "could not build the classifier config: %s\n", configErr.Error())
		return exitUsage
	}
	noteStaleCachedRows(ctx, cfg, subject, stderr)
	rows, classifyErr := sweepgate.ClassifiedRows(ctx, cfg)
	if classifyErr != nil {
		fmt.Fprintf(stderr, "refusing classifier output: %s — nothing written.\n", classifyErr.Error())
		return exitUsage
	}
	if mismatchErr := rowSetMismatchError(ctx, rows, tracked); mismatchErr != nil {
		fmt.Fprintf(stderr, "refusing classifier output: %s — nothing written.\n", mismatchErr.Error())
		return exitUsage
	}
	sets, setsErr := sweepgate.RunbookBucketSets(ctx, rows, declared)
	if setsErr != nil {
		fmt.Fprintf(stderr, "refusing classifier output: %s — nothing written.\n", setsErr.Error())
		return exitUsage
	}
	parsed, shapeErr := bucketSetsValue(ctx, sets, declared)
	if shapeErr != "" {
		fmt.Fprintf(stderr, "refusing classifier output: %s — nothing written.\n", shapeErr)
		return exitUsage
	}
	if err := writeClassifierRows(ctx, subject, vault, rows, cfg.Now.Now().Time()); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	path := bucketsPath(subject)
	if err := writeFileAtomic(ctx, path, []byte(encodeSortedJSON(parsed))); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintln(stdout, path)
	return 0
}

// sweepgateConfigFor builds the classifier config for one vault and subject.
//
// It mirrors the daemon's per-family config: the vault-api task and subject
// sources, the family's output directory (where the gate's state and cached rows
// live), and the shared state root. Running ClassifiedRows against it is the
// same classification the gate renders, scoped to this one vault and subject.
func sweepgateConfigFor(ctx context.Context, vault, subject string) (sweepgate.Config, error) {
	cfg := sweepgate.Config{Vault: vault, Subject: subject}
	resolved, err := cfg.WithDefaults(ctx)
	if err != nil {
		return sweepgate.Config{}, err
	}
	resolved, err = sweepgate.WithFamilyOutput(ctx, resolved, vaultNameOf(vault))
	if err != nil {
		return sweepgate.Config{}, err
	}
	client := vaultAPIClient()
	resolved.Tasks = &sweepgateTaskSource{client: client}
	resolved.SubjectPages = &sweepgateSubjectSource{client: client, now: resolved.Now}
	resolved.SettledDir = filepath.Join(resolved.OutputDir, "settled")
	return resolved, nil
}

// noteStaleCachedRows names a cached rows file the classifier is NOT reading
// because it is stale. The classifier always runs on demand here; the note makes
// the refusal observable instead of leaving a stale cache silently unused.
func noteStaleCachedRows(
	ctx context.Context,
	cfg sweepgate.Config,
	subject string,
	stderr io.Writer,
) {
	rowsPath, err := sweepgate.RowsPathForRead(ctx, cfg, subject)
	if err != nil {
		return
	}
	info, statErr := os.Stat(rowsPath)
	if statErr != nil {
		return
	}
	age := cfg.Now.Now().Time().Sub(info.ModTime())
	limit := sweepgate.StaleRowsLimit(cfg.Interval)
	if age > limit {
		fmt.Fprintf(stderr,
			"note: refusing stale cached rows %s (age %s > %s); classifying on demand\n",
			rowsPath, age.Round(time.Second), limit)
	}
}

// rowSetMismatchError refuses a classifier row set that is not the tracked set
// the drive leg uses. Both directions are named — a tracked task with no
// classified row and a classified row the tracked set does not carry.
func rowSetMismatchError(ctx context.Context, rows []sweepgate.Row, tracked []string) error {
	classified := make(map[string]bool, len(rows))
	for _, row := range rows {
		classified[strings.TrimSpace(row.Name)] = true
	}
	trackedSet := make(map[string]bool, len(tracked))
	for _, name := range tracked {
		trackedSet[strings.TrimSpace(name)] = true
	}
	missing := make([]string, 0)
	for name := range trackedSet {
		if !classified[name] {
			missing = append(missing, name)
		}
	}
	extra := make([]string, 0)
	for name := range classified {
		if !trackedSet[name] {
			extra = append(extra, name)
		}
	}
	if len(missing) == 0 && len(extra) == 0 {
		return nil
	}
	sort.Strings(missing)
	sort.Strings(extra)
	return errors.Errorf(ctx,
		"classifier rows do not match the staged tracked set (tracked %d, classified %d; missing: %s; extra: %s)",
		len(trackedSet), len(classified), summariseNames(missing), summariseNames(extra))
}

func summariseNames(names []string) string {
	const limit = 10
	if len(names) == 0 {
		return "none"
	}
	if len(names) <= limit {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s … and %d more", strings.Join(names[:limit], ", "), len(names)-limit)
}

// bucketSetsValue parses the bucket map into the shape the shared validator and
// encoder use, and runs the same shape check --save runs.
func bucketSetsValue(
	ctx context.Context,
	sets map[string][]string,
	declared map[string]bool,
) (*jsonObject, string) {
	encoded, err := json.Marshal(sets)
	if err != nil {
		return nil, "encode bucket sets: " + err.Error()
	}
	parsed, parseErr := parseJSONValue(ctx, encoded)
	if parseErr != nil {
		return nil, parseErr.Error()
	}
	if shapeErr := bucketShapeError(parsed, declared); shapeErr != "" {
		return nil, shapeErr
	}
	object, ok := parsed.(*jsonObject)
	if !ok {
		return nil, "bucket sets must be a non-empty JSON object"
	}
	return object, ""
}

// writeClassifierRows writes this tick's classifier output to its own file.
func writeClassifierRows(
	ctx context.Context,
	subject, vault string,
	rows []sweepgate.Row,
	now time.Time,
) error {
	artifact := classifierRowsArtifact{
		Subject:      subject,
		Vault:        vault,
		ClassifiedAt: now.Format(time.RFC3339),
		Rows:         rows,
	}
	data, err := json.MarshalIndent(artifact, "", "  ")
	if err != nil {
		return errorsWrapf(ctx, err, "encode classifier rows for %s", subject)
	}
	data = append(data, '\n')
	return writeFileAtomic(ctx, classifierRowsPath(subject), data)
}

// stagedTrackedNamesForSubject reads the tracked set the caller staged for the
// drive leg. A missing file is an error; an empty file returns no names.
func stagedTrackedNamesForSubject(subject string) ([]string, error) {
	data, err := readFileWithLegacy(trackedPath(subject))
	if err != nil {
		return nil, err
	}
	names := make([]string, 0)
	for _, line := range splitLines(string(data)) {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			names = append(names, trimmed)
		}
	}
	return names, nil
}

// staleBucketSetsReason refuses a staged bucket file that is not this tick's:
// the classifier rows written beside it predate the payload, or the bucket file
// predates the classifier rows. It returns "" when no classifier rows file
// exists yet (a subject swept before this contract), leaving the older save
// behaviour intact.
func staleBucketSetsReason(env *gateEnv, subject, payloadFile string) string {
	classifierPath := classifierRowsPath(subject)
	classifierInfo, classifierErr := os.Stat(classifierPath)
	if classifierErr != nil {
		return ""
	}
	if payloadInfo, payloadErr := statWithLegacy(payloadFile); payloadErr == nil &&
		classifierInfo.ModTime().Before(payloadInfo.ModTime()) {
		return fmt.Sprintf("classifier rows %s predate the payload %s — this tick has not classified",
			pyRepr(classifierPath), pyRepr(payloadFile))
	}
	bucketPath := env.bucketsPath(subject)
	if bucketInfo, bucketErr := statWithLegacy(bucketPath); bucketErr == nil &&
		bucketInfo.ModTime().Before(classifierInfo.ModTime()) {
		return fmt.Sprintf("bucket sets %s predate the classifier rows %s",
			pyRepr(bucketPath), pyRepr(classifierPath))
	}
	return ""
}

// statWithLegacy stats path, falling back to its pre-move twin when the moved
// file does not exist yet.
func statWithLegacy(path string) (os.FileInfo, error) {
	info, err := os.Stat(path)
	if err == nil || !os.IsNotExist(err) {
		return info, err
	}
	if legacy := legacyPathFor(path); legacy != "" {
		return os.Stat(legacy)
	}
	return info, err
}
