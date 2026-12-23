// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package flaggedtriage

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// One triage run passes three files between its steps: the check's report, the
// readers' verdicts and what each wake did. Rows are addressed by number in all of
// them, so no page text ever has to pass through a shell.

// checkMaxAge is how old a check may be when a row is woken from it.
const checkMaxAge = time.Hour

// readCheck reads the report `flagged-triage --json` printed.
func readCheck(ctx context.Context, path string) (*Report, error) {
	raw, err := os.ReadFile(path) // #nosec G304 -- the operator's own argument
	if err != nil {
		return nil, errors.Wrap(ctx, err, "read check file")
	}
	var report Report
	if err := json.Unmarshal(raw, &report); err != nil {
		return nil, errors.Wrap(ctx, err, "decode check file")
	}
	if report.CheckedAt.IsZero() {
		return nil, errors.New(ctx, "the check file is no flagged-triage report")
	}
	for i, row := range report.Rows {
		if row.Number != i+1 || !slices.Contains(Verdicts, row.Verdict) {
			return nil, errors.Errorf(ctx, "check file: row %d is malformed", i+1)
		}
	}
	return &report, nil
}

// needsReader reports whether a row was left to a reader.
func (r Row) needsReader() bool { return r.Verdict == CouldNotVerify && r.Reason == needsReading }

// reading is a reader's verdict on one row.
type reading struct {
	verdict  Verdict
	reason   string
	question string
}

// readReadings parses `<row> | <verdict> | <reason> | <question>` lines. One bad line
// refuses the file: a verdict that lands on the wrong row restarts the wrong work.
func readReadings(ctx context.Context, path string, check *Report) (map[int]reading, error) {
	readings := map[int]reading{}
	if path == "" {
		return readings, nil
	}
	raw, err := os.ReadFile(path) // #nosec G304 -- the operator's own argument
	if err != nil {
		return nil, errors.Wrap(ctx, err, "read readings file")
	}
	for i, line := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.SplitN(line, "|", 4)
		for len(fields) < 4 {
			fields = append(fields, "")
		}
		for at := range fields {
			fields[at] = strings.TrimSpace(fields[at])
		}
		fail := func(why string) error {
			return errors.Errorf(ctx, "readings line %d (%s): %s", i+1, clip(oneLine(line), 60), why)
		}
		number, err := strconv.Atoi(fields[0])
		got := reading{verdict: Verdict(fields[1]), reason: oneLine(fields[2]), question: oneLine(fields[3])}
		switch {
		case err != nil || number < 1 || number > len(check.Rows):
			return nil, fail("no such row")
		case !check.Rows[number-1].needsReader():
			return nil, fail("the check decided this row")
		case readings[number].verdict != "":
			return nil, fail("the row has a reading already")
		case got.verdict == Running || !slices.Contains(Verdicts, got.verdict):
			return nil, fail("not a reader's verdict")
		case got.reason == "":
			return nil, fail("no reason")
		case got.verdict == NeedsOperator && got.question == "":
			return nil, fail("no question")
		}
		readings[number] = got
	}
	return readings, nil
}

// The results a wake records.
const (
	resultWritten = "written"
	resultOpened  = "opened"
	resultPending = "pending"
	resultRefused = "refused"
	resultFailed  = "failed"
)

// wakeOutcome is one line of the outcomes file. The last line of a row counts.
type wakeOutcome struct {
	Row    int    `json:"row"`
	Result string `json:"result"`
	Detail string `json:"detail,omitempty"`
	// Entry is the Progress entry a wake wrote, with the park it was about to clear.
	// A failed wake continues from it.
	Entry     string    `json:"entry,omitempty"`
	WrittenAt time.Time `json:"written_at,omitzero"`
	DeferDate string    `json:"defer_date,omitempty"`
	ParkEvent string    `json:"park_event,omitempty"`
}

// readOutcomes returns the last outcome of each row; an absent file holds none.
func readOutcomes(ctx context.Context, path string) (map[int]wakeOutcome, error) {
	outcomes := map[int]wakeOutcome{}
	if path == "" {
		return outcomes, nil
	}
	raw, err := os.ReadFile(path) // #nosec G304 -- the operator's own argument
	if stderrors.Is(err, fs.ErrNotExist) {
		return outcomes, nil
	}
	if err != nil {
		return nil, errors.Wrap(ctx, err, "read outcomes file")
	}
	for i, line := range bytes.Split(raw, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var got wakeOutcome
		if err := json.Unmarshal(line, &got); err != nil {
			return nil, errors.Wrapf(ctx, err, "decode outcomes line %d", i+1)
		}
		outcomes[got.Row] = got
	}
	return outcomes, nil
}

func appendOutcome(ctx context.Context, path string, got wakeOutcome) error {
	if path == "" {
		return nil
	}
	raw, err := json.Marshal(got)
	if err != nil {
		return errors.Wrap(ctx, err, "encode outcome")
	}
	// #nosec G304 -- the operator's own argument
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return errors.Wrap(ctx, err, "open outcomes file")
	}
	_, writeErr := file.Write(append(raw, '\n'))
	return errors.Wrap(ctx, stderrors.Join(writeErr, file.Close()), "write outcome")
}
