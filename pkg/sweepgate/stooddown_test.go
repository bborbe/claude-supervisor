// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"errors"
	"testing"
)

// stubSubjectSource is a SubjectSource that answers with one fixed document.
type stubSubjectSource struct {
	doc   PageDocument
	found bool
	err   error
}

func (s stubSubjectSource) ListSubjects(context.Context, string, string) ([]string, error) {
	return nil, s.err
}

func (s stubSubjectSource) Page(context.Context, string, string) (PageDocument, bool, error) {
	return s.doc, s.found, s.err
}

func TestStoodDownReadsTypedRunningFields(t *testing.T) {
	cfg := Config{SubjectPages: stubSubjectSource{
		doc:   PageDocument{Running: false, RunningSet: true},
		found: true,
	}}
	stopped, err := stoodDown(context.Background(), cfg, "goal", "Goal A")
	if err != nil {
		t.Fatalf("stoodDown error = %v", err)
	}
	if !stopped {
		t.Fatal("explicit running: false must be a stand-down")
	}
}

func TestStoodDownAbsentRunningKeyIsNotAStandDown(t *testing.T) {
	cfg := Config{SubjectPages: stubSubjectSource{
		doc:   PageDocument{Running: false, RunningSet: false},
		found: true,
	}}
	stopped, err := stoodDown(context.Background(), cfg, "goal", "Goal A")
	if err != nil {
		t.Fatalf("stoodDown error = %v", err)
	}
	if stopped {
		t.Fatal("a page with no running key must not be stood down")
	}
}

func TestStoodDownRunningTrueIsNotAStandDown(t *testing.T) {
	cfg := Config{SubjectPages: stubSubjectSource{
		doc:   PageDocument{Running: true, RunningSet: true},
		found: true,
	}}
	stopped, err := stoodDown(context.Background(), cfg, "goal", "Goal A")
	if err != nil {
		t.Fatalf("stoodDown error = %v", err)
	}
	if stopped {
		t.Fatal("running: true must not be a stand-down")
	}
}

func TestStoodDownFailsClosedOnVaultAPIOutage(t *testing.T) {
	cfg := Config{SubjectPages: stubSubjectSource{err: errors.New("vault-api unavailable")}}
	_, err := stoodDown(context.Background(), cfg, "goal", "Goal A")
	if err == nil {
		t.Fatal("an outage must return an error so the caller withholds")
	}
}

func TestStoodDownOperatorFlagIsNotAStandDown(t *testing.T) {
	cfg := Config{SubjectPages: stubSubjectSource{
		doc:   PageDocument{Running: false, RunningSet: true, OperatorFlagged: true},
		found: true,
	}}
	stopped, err := stoodDown(context.Background(), cfg, "goal", "Goal A")
	if err != nil {
		t.Fatalf("stoodDown error = %v", err)
	}
	if stopped {
		t.Fatal("an operator-flagged page counts as running")
	}
}
