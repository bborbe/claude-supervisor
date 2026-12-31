// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package nextfocus

// The ranking constants mirror the deleted Python ranking script: CAP candidates per round,
// PROPOSAL_CAP proposal cards, one reserved slot for the objective furthest below
// its stated share, and a per-objective cap on non-urgent proposals.
const (
	RankCap         = 5
	ProposalCap     = 3
	ReservedSlots   = 1
	CapPerObjective = 2
)

// terminalStatuses are the statuses that remove a row from every ranking.
var terminalStatuses = map[string]bool{"completed": true, "aborted": true}

// RankSource is a candidate's citation — the plan file and the heading line a reader
// lands on, or the task file itself for a due-today row.
type RankSource struct {
	Period string `json:"period"`
	File   string `json:"file"`
	Line   int    `json:"line"`
}

// RankCandidate is one ranked row or one proposal. The optional fields mirror the
// Python's lazily-added dict keys: `action` is absent on a `phase: todo` row (never an
// empty one), `rank`/`reserved` appear on emitted rows, `card_key`/`payload` on
// proposals, `withheld_by` on a row held back by the per-objective cap.
type RankCandidate struct {
	Kind          string     `json:"kind"`
	Name          string     `json:"name"`
	Source        RankSource `json:"source"`
	Why           string     `json:"why"`
	Phase         string     `json:"phase"`
	Status        string     `json:"status"`
	NeedsApproval bool       `json:"needs_approval"`
	Action        string     `json:"action,omitempty"`
	Rank          int        `json:"rank,omitempty"`
	Reserved      bool       `json:"reserved,omitempty"`
	CardKey       string     `json:"card_key,omitempty"`
	Payload       string     `json:"payload,omitempty"`
	WithheldBy    string     `json:"withheld_by,omitempty"`
}

// RankCapacity is the capacity read. `live`/`target` are null when unreadable —
// `unknown` is a value, never `0`.
type RankCapacity struct {
	Live     *int   `json:"live"`
	Target   *int   `json:"target"`
	Source   string `json:"source"`
	BelowCap bool   `json:"below_cap"`
}

// RankDeficit is one objective's stated share against its actual share.
type RankDeficit struct {
	Name    string  `json:"name"`
	Stated  float64 `json:"stated"`
	Actual  float64 `json:"actual"`
	Deficit float64 `json:"deficit"`
}

// RankResult is the whole reading — the JSON shape `--json` prints and the object
// `render` is built from.
type RankResult struct {
	AsOf              string           `json:"as_of"`
	Capacity          RankCapacity     `json:"capacity"`
	Alerts            string           `json:"alerts"`
	ObjectiveDeficits []RankDeficit    `json:"objective_deficits"`
	DeficitState      string           `json:"deficit_state"`
	ReservedSlot      *RankDeficit     `json:"reserved_slot"`
	ReservedRow       *string          `json:"reserved_row"`
	Candidates        []RankCandidate  `json:"candidates"`
	Overflow          []string         `json:"overflow"`
	Added             []RankCandidate  `json:"added"`
	Proposed          []RankCandidate  `json:"proposed"`
	ProposedOverflow  []string         `json:"proposed_overflow"`
	ProposedWithheld  []string         `json:"proposed_withheld"`
	Dismissed         []map[string]any `json:"dismissed"`
	Notes             []string         `json:"notes"`
	Render            string           `json:"render"`
}

// pageKey is the (kind, name) identity every dedupe and planned-set lookup uses: a
// task and a goal can share a filename, so the name alone is not a key.
type pageKey struct {
	kind string
	name string
}

// planItem is one parsed plan row: the heading's title, its 1-based line and the page
// names it links to.
type planItem struct {
	Title string
	Line  int
	Names []string
}

// DeferredName is one page name listed under a weekly note's `# Explicitly Deferred`.
type DeferredName struct {
	Name string
	Line int
}

// statedShare is one objective page's `stated_share`.
type statedShare struct {
	Name  string
	Value float64
}
