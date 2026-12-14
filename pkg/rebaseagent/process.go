// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package rebaseagent

import (
	"strconv"
	"strings"
	"time"
)

// The verdicts a row can carry.
const (
	VerdictRefused = "REFUSED"
	VerdictError   = "ERROR"
	VerdictUnknown = "UNKNOWN"
)

// ProcessDeps are the operations one PR's verdict needs.
//
// Every one is injected so each refusal arm is testable without a repository, a worktree or a
// board — and so the ordering of the refusals (before the rebase, never after) is asserted
// rather than assumed.
type ProcessDeps struct {
	Env Env
	Now time.Time

	DirExists    func(path string) bool
	ChangedPaths func(number int) []string
	FetchHead    func(number int) (string, error)
	Behind       func(headSHA string) (int, error)
	Mkdtemp      func() (string, error)
	WorktreeAdd  func(scratch, headSHA string) error
	WorktreeDrop func(scratch string)

	Rebase            func(scratch, headSHA string) (string, error)
	Delta             func(baseSHA, headSHA string) ([]string, error)
	GateLinear        func() string
	GateHeadingGuard  func() string
	GateDroppedBullet func() string
	GatePlacement     func(bullets []string) string
	GateSingleUnrel   func() string
	GateNoop          func() string

	NewSHA        func(scratch string) (string, error)
	UpdateRef     func(number int, sha string) error
	PublishBundle func(repo string, number int) (string, error)
	PushLine      func(operatorPath, branch, headSHA string, number int, bundle string) string
	BoardPost     func(row Row) Row
}

// PR is the slice of a PR the sweep reads.
type PR struct {
	Number     int
	HeadRef    string
	Title      string
	HeadRepo   string
	IsDraft    bool
	Review     string
	MergeState string
	Mergeable  string
}

// ProcessPR decides one PR's verdict and returns its row.
//
// ⚠️ **The refusals run BEFORE the rebase, in this order**, because each one would otherwise
// spend a worktree and a rebase to discover it cannot finish: a missing repo path, a fork head,
// an unreadable changed-path list, a prod pin, and an unconfigured transfer channel.
//
// ⚠️ **The board write sits OUTSIDE the try.** A store that is down must not reach the
// `except Exception` arm and turn a good rebase into an ERROR verdict.
func ProcessPR(deps ProcessDeps, cfg Repo, pr PR, keepScratch bool) Row {
	row := Row{
		Repo: cfg.Repo, PR: pr.Number, Branch: pr.HeadRef, Verdict: "", Behind: nil,
	}

	if !deps.DirExists(cfg.Path) {
		row.Verdict = VerdictError
		row.Reason = "repo path does not exist: " + cfg.Path
		return row
	}

	if pr.HeadRepo != "" && pr.HeadRepo != cfg.Repo {
		row.Verdict = VerdictRefused
		row.Reason = "PR head lives in " + pr.HeadRepo + ", not " + cfg.Repo +
			" — the push line would target the wrong remote, so a fork PR is not a rebase candidate"
		return row
	}

	changed := deps.ChangedPaths(pr.Number)
	if changed == nil {
		row.Verdict = VerdictError
		row.Reason = "could not read the PR's changed paths — prod-pin check unavailable"
		return row
	}

	if pin := ProdPinReason(PullRequest{
		Title: pr.Title, HeadRefName: pr.HeadRef,
	}, changed); pin != "" {
		row.Verdict = VerdictRefused
		row.Reason = "prod-pin PR — the operator's approval, not a rebase candidate (" + pin + ")"
		return row
	}

	// Before the rebase, not after: a deployment with no transfer channel would otherwise
	// spend a worktree and a rebase to discover it cannot hand the result over.
	if unconfigured := TransferRefusal(deps.Env); unconfigured != "" {
		row.Verdict = VerdictRefused
		row.Reason = unconfigured
		return row
	}

	scratch := ""
	func() {
		defer func() {
			if scratch != "" && !keepScratch && deps.WorktreeDrop != nil {
				deps.WorktreeDrop(scratch)
			}
		}()
		headSHA, err := deps.FetchHead(pr.Number)
		if err != nil {
			row.Verdict, row.Reason = VerdictRefused, err.Error()
			return
		}
		behind, err := deps.Behind(headSHA)
		if err != nil {
			row.Verdict, row.Reason = VerdictError, err.Error()
			return
		}
		row.Behind = behind

		scratch, err = deps.Mkdtemp()
		if err != nil {
			row.Verdict, row.Reason = VerdictError, err.Error()
			return
		}
		if err := deps.WorktreeAdd(scratch, headSHA); err != nil {
			row.Verdict, row.Reason = VerdictRefused, err.Error()
			return
		}

		baseSHA, err := deps.Rebase(scratch, headSHA)
		if err != nil {
			classifyRefusal(&row, err)
			return
		}
		bullets, err := deps.Delta(baseSHA, headSHA)
		if err != nil {
			classifyRefusal(&row, err)
			return
		}

		var failures []string
		for _, gate := range []string{
			deps.GateLinear(), deps.GateHeadingGuard(), deps.GateDroppedBullet(),
			deps.GatePlacement(bullets), deps.GateSingleUnrel(), deps.GateNoop(),
		} {
			if gate != "" {
				failures = append(failures, gate)
			}
		}
		if size := GateSize(0, 0, cfg.MaxAdditions, cfg.MaxChangedFiles); size != "" {
			failures = append(failures, size)
		}
		if len(failures) > 0 {
			row.Verdict = VerdictRefused
			row.Reason = "gate failed — " + strings.Join(failures, " ;; ")
			return
		}

		newSHA, err := deps.NewSHA(scratch)
		if err != nil {
			row.Verdict, row.Reason = VerdictError, err.Error()
			return
		}
		if err := deps.UpdateRef(pr.Number, newSHA); err != nil {
			row.Verdict, row.Reason = VerdictError, err.Error()
			return
		}

		bundle, err := deps.PublishBundle(cfg.Repo, pr.Number)
		if err != nil {
			row.Verdict, row.Reason = VerdictError, err.Error()
			return
		}
		row.Verdict = VerdictPush
		row.PushLine = deps.PushLine(OperatorPath(deps.Env, cfg.Repo), pr.HeadRef, headSHA,
			pr.Number, bundle)
	}()

	// The board write is deliberately OUTSIDE the attempt above.
	if row.Verdict == VerdictPush && BoardStore(deps.Env) != "" && deps.BoardPost != nil {
		row = deps.BoardPost(row)
	}
	return row
}

// classifyRefusal records a refusal as REFUSED and anything else as ERROR.
//
// ⚠️ **The two must not merge:** a REFUSED row is a decision about the PR, while an ERROR row
// says the sweep could not decide — and an operator reading "refused" for a crash would think a
// gate fired.
func classifyRefusal(row *Row, err error) {
	row.Reason = err.Error()
	if _, refused := err.(ErrRefusal); refused {
		row.Verdict = VerdictRefused
		return
	}
	row.Verdict = VerdictError
}

// SprintInt renders an int for a row value.
func SprintInt(value int) any { return strconv.Itoa(value) }
