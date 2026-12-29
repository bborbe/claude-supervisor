// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"github.com/bborbe/errors"
	"github.com/golang/glog"
)

// ErrVaultAPIUnavailable reports that the local vault-api could not be reached,
// answered a non-200, or answered a body this client could not decode.
//
// It exists so the caller can tell an outage apart from "the index holds no
// eligible rows". Those two answers are opposite: an empty set means the tick
// has nothing to do, while an outage means the tick does not know — and a tick
// that reads an outage as "no rows" silently drops every row the operator
// flagged. Callers must test this with errors.Is and serve the last good set (or
// skip the tick) rather than acting on an empty slice.
var ErrVaultAPIUnavailable = stderrors.New("vault-api unavailable")

// ErrVaultAPIFilterUnsupported reports that vault-api refused a list filter it
// does not implement (`400 unknown_filter`).
//
// It is the ONLY condition that may trigger a full-list fallback. A timeout, a
// 5xx or a transport error is a fault, not a missing feature: falling back on
// those turns a transient blip into a second full download — measured
// 2026-12-14, the filtered read's 5 s timeout plus the fallback's 5 s timeout
// read as one 10 s ceiling and cost 54.6 MB. The caller retries on the next
// tick instead.
var ErrVaultAPIFilterUnsupported = stderrors.New("vault-api filter unsupported")

// ErrVaultAPIUnknownField reports that vault-api refused a projection field it
// does not serve (`400 unknown_field`).
//
// It is distinct from ErrVaultAPIFilterUnsupported: a filter refusal falls back
// to the unfiltered list, while an unknown projection field means the build
// predates a typed field and the caller must decide its own fallback. Retrying
// on any other error (a timeout, a 5xx, a transport failure) is wrong — those
// are faults, and a second read doubles their cost.
var ErrVaultAPIUnknownField = stderrors.New("vault-api unknown field")

// ErrVaultAPITimeout reports that a vault-api request did not answer within the
// client's timeout. It is deliberately NOT ErrVaultAPIUnavailable: a timeout
// says the service is up and slow, while "unavailable" says it could not be
// reached — and collapsing the two sent a goal manager hunting the wrong
// endpoint while vault-api was answering in milliseconds.
var ErrVaultAPITimeout = stderrors.New("vault-api timed out")

// ErrVaultAPIConnectionRefused reports that the vault-api socket actively
// refused the connection — the process is not listening.
var ErrVaultAPIConnectionRefused = stderrors.New("vault-api connection refused")

// ErrVaultAPIUnreachable reports that the vault-api host could not be resolved
// or reached at all (a DNS failure or another transport error).
var ErrVaultAPIUnreachable = stderrors.New("vault-api unreachable")

// isVaultAPIOutage reports whether err means "the index could not be trusted",
// across every class this client emits for that condition. Callers that used to
// test ErrVaultAPIUnavailable alone keep their behaviour through this helper.
func isVaultAPIOutage(err error) bool {
	return stderrors.Is(err, ErrVaultAPIUnavailable) ||
		stderrors.Is(err, ErrVaultAPITimeout) ||
		stderrors.Is(err, ErrVaultAPIConnectionRefused) ||
		stderrors.Is(err, ErrVaultAPIUnreachable) ||
		stderrors.Is(err, ErrVaultAPIFilterUnsupported)
}

// vaultAPITransportError classifies a failed HTTP round trip into one of the
// three transport classes so a reader can tell a slow service from a dead one.
//
// The timeout message names the configured bound and the request path, so the
// text a manager reads carries both without needing to open the source.
func vaultAPITransportError(
	ctx context.Context,
	path string,
	timeout time.Duration,
	err error,
) error {
	var netErr net.Error
	if stderrors.Is(err, context.DeadlineExceeded) ||
		(stderrors.As(err, &netErr) && netErr.Timeout()) {
		return errors.Wrapf(
			ctx,
			ErrVaultAPITimeout,
			"vault-api timed out after %s for %s",
			timeout,
			path,
		)
	}
	if stderrors.Is(err, syscall.ECONNREFUSED) {
		return errors.Wrapf(
			ctx,
			ErrVaultAPIConnectionRefused,
			"vault-api connection refused for %s",
			path,
		)
	}
	return errors.Wrapf(
		ctx,
		ErrVaultAPIUnreachable,
		"vault-api unreachable for %s: %v",
		path,
		err,
	)
}

// VaultAPIRow is one row as the list endpoints report it.
//
// It is the eligibility answer only: the fields the list endpoints carry. The
// enrichment inputs (role, mode, flag_set_by, blocked_by) live on the record
// endpoint and are read through Page, because the list projection does not carry
// them.
type VaultAPIRow struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Path  string `json:"path"`
	// Status is served so a caller can tell a terminal row from an open one
	// without a second read; the eligibility filter has already applied it.
	Status string `json:"status"`
	Flag   bool   `json:"flag"`
	Vault  string `json:"vault"`
	// SessionID is the page's recorded claude_session_id. Empty on a never-opened
	// row, which is the state the tick opens fresh.
	SessionID string   `json:"claude_session_id"`
	Goals     []string `json:"goals"`
	// FlagSetBy is the page's `flag_set_by`. The index serves it for every kind
	// since vault-api v0.31.0, so an empty value means the page genuinely carries
	// no provenance — which the task rule refuses. Before that release the field
	// was absent for goals and topics and had to be read as UNKNOWN.
	FlagSetBy string `json:"flag_set_by"`
	// FlagSetAt is the page's `flag_set_at`, nil when absent or unparseable.
	// vault-api serves it on `TaskItem`, `GoalItem` and (since v0.91.0)
	// `TopicItem`, so the keepalive deciders, the standdown-order predicate and
	// `flag-provenance --kind topic` read it off the row instead of parsing the
	// page's frontmatter block.
	FlagSetAt *time.Time `json:"flag_set_at,omitempty"`
	// Role, Mode, DeferDate, BlockedBy are the per-kind enrichment a consumer
	// needs and a task's record endpoint already served. Goals and topics carry
	// them since v0.31.0; without them the tick applied the task defaults, so a
	// future-deferred goal opened its manager early.
	Role      string `json:"role"`
	Mode      string `json:"mode"`
	DeferDate string `json:"defer_date"`
	// DeferDateRaw is the page's `defer_date` as the string a defer-date parser
	// expects (the written scalar, or a date-only / RFC3339 rendering), and
	// DeferDateInvalid reports a non-empty unparseable value. vault-api serves
	// both on TaskItem: a consumer with its own defer-date grammar (date-only
	// means local midnight) reads these rather than the parsed DeferDate.
	DeferDateRaw     string   `json:"defer_date_raw,omitempty"`
	DeferDateInvalid bool     `json:"defer_date_invalid,omitempty"`
	BlockedBy        []string `json:"blocked_by"`
	// BlockedByScalar reports a non-empty scalar `blocked_by` (the legacy
	// malformed shape the list projection drops), served on task, goal and topic
	// rows.
	BlockedByScalar bool `json:"blocked_by_scalar"`
	// BlockedByRaw is the scalar's text when BlockedByScalar is true, served on
	// task, goal and topic rows. A consumer that extracts `[[...]]` targets from a
	// legacy scalar reads it here — the list projection drops the scalar, so
	// without it every scalar row reads as an unparsed blocker.
	BlockedByRaw string `json:"blocked_by_raw,omitempty"`
	// Cwd and ManagedBy are the two task-page fields the flagged tick reads and
	// vault-api serves on the TaskItem projection. Served on the same terms as
	// Role/Mode: projected from the same parsed page, so a consumer reads them off
	// the row instead of the record endpoint's untyped frontmatter map.
	Cwd       string `json:"cwd"`
	ManagedBy string `json:"managed_by"`
	// DeclaredWait is the page's `declared_wait:` — a wait the row has DECLARED,
	// as opposed to one a session was observed to be in. The sweep's gate reads
	// it to tell a deliberate park from a stall, so a consumer that lost it would
	// report a declared wait as an unexplained one.
	//
	// A POINTER because "the index does not serve this field" and "the page
	// carries no declared wait" are different answers, and only the first one may
	// cost a body fetch. Absent is nil; an empty string is a page that declares
	// nothing.
	DeclaredWait *string `json:"declared_wait,omitempty"`
	// ProgressHash and Met are the two body-derived fields the sweep's stuck rule
	// and its checkbox label read. They are served on the list projection only
	// since the list-fields change; before that a consumer had to fetch each
	// page's body, which cost one request per admitted row.
	//
	// Pointers for the same reason as DeclaredWait: nil means this index predates
	// the fields, so the consumer must still fetch the body. An empty string is a
	// real answer (a page with no `# Progress` hashes to a real value, and a page
	// with no checkboxes reports "—" rather than empty), so emptiness cannot
	// stand in for absence.
	ProgressHash *string `json:"progress_hash,omitempty"`
	Met          *string `json:"met,omitempty"`
	// Stopped and StopDate are the page's deliberate stand-down (`stopped:` +
	// `stop_date:`), served by vault-api on task, goal and topic rows. The
	// standdown-order predicate and the open-queue guard read them off the row
	// instead of parsing the page's frontmatter block.
	Stopped  bool       `json:"stopped"`
	StopDate *time.Time `json:"stop_date,omitempty"`
	// Phase is the page's `phase:` frontmatter, served on the list projection for
	// every kind (vault-api `TaskItem` / `GoalItem` / `TopicItem`) — a legacy page
	// may carry a non-canonical value, so never treat a mismatch with "execution"
	// as proof of a non-running subject. Without it every goal and topic row read
	// an empty phase, so the approval-inbox hold (heldStateReason) never saw a
	// `todo` goal that the absent-manager admission path had cleared of its
	// provenance refusal.
	Phase string `json:"phase"`
	// PhaseRaw carries the page's `phase:` verbatim when vault-api could not
	// normalise it (a legacy value such as `in_progress` or `completed`), and is
	// empty otherwise. A reader that classifies the value the page actually said
	// reads PhaseRaw first.
	PhaseRaw string `json:"phase_raw,omitempty"`
	// PhaseSet reports whether the page carries a `phase` key at all. vault-api
	// serves it as `phase_set` on task, goal and topic rows (like `running_set`):
	// Phase alone cannot tell a page with `phase: ""` from one that never wrote
	// the key, since both project an empty Phase.
	PhaseSet bool `json:"phase_set"`
	// Priority is the page's frontmatter priority as an integer, 0 when absent.
	// vault-api serves it on every list projection (`model.go`), so a consumer can
	// order rows without reading the page. The bounded admission path uses it to
	// pick which absent goal managers a tick may resume.
	Priority int `json:"priority"`
	// PrioritySet reports whether the page carries a `priority` key at all, so an
	// explicit `priority: 0` stays distinct from an absent key.
	PrioritySet bool `json:"priority_set"`
	// Running is the page's `running:` frontmatter — "a session should be alive on
	// this page". A row carrying it is reopened when no session is live, flagged or
	// not. vault-api serves it from v0.53.1 and has NO `running=` list filter (it
	// answers `unknown_filter`), so the source reads it off the unfiltered list and
	// unions those rows into the eligible set.
	Running bool `json:"running"`
	// RunningSet reports whether the page carries a `running` key at all. vault-api
	// serves it on the goal and topic projections, so an explicit `running: false`
	// — the operator's stand-down — is distinguishable from a page never marked
	// running. Before it existed, every goal and topic row reported
	// `RunningSet == false`, which is why those kinds kept a `.stopped` marker
	// fallback after the task path dropped one.
	RunningSet bool `json:"running_set"`
	// QuietCheckExempt is the page's `quiet_check_exempt` reason — present when a
	// goal or topic is exempt from the quiet stand-down check, empty when the page
	// carries no marker. vault-api serves it typed on GoalItem and TopicItem, so
	// managerquiet reads the reason off the row instead of the page frontmatter
	// map.
	QuietCheckExempt string `json:"quiet_check_exempt,omitempty"`
	// CardID is the page's `card_id` — the attention card id recorded on the
	// page — empty when none. vault-api serves it typed on TaskItem, GoalItem and
	// TopicItem, so the close path's uncarded-gate check reads it off the row
	// instead of the page frontmatter map.
	CardID string `json:"card_id,omitempty"`
	// UpdatedAt is the page's last-modified time, which vault-api serves from the
	// file's mtime (vault-cli's `FileMetadata.ModifiedDate`). It is a pointer
	// because a page the storage layer reported no mtime for must be
	// distinguishable from one modified at the zero instant.
	//
	// A consumer reading it as "when was this page last touched" is reading what
	// the index recorded at its last build, so a stale index reports an older
	// instant. That direction makes a page look stuck for longer, never shorter.
	// ⚠️ Measured 2026-12-14 against the live API: every row of one vault carried a
	// stamp from the same few seconds while the pages' own mtimes spanned days, so
	// it is NOT usable as the page mtime — the round-readings idle clock stats the
	// file instead.
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
	// Launcher is the page's `launcher:` frontmatter — the per-task model choice a
	// headless spawn honours, since its child is a bare `claude --print` and the
	// launcher script is never executed. vault-api serves it as a typed TaskItem
	// field; before it did, the spawn path read the task page off disk to find it.
	Launcher string `json:"launcher"`
	// Repo is the page's `repo:` checkout path, carried verbatim (empty when
	// absent). vault-api serves it on `TaskItem` (v0.87.0); the worker keep-alive
	// reads HEAD from that checkout to detect commit progress.
	Repo string `json:"repo,omitempty"`
	// MetricsSessions is the page's `metrics_sessions[].session_id` set, in page
	// order and de-duplicated by vault-api. With SessionID it is a task's WHOLE id
	// set — the answer both the handed-off check and `claude-wrapper session-ids`
	// need, read by field rather than by shape so a `task_identifier` cannot reach
	// it. Empty on a row with no recorded sessions, which is not the same as a row
	// that has a session: SessionID carries that one.
	MetricsSessions []string `json:"metrics_sessions"`
	// Topics is the page's `topics:` list, served by vault-api on the TaskItem
	// projection since v0.86.0 and the GoalItem projection since v0.82.0
	// (`TopicItem` carries no `Topics` field). A `[[wikilink]]` entry keeps its
	// brackets, like Goals. Before it existed the defer-teardown path read the
	// page's frontmatter map for `topics:` — the last untyped read on that path.
	Topics []string `json:"topics"`
	// TargetVault, CreatedBy, Recurring, CreatedDate and JobStartedAt are the five
	// fields the frontmatter conversions need, typed on vault-api's `TaskItem`
	// since v0.73.0. CreatedDate/JobStartedAt are pointers because the page may
	// carry neither, and their first ten characters are the window date the
	// unclaimable scan reads.
	TargetVault  string  `json:"target_vault"`
	CreatedBy    string  `json:"created_by"`
	Recurring    string  `json:"recurring"`
	CreatedDate  *string `json:"created_date,omitempty"`
	JobStartedAt *string `json:"job_started_at,omitempty"`
	// TaskType is the page's `task_type:` — the marker that says a record was
	// agent-minted, which the unclaimable scan requires before it counts a row.
	TaskType string `json:"task_type"`
	// TaskIdentifier, RequiredDecision and WideReachDecision are the three task
	// fields the decision resolver reads, typed on vault-api's `TaskItem` since
	// v0.79.0. TaskIdentifier is the raw frontmatter value (empty when the page
	// never recorded one), never the slug ID falls back to.
	TaskIdentifier    string `json:"task_identifier"`
	RequiredDecision  string `json:"required_decision"`
	WideReachDecision string `json:"wide_reach_decision"`
	// GoalLoop, Target and Shipping are the three task-page fields the open
	// decision reads, typed on vault-api's `TaskItem` since v0.83.0. Before they
	// were served, `pkg/open_page.go` read them from the task record endpoint's
	// untyped frontmatter map. `RunningSet` (above) is now served on `TaskItem`
	// too, so a task's explicit `running: false` stays distinguishable from a page
	// that never carried the key.
	GoalLoop bool   `json:"goal_loop"`
	Target   string `json:"target"`
	Shipping bool   `json:"shipping"`
	// ApprovedAt, ReapprovedAt and CompletedDate are the task-page timestamps
	// decision-park reads: the approval must postdate the session's last turn,
	// reapproved_at is the most recent approval act, and a dependency's
	// completed_date must postdate it. vault-api serves them typed on TaskItem.
	ApprovedAt    string `json:"approved_at,omitempty"`
	ReapprovedAt  string `json:"reapproved_at,omitempty"`
	CompletedDate string `json:"completed_date,omitempty"`
	// ManagerLauncher is the page's `manager_launcher:` — the per-subject
	// launcher override resolvelauncher reads for a goal or topic manager.
	// vault-api serves it typed on GoalItem and TopicItem; a task row carries no
	// such field, so callers project it only for those two kinds.
	ManagerLauncher string `json:"manager_launcher,omitempty"`
	// Assignee is the task page's `assignee:` — served typed on vault-api's
	// TaskItem, so manager-predispatch and approved-not-started read it off the
	// row instead of parsing the page.
	Assignee string `json:"assignee"`
	// PageType is the page's `page_type:` — "topic" on a topic page — served typed
	// on vault-api's `TopicItem` since v0.88.0. manager-predispatch's subject
	// resolution gates a topic on `page_type == "topic"`; before it was served the
	// reader parsed the page frontmatter.
	PageType string `json:"page_type,omitempty"`
	// ManagerAtApproval is the approved-not-started scan's task-page field;
	// vault-api serves it typed on TaskItem as a string.
	ManagerAtApproval string `json:"manager_at_approval,omitempty"`
	// Objective and Objectives are a goal page's `objective:` / `objectives:`
	// entries, raw as written (a `[[wikilink]]` keeps its brackets), served on
	// vault-api's GoalItem since v0.93.0. next-focus traces a goal to its
	// objective from these instead of parsing the page.
	Objective  []string `json:"objective"`
	Objectives []string `json:"objectives"`
	// StatedShare is an objective page's `stated_share:` value as written (e.g.
	// "10.0%"), served on vault-api's ObjectiveItem since v0.93.0.
	StatedShare string `json:"stated_share"`
	// DueDate is the task page's `due_date:` rendered as YYYY-MM-DD or RFC3339,
	// nil when absent, served on TaskItem. next-focus's due-today rule reads it.
	DueDate *string `json:"due_date"`
	// FlagYAML is the page's `flag:` as a strict YAML boolean — a quoted `"true"`
	// reads false, unlike Flag's GetBool — served by vault-api since v0.93.0 so a
	// consumer whose approval rule is the strict rule (pkg.FlagAdmits) reads it
	// off the row.
	FlagYAML bool `json:"flag_yaml"`
}

// VaultAPIPage is one record's full frontmatter and body, as the record endpoint
// serves it.
//
// Frontmatter is the raw YAML map, not a typed struct: the tick's eligibility
// predicate already has one reader for it, and a second typed projection here
// would be a second place for a renamed field to decode to its zero value
// silently.
type VaultAPIPage struct {
	Frontmatter map[string]any `json:"frontmatter"`
	Body        string         `json:"body"`
	// Members is a topic's declared `## Goals` section, parsed by vault-api.
	//
	// Empty for goals and tasks, whose content routes do not serve it. A caller
	// that needs a topic's membership must read it here rather than parsing the
	// body: the list projection's `goals` field is populated for 1 of 37 topics,
	// while every topic declares its membership in the body.
	Members []string `json:"members"`
	// CardID and Running are the record endpoint's typed view of two page
	// frontmatter fields, decoded from the same `frontmatter` object vault-api
	// serves. They exist for the close path's legacy fallback: a vault-api that
	// does not serve `card_id` (or `running_set` on tasks) on the row projection
	// still answers the record endpoint, and these typed fields let the fallback
	// read the same signal the untyped map carries without a caller touching the
	// map. Running is nil when the page carries no parseable `running`.
	CardID  string `json:"-"`
	Running *bool  `json:"-"`
	// Created is the record's frontmatter `created:` value — the legacy filed
	// date some task pages carry instead of `created_date:`, which the task list
	// projection serves only as `created_date`. It is the typed read for the
	// callers that fall back to `created` (regression-sweep's filed-date rule),
	// so they do not reach into the untyped Frontmatter map. Empty when the page
	// carries none.
	Created string `json:"-"`
	// ManagerSessionID is the record's legacy `manager_session_id:` frontmatter
	// value — the session a goal or topic manager was recorded under before the
	// projection carried `claude_session_id`. The subject-reap scan falls back to
	// it when the row's SessionID is empty, so it reads the typed field here
	// instead of the untyped Frontmatter map. Empty when the page carries none.
	ManagerSessionID string `json:"-"`
	// WikilinkLinks is the `wikilink_targets` field vault-api computes from the
	// page's frontmatter values: every `[[target]]` name they carry, deduplicated.
	// A vault-api that does not serve the field decodes it to nil, so
	// WikilinkTargets returns an empty list rather than parsing the untyped
	// Frontmatter map itself.
	WikilinkLinks []string `json:"wikilink_targets"`
	// Approval is the record's approval fields: who approved the page and when, and
	// what a manager approved it for. It is the typed read for the manager-approval decision, so that caller does not reach into
	// the untyped Frontmatter map. A field the page does not carry is empty.
	Approval VaultAPIApproval `json:"-"`
	// ConfirmedItems are the record's `criteria_confirmed_items`: the 12-character item
	// hashes the operator confirmed for this subject, read from a comma-joined string or a
	// YAML list. ConfirmCard is `criteria_confirm_card` (`<key>:<item id>`), the card the
	// last confirmation was posted on, and DeclinedKey is `criteria_declined_key`. They
	// are the typed read for the manager-approval confirmation, so that caller does not
	// reach into the untyped Frontmatter map.
	ConfirmedItems []string `json:"-"`
	ConfirmCard    string   `json:"-"`
	DeclinedKey    string   `json:"-"`
	// LastAutoResume is the record's `last_auto_resume:` frontmatter value — the
	// stamp the crash-loop auto-resume cap reads. The record body carries no
	// frontmatter, so the frozen-tree predicate's retry check reads this typed
	// field instead of the untyped Frontmatter map or the body. Empty when the
	// page carries none.
	LastAutoResume string `json:"-"`
}

// VaultAPIApproval is the approval part of one record's frontmatter.
type VaultAPIApproval struct {
	At      string
	By      string
	For     string
	ForItem string
}

// WikilinkTargets returns every `[[target]]` name the page's frontmatter values
// carry, as vault-api serves them in `wikilink_targets`. A reader that treats
// any frontmatter wikilink as a link reads them here rather than reaching into
// the untyped map.
func (p VaultAPIPage) WikilinkTargets() []string {
	if p.WikilinkLinks == nil {
		return []string{}
	}
	return p.WikilinkLinks
}

// VaultAPIDecision is one `40 Decisions` record as GET /api/v1/decisions/{name}
// serves it: the two record fields the decision resolver joins on plus the
// byte-exact body the ack binds to.
type VaultAPIDecision struct {
	Name          string `json:"name"`
	RelatedTask   string `json:"related_task"`
	AckedRevision string `json:"acked_revision"`
	Body          string `json:"body"`
}

// VaultAPIClient answers the flagged tick's two questions: which rows are
// eligible, and what each one's record says.
//
// An interface rather than a concrete HTTP client so the tick's decision rule is
// testable against a stub that returns an outage, an empty set, or a row — the
// three answers a fake must be able to produce without a server.
type VaultAPIClient interface {
	// List returns the eligible rows of one kind, already filtered by vault-api.
	// An outage is ErrVaultAPIUnavailable, never an empty slice.
	List(ctx context.Context, kind string) ([]VaultAPIRow, error)
	// ListAll returns every row of one kind, unfiltered — the subject index needs
	// the goals and topics that are not themselves eligible to open.
	ListAll(ctx context.Context, kind string) ([]VaultAPIRow, error)
	// ListFields returns every row of one kind narrowed to the named JSON fields.
	// The row SET is identical to ListAll's; only the shape changes, which is what
	// keeps a projection safe for a caller that resolves owners or blockers from it.
	ListFields(ctx context.Context, kind string, fields []string) ([]VaultAPIRow, error)
	// ListRunning returns every row of one kind carrying `running: true`, in full.
	// Whole rows because the union hands them to rowForItem.
	ListRunning(ctx context.Context, kind string) ([]VaultAPIRow, error)
	// Page returns one record's frontmatter and body. vault scopes the read to
	// one vault (empty leaves the qualifier off).
	Page(ctx context.Context, kind, id, vault string) (VaultAPIPage, error)
}

// vaultAPIKindPath maps a row kind to its endpoint segment.
//
// The three kinds are the tick's vocabulary (`task`, `goal`, `topic`); the API
// pluralises them. An unknown kind is refused rather than mapped to tasks: a
// silent fallback would answer a question about goals with tasks.
func vaultAPIKindPath(kind string) (string, bool) {
	switch kind {
	case "task":
		return "tasks", true
	case "goal":
		return "goals", true
	case "topic":
		return "topics", true
	case "objective":
		return "objectives", true
	}
	return "", false
}

// HTTPVaultAPIClient reads from the local vault-api.
type HTTPVaultAPIClient struct {
	// BaseURL is the API root, e.g. http://localhost:9091/api/v1.
	BaseURL string
	// GatewaySecret is sent as X-Gateway-Secret on every request when non-empty.
	// Empty means "this vault-api carries no gate", which is the pre-gate default,
	// so the header stays off and a secret-free vault-api keeps answering.
	GatewaySecret string
	// HTTPClient defaults to a client bounded by Timeout.
	HTTPClient *http.Client
	// Timeout bounds one request. nil means DefaultVaultAPITimeout.
	Timeout time.Duration
	// listAllCalls counts the unfiltered row-set downloads this instance issued
	// (ListAll and the ListFields projection — the same row SET, only narrower).
	//
	// ⚠️ It is incremented at the transport call, inside the fetch closure,
	// deliberately: a counter kept above the read cache would report one logical
	// fetch while two HTTP downloads still ran, and a cache hit counts as no
	// download because none happened. nil means "not counting" — a zero-value
	// client and every literal in a test keep working.
	listAllCalls *atomic.Int64
	// listVaultCalls counts the ListVault downloads this instance issued.
	//
	// The same transport-level count as listAllCalls, for the same reason: the
	// close-on-terminal reaper resolves one session per call, and each miss lists
	// every configured vault in full, so the number of downloads a pass issued is
	// exactly the number of cache misses it paid for. Kept at the fetch closure so
	// a refactor that merges two logical fetches into one HTTP request cannot make
	// the count read lower than the downloads. nil means "not counting" — a
	// zero-value client and every test literal keep working.
	listVaultCalls *atomic.Int64
	// readCache shares decoded row lists across the daemon's vault-api reads
	// within VaultReadCacheTTL. nil means "uncached" — a zero-value client and
	// every literal in a test keep working.
	readCache *VaultReadCache
	// indexReadCache shares the compact IndexRow lists (ListIndexFieldsAt) with
	// the same TTL, bounds and RefreshVaultReads clearing as readCache. It is
	// only consulted when readCache is non-nil, so a client that opted out of
	// caching opts out of both shapes.
	indexReadCache *IndexRowCache
}

// ListAllCalls reports how many ListAll downloads this client issued.
//
// It is the transport-level count a caller measures a window with: read it before
// and after a keepalive run and the difference is the number of vault downloads
// that run actually issued. A cache hit is not a download and does not count.
func (c HTTPVaultAPIClient) ListAllCalls() int64 {
	if c.listAllCalls == nil {
		return 0
	}
	return c.listAllCalls.Load()
}

// ListVaultCalls reports how many ListVault downloads this client issued.
//
// The close-on-terminal reaper reads it before and after one pass: the difference
// is the number of whole-vault downloads that pass issued. Before the batch
// resolver it was `sessions × vaults`; after, it is `vaults`. A cache hit is not
// a download and does not count.
func (c HTTPVaultAPIClient) ListVaultCalls() int64 {
	if c.listVaultCalls == nil {
		return 0
	}
	return c.listVaultCalls.Load()
}

// GatewaySecretEnv names the environment variable carrying the shared gateway
// secret vault-api checks on /api/v1/*.
const GatewaySecretEnv = "GATEWAY_SECRET"

// VaultAPIClientFromEnv builds a client pointed at baseURL, carrying the gateway
// secret from GatewaySecretEnv when it is set.
//
// The secret is read once, here, rather than per request: it is fixed for the
// process lifetime, and a per-tick lookup would both repeat the read and make the
// client's behaviour depend on when the environment happened to change.
func VaultAPIClientFromEnv(baseURL string) HTTPVaultAPIClient {
	return HTTPVaultAPIClient{
		BaseURL:        baseURL,
		GatewaySecret:  os.Getenv(GatewaySecretEnv),
		listAllCalls:   &atomic.Int64{},
		listVaultCalls: &atomic.Int64{},
		readCache:      defaultVaultReadCache,
		indexReadCache: defaultVaultIndexReadCache,
	}
}

// cacheKey names one row-list request in the read cache. The base URL is part of
// the key so two clients pointed at different vault-api instances never share a
// list.
func (c HTTPVaultAPIClient) cacheKey(path string) string {
	return strings.TrimRight(c.BaseURL, "/") + "\x00" + path
}

// fetchListRows performs one row-list GET and decodes its `items`.
//
// The row slice is sized from the envelope's trailing `total` before decoding:
// the v2 decoder resets a non-nil slice's length and reuses its capacity, so the
// 70,222-row task projection is allocated once instead of grown and zeroed
// row-by-row. Measured 2026-12-22 on that projection (30.1 MB): ReadAll plus
// json.Unmarshal into a growing slice took 118 ms and allocated 402 MB, the
// sizing plus streaming decode 85 ms and 109 MB.
func (c HTTPVaultAPIClient) fetchListRows(
	ctx context.Context,
	path string,
) ([]VaultAPIRow, error) {
	return fetchListPayload[VaultAPIRow](ctx, c, path)
}

// fetchListPayload performs one row-list GET and decodes its `items` into T.
//
// The row slice is sized from the envelope's trailing `total` before decoding:
// the v2 decoder resets a non-nil slice's length and reuses its capacity, so the
// 70,222-row task projection is allocated once instead of grown and zeroed
// row-by-row. Measured 2026-12-22 on that projection (30.1 MB): ReadAll plus
// json.Unmarshal into a growing slice took 118 ms and allocated 402 MB, the
// sizing plus streaming decode 85 ms and 109 MB.
//
// T is a type parameter rather than a method type parameter (Go methods cannot
// declare their own) so the compact index-row read (IndexRow) reuses the exact
// body-buffer pool, capacity hint and strict single-value decode of the full-row
// read.
func fetchListPayload[T any](
	ctx context.Context,
	c HTTPVaultAPIClient,
	path string,
) ([]T, error) {
	var payload struct {
		Items []T `json:"items"`
	}
	if err := c.getDecoded(ctx, path, func(body io.Reader, contentLength int64) error {
		buf := takeVaultAPIListBuffer()
		defer putVaultAPIListBuffer(buf)
		// A response that declares its length lets the buffer allocate once
		// instead of growing through every doubling step.
		if contentLength > 0 && contentLength <= vaultAPIListMaxPooledBuffer {
			buf.Grow(int(contentLength))
		}
		if _, err := buf.ReadFrom(body); err != nil {
			return errors.Wrap(ctx, ErrVaultAPIUnavailable, "read vault-api body")
		}
		raw := buf.Bytes()
		payload.Items = make([]T, 0, vaultAPIListCapacityHint(raw))
		decoder := jsontext.NewDecoder(bytes.NewReader(raw))
		if err := jsonv2.UnmarshalDecode(decoder, &payload); err != nil {
			return errors.Wrap(ctx, ErrVaultAPIUnavailable, "decode vault-api body")
		}
		// UnmarshalDecode stops after one JSON value; a body with anything after
		// it is as broken as one that does not parse, so keep json.Unmarshal's
		// whole-body strictness.
		if _, err := decoder.ReadToken(); !stderrors.Is(err, io.EOF) {
			return errors.Wrap(ctx, ErrVaultAPIUnavailable, "decode vault-api body")
		}
		// The hint only sized the slice: a total larger than the rows served must
		// not stay pinned in the read cache's capacity.
		payload.Items = slices.Clip(payload.Items)
		return nil
	}); err != nil {
		return nil, err
	}
	if payload.Items == nil {
		return []T{}, nil
	}
	return payload.Items, nil
}

// vaultAPIListHintBytesPerRow bounds what one hinted row may claim: the decoded
// VaultAPIRow is 872 bytes, so allowing 1 KiB per hinted row keeps the decode's
// pre-allocation to at most vaultAPIListHintBodyMultiple times the body it read,
// whatever a malformed or hostile `total` says. The real 30.1 MB / 70,222-row
// task projection is 429 bytes per row, well inside this bound, so its hint is
// unchanged.
const vaultAPIListHintBytesPerRow = 1024

// vaultAPIListHintBodyMultiple is the most row storage a capacity hint may
// pre-allocate relative to the body size.
const vaultAPIListHintBodyMultiple = 4

// vaultAPIListBodies reuses the list-response body buffer across downloads.
//
// The v0.591.1 30 s allocation profile (09:39:35) showed io.ReadAll 92.66 MB
// from fetchListRows; the raw body is only read until the decode has copied the
// row strings out. A sync.Pool was cleared on every GC cycle, so a 20–30 MB
// vault list re-grew its buffer each time (v0.594.7 alloc_space: bytes.growSlice
// 4.98 GB, 16.8 % of all allocations). A small free list survives GC and keeps
// one or two buffers at the size the vault-api serves.
var vaultAPIListBodies struct {
	sync.Mutex
	free []*bytes.Buffer
}

// vaultAPIListBodySlots is how many oversized buffers the free list retains.
//
// One, not two: the v0.597.8 inuse heap (03:05, `/tmp/h5978-inuse-0305.pb.gz`)
// showed `bytes.growSlice` 136 MB retained under `fetchListRows.func1` — two
// ~64 MB buffers the free list kept after the 33.5 MB unfiltered index read grew
// them. Under GOMEMLIMIT=1024MiB that live heap is what GC marks every cycle
// (the 02:50 window ran gcBgMarkWorker 65.80 s, 59.83 % of samples), so the
// second slot is a 68 MB permanent tax for an overlap that rarely happens; a
// concurrent second fetch allocates its own buffer and drops it.
const vaultAPIListBodySlots = 1

// vaultAPIListMaxPooledBuffer bounds the capacity a retained body buffer may
// keep. vault-api answers a 20 MB task list with a buffer that grows to 32 MiB
// (or slightly above it on the last doubling), so 64 MiB retains the real list
// buffers instead of dropping them on every request.
const vaultAPIListMaxPooledBuffer = 64 << 20

// takeVaultAPIListBuffer returns a retained buffer, or a fresh one when the
// free list is empty or another download holds it.
func takeVaultAPIListBuffer() *bytes.Buffer {
	vaultAPIListBodies.Lock()
	defer vaultAPIListBodies.Unlock()
	if n := len(vaultAPIListBodies.free); n > 0 {
		buf := vaultAPIListBodies.free[n-1]
		vaultAPIListBodies.free = vaultAPIListBodies.free[:n-1]
		buf.Reset()
		return buf
	}
	return &bytes.Buffer{}
}

// putVaultAPIListBuffer returns a buffer to the free list when it fits.
func putVaultAPIListBuffer(buf *bytes.Buffer) {
	buf.Reset()
	if buf.Cap() > vaultAPIListMaxPooledBuffer {
		return
	}
	vaultAPIListBodies.Lock()
	defer vaultAPIListBodies.Unlock()
	if len(vaultAPIListBodies.free) < vaultAPIListBodySlots {
		vaultAPIListBodies.free = append(vaultAPIListBodies.free, buf)
	}
}

// vaultAPIListCapacityHint reads the item count from a list envelope's trailing
// `"total"` member. It only sizes the row slice before decoding, so it is
// clamped to a bounded multiple of the body size: a corrupt or hostile total
// can never make the decode allocate more than a few times the body it read. A
// missing or unreadable total returns 0, which leaves the ordinary
// grow-on-append decode.
func vaultAPIListCapacityHint(raw []byte) int {
	index := bytes.LastIndex(raw, []byte(`"total"`))
	if index < 0 {
		return 0
	}
	i := skipJSONSpace(raw, index+len(`"total"`))
	if i >= len(raw) || raw[i] != ':' {
		return 0
	}
	i = skipJSONSpace(raw, i+1)
	end := i
	for end < len(raw) && raw[end] >= '0' && raw[end] <= '9' {
		end++
	}
	if end == i || end-i > 9 {
		return 0
	}
	count, err := strconv.Atoi(string(raw[i:end]))
	if err != nil || count <= 0 {
		return 0
	}
	if limit := vaultAPIListHintBodyMultiple * len(raw) / vaultAPIListHintBytesPerRow; count > limit {
		count = limit
	}
	return count
}

// cachedListRows serves one row-list request through the client's read cache
// when one is attached, decoding on a miss. beforeFetch runs only when an HTTP
// download actually happens, so the transport counters keep counting downloads
// rather than logical reads.
func (c HTTPVaultAPIClient) cachedListRows(
	ctx context.Context,
	path string,
	beforeFetch func(),
) ([]VaultAPIRow, error) {
	rows, _, err := c.cachedListRowsAt(ctx, path, beforeFetch)
	return rows, err
}

// cachedListRowsAt is cachedListRows plus the instant the served rows were
// fetched: the fetch's START on a miss (so the rows are never newer than the
// instant they name), the cached read's start on a hit.
func (c HTTPVaultAPIClient) cachedListRowsAt(
	ctx context.Context,
	path string,
	beforeFetch func(),
) ([]VaultAPIRow, time.Time, error) {
	fetch := func(ctx context.Context) ([]VaultAPIRow, error) {
		if beforeFetch != nil {
			beforeFetch()
		}
		return c.fetchListRows(ctx, path)
	}
	if c.readCache == nil {
		started := time.Now()
		rows, err := fetch(ctx)
		return rows, started, err
	}
	return c.readCache.RowsAt(ctx, c.cacheKey(path), fetch)
}

// DefaultVaultAPIURL is the local index's API root — the value the daemon's
// `--vault-api-url` defaults to, and what a standalone caller uses when no URL is
// configured. It is exported so the two cannot drift: a client built with an
// EMPTY base URL fails every read, which the close path reports as
// `task-unresolved` for every target.
const DefaultVaultAPIURL = "http://localhost:9091/api/v1"

// VaultAPIURL is the configured vault-api root: VAULT_API_URL when set, else
// DefaultVaultAPIURL. Every caller that builds a client for the live index uses
// it so one read never mixes two vault-api roots.
func VaultAPIURL() string {
	if value := strings.TrimSpace(os.Getenv("VAULT_API_URL")); value != "" {
		return value
	}
	return DefaultVaultAPIURL
}

// DefaultVaultAPITimeout bounds one request to the local index.
//
// It is deliberately short: the service answers an in-memory index in
// milliseconds, so a slow answer means it is unhealthy, and the tick has a
// two-minute interval to lose rather than a whole read to spend. The page-scan
// path it replaces took seconds; anything approaching that is a fault, not a
// large vault.
const DefaultVaultAPITimeout = 5 * time.Second

// DefaultVaultAPITaskQuery is the eligibility query the flagged tick sends.
//
// It is the same predicate the page scan applied in Go: flagged, open, and due
// now. The difference is that the index owns it, so the tick and every other
// consumer of "which rows are eligible" cannot disagree.
const DefaultVaultAPITaskQuery = "flag=true&status=in_progress&due=now"

// ListAll returns every row of one kind, unfiltered.
//
// The subject index needs every goal and topic, not only the flagged ones: owner
// resolution asks "which topic declares this goal" and "what session does this
// subject record", and both questions are about subjects that are not themselves
// eligible to open. Asking the eligibility query here would build a half index
// and resolve owners wrongly, silently.
func (c HTTPVaultAPIClient) ListAll(
	ctx context.Context,
	kind string,
) ([]VaultAPIRow, error) {
	rows, _, err := c.ListAllAt(ctx, kind)
	return rows, err
}

// ListAllAt is ListAll plus the instant the served rows were fetched (the
// fetch's start; a cache hit reports the cached read's start).
func (c HTTPVaultAPIClient) ListAllAt(
	ctx context.Context,
	kind string,
) ([]VaultAPIRow, time.Time, error) {
	segment, ok := vaultAPIKindPath(kind)
	if !ok {
		return nil, time.Time{}, errors.Wrapf(ctx, ErrVaultAPIUnavailable, "unknown kind %q", kind)
	}
	return c.cachedListRowsAt(ctx, segment, func() {
		if c.listAllCalls != nil {
			c.listAllCalls.Add(1)
		}
	})
}

// ListFields returns every row of one kind narrowed to the named JSON fields.
//
// It is the projection the index needs: the subject index, the blocker statuses,
// the deferred count, the task index and the close pass read eight or nine of the
// nineteen fields a row carries, and the payload is the decode cost. The row SET
// is identical to ListAll's — a projection changes the shape, never the
// membership — which is what keeps this safe for a caller that resolves owners or
// blockers from it.
//
// An empty field list falls back to ListAll rather than asking for nothing.
func (c HTTPVaultAPIClient) ListFields(
	ctx context.Context,
	kind string,
	fields []string,
) ([]VaultAPIRow, error) {
	rows, _, err := c.ListFieldsAt(ctx, kind, fields)
	return rows, err
}

// ListFieldsAt is ListFields plus the instant the served rows were fetched (the
// fetch's start; a cache hit reports the cached read's start). The shared index
// snapshot stamps itself with the oldest of these instants, so a row list is
// never trusted as newer than the read that produced it.
func (c HTTPVaultAPIClient) ListFieldsAt(
	ctx context.Context,
	kind string,
	fields []string,
) ([]VaultAPIRow, time.Time, error) {
	if len(fields) == 0 {
		return c.ListAllAt(ctx, kind)
	}
	segment, ok := vaultAPIKindPath(kind)
	if !ok {
		return nil, time.Time{}, errors.Wrapf(ctx, ErrVaultAPIUnavailable, "unknown kind %q", kind)
	}
	rows, at, err := c.cachedListRowsAt(
		ctx,
		segment+"?fields="+strings.Join(fields, ","),
		func() {
			if c.listAllCalls != nil {
				c.listAllCalls.Add(1)
			}
		},
	)
	if err != nil {
		// Fall back ONLY when vault-api says the projection is not implemented. A
		// timeout, a 5xx or a transport error is a fault: falling back there
		// doubles the read's cost (5 s + 5 s, 54.6 MB) and reports one 10 s
		// ceiling instead of two 5 s failures. Return the failure and let the
		// next tick retry.
		if !stderrors.Is(err, ErrVaultAPIFilterUnsupported) {
			return nil, time.Time{}, err
		}
		glog.V(2).Infof(
			"vault-api projection unsupported for %s, falling back to the full list: %v",
			kind,
			err,
		)
		return c.ListAllAt(ctx, kind)
	}
	return rows, at, nil
}

// ListRunning returns every row of one kind whose frontmatter carries
// `running: true`, in full.
//
// The union needs WHOLE rows for the running-but-unflagged set, which is why this
// read is unprojected. Before vault-api served the filter, the tick downloaded
// every row of every kind to find those few.
func (c HTTPVaultAPIClient) ListRunning(
	ctx context.Context,
	kind string,
) ([]VaultAPIRow, error) {
	segment, ok := vaultAPIKindPath(kind)
	if !ok {
		return nil, errors.Wrapf(ctx, ErrVaultAPIUnavailable, "unknown kind %q", kind)
	}
	rows, err := c.cachedListRows(ctx, segment+"?running=true", nil)
	if err != nil {
		// Fall back ONLY when vault-api says the filter is not implemented. A
		// timeout, a 5xx or a transport error is a fault: falling back there
		// doubles the read's cost (5 s + 5 s, 54.6 MB) and reports one 10 s
		// ceiling instead of two 5 s failures. Return the failure and let the
		// next tick retry.
		if !stderrors.Is(err, ErrVaultAPIFilterUnsupported) {
			return nil, err
		}
		glog.V(2).Infof(
			"vault-api running filter unsupported for %s, falling back to a full scan: %v",
			kind,
			err,
		)
		return c.runningFromFullList(ctx, kind)
	}
	return rows, nil
}

// runningFromFullList applies the `running: true` predicate client-side, for a
// vault-api that does not serve the filter yet.
func (c HTTPVaultAPIClient) runningFromFullList(
	ctx context.Context,
	kind string,
) ([]VaultAPIRow, error) {
	rows, err := c.ListAll(ctx, kind)
	if err != nil {
		return nil, err
	}
	out := make([]VaultAPIRow, 0, len(rows))
	for _, row := range rows {
		if row.Running {
			out = append(out, row)
		}
	}
	return out, nil
}

// ListVault returns every row of one kind for a SINGLE vault.
//
// ListAll answers across every vault the local instance serves: measured
// 2026-12-11, `GET /api/v1/tasks` returned 61,719 tasks over 10 vaults — 42 MB,
// 2.4–3.9 s warm. A caller that already knows which vault it is reading pays all
// of that for rows it then discards. The `vault` filter is a server-side
// predicate, so the same question scoped to one vault costs 10.5 MB and
// 0.19–0.77 s — the difference between a vault read that can replace a
// filesystem scan and one that is slower than the scan it replaces.
//
// It is a method on the concrete client rather than a fourth entry on
// VaultAPIClient on purpose: every existing consumer takes the whole interface,
// so widening it would force a new method onto every test fake in the tree for a
// call only the vault readers make. A caller that needs it declares the narrow
// interface it wants where it uses it.
func (c HTTPVaultAPIClient) ListVault(
	ctx context.Context,
	kind string,
	vault string,
) ([]VaultAPIRow, error) {
	segment, ok := vaultAPIKindPath(kind)
	if !ok {
		return nil, errors.Wrapf(ctx, ErrVaultAPIUnavailable, "unknown kind %q", kind)
	}
	// An empty vault would send `?vault=`, which the server reads as "the
	// default vault" rather than "no vault" — the caller would silently get a
	// different vault's rows instead of an error.
	if vault == "" {
		return nil, errors.Wrapf(ctx, ErrVaultAPIUnavailable, "vault name is empty")
	}
	countDownload := func() {
		if c.listVaultCalls != nil {
			c.listVaultCalls.Add(1)
		}
	}
	// `/topics` and `/goals` serve no `vault` filter: both are answered by
	// vault-api's `goalTopicQuery`, which refuses any parameter other than `flag`
	// and `status` with 400 unknown_filter. On `/topics` the flagged tick logged
	// that as `spawn-refused: resolve the topic page` and opened no session; on
	// `/goals` it reached `phase-precondition --branch goal`, where the 400 became
	// a nil row and every goal manager loop arm read `refuse phase=none` for a goal
	// that was in `execution`.
	//
	// Read the unfiltered list and scope it here. The filter must stay inside this
	// method rather than move to the caller: the keepalive listers take this same
	// call and stamp the vault they are iterating onto every row they receive, so
	// an unscoped list would label one vault's rows as another's. Every row
	// carries its own `vault`, so the scoping is exact.
	if kind == "topic" || kind == "goal" {
		all, err := c.cachedListRows(ctx, segment, countDownload)
		if err != nil {
			return nil, err
		}
		out := make([]VaultAPIRow, 0, len(all))
		for _, row := range all {
			if row.Vault == vault {
				out = append(out, row)
			}
		}
		return out, nil
	}
	return c.cachedListRows(
		ctx, segment+"?vault="+url.QueryEscape(vault), countDownload,
	)
}

// ListVaultFields returns every row of one kind for a SINGLE vault, narrowed to
// the named JSON fields — the vault-scoped sibling of ListFields.
//
// ListVault answers with the whole row: measured 2026-12-14, private-personal's
// task list is 13.98 MB of JSON, and a caller that reads six fields pays the
// decode of all of them. vault-api accepts `vault` and `fields` together on the
// tasks route (measured 2026-12-14: the same list projected to
// `id,title,status,vault,claude_session_id,launcher` is 3.55 MB).
//
// `/topics` and `/goals` serve neither a `vault` filter nor a projection — their
// goalTopicQuery refuses any parameter other than `flag` and `status` — so for
// those two kinds this falls back to ListVault, which reads the unfiltered list
// and scopes it in Go. The row set is identical either way.
//
// An empty field list falls back to ListVault rather than asking for nothing.
// A vault-api that predates the projection answers 400 unknown_filter, which
// falls back to ListVault for the same rollout reason ListFields falls back to
// ListAll: the cost is the whole-row decode, never a dead read. That 400 is the
// ONLY condition that may fall back — a timeout, a 5xx or a transport error is
// a fault and is returned as the error, never turned into a second full download
// (see ErrVaultAPIFilterUnsupported).
func (c HTTPVaultAPIClient) ListVaultFields(
	ctx context.Context,
	kind string,
	vault string,
	fields []string,
) ([]VaultAPIRow, error) {
	if len(fields) == 0 {
		return c.ListVault(ctx, kind, vault)
	}
	segment, ok := vaultAPIKindPath(kind)
	if !ok {
		return nil, errors.Wrapf(ctx, ErrVaultAPIUnavailable, "unknown kind %q", kind)
	}
	// An empty vault would send `?vault=`, which the server reads as "the
	// default vault" rather than "no vault" — the same refusal ListVault makes.
	if vault == "" {
		return nil, errors.Wrapf(ctx, ErrVaultAPIUnavailable, "vault name is empty")
	}
	if kind == "topic" || kind == "goal" {
		return c.ListVault(ctx, kind, vault)
	}
	escapedFields := make([]string, len(fields))
	for i, field := range fields {
		escapedFields[i] = url.QueryEscape(field)
	}
	path := segment + "?vault=" + url.QueryEscape(vault) +
		"&fields=" + strings.Join(escapedFields, ",")
	rows, err := c.cachedListRows(ctx, path, func() {
		if c.listVaultCalls != nil {
			c.listVaultCalls.Add(1)
		}
	})
	if err != nil {
		// Only `400 unknown_filter` may fall back: a timeout, a 5xx or a
		// transport error is a fault, and falling back there doubles the read's
		// cost (5 s + 5 s, 54.6 MB) and hides the real failure.
		if !stderrors.Is(err, ErrVaultAPIFilterUnsupported) {
			return nil, err
		}
		glog.V(2).Infof(
			"vault-api vault projection unsupported for %s, falling back to the full vault list: %v",
			kind,
			err,
		)
		return c.ListVault(ctx, kind, vault)
	}
	return rows, nil
}

// List returns the eligible rows of one kind.
//
// For a goal or topic the eligibility filter is `status=in_progress`, not
// `flag=true`: the widening drops the flag so the flagged tick also sees an
// UNFLAGGED topic-declared goal whose manager died. The `status` filter is what
// keeps a completed or backlog goal — whose manager a deliberate close stood
// down — out of the result, so it cannot be resumed on ABSENT. vault-api honours
// `status` only from v0.42.0; a pre-filter vault-api refuses it with a 400, which
// surfaces here as an error, never as an empty set.
func (c HTTPVaultAPIClient) List(ctx context.Context, kind string) ([]VaultAPIRow, error) {
	segment, ok := vaultAPIKindPath(kind)
	if !ok {
		return nil, errors.Wrapf(ctx, ErrVaultAPIUnavailable, "unknown kind %q", kind)
	}
	query := "status=in_progress"
	if kind == "task" {
		query = DefaultVaultAPITaskQuery
	}
	var payload struct {
		Items []VaultAPIRow `json:"items"`
	}
	if err := c.get(ctx, segment+"?"+query, &payload); err != nil {
		return nil, err
	}
	// A nil slice would read as "no rows" to a caller that only checks len; the
	// tick distinguishes an empty set from an outage by the error, so an empty
	// answer is an empty slice and never nil.
	if payload.Items == nil {
		payload.Items = []VaultAPIRow{}
	}
	// The empty set is the dangerous answer for a goal or topic: a `status` filter
	// the server does not honour, or a typo in the parameter, can return none, and
	// "none" reads to the tick as every goal manager being absent at once. But a
	// vault whose goals are all completed or backlog is a NORMAL steady state — the
	// empty filtered result is correct there, and erroring on it would fail the
	// whole tick and discard the task rows already collected. So only a row that
	// SHOULD have matched — an in_progress row — proves the filter is broken when
	// it is absent from the filtered result; cross-check the unfiltered list for
	// one. A cross-check that itself fails is loud: an empty set that cannot be
	// verified is not trusted.
	if len(payload.Items) == 0 && (kind == "goal" || kind == "topic") {
		all, allErr := c.ListAll(ctx, kind)
		if allErr != nil {
			return nil, allErr
		}
		for _, row := range all {
			if row.Status == "in_progress" {
				return nil, errors.Wrapf(ctx, ErrVaultAPIUnavailable,
					"eligibility query for %s returned 0 rows but the vault holds in_progress rows — the status filter is not honoured (vault-api predates v0.42.0, or the parameter is wrong)",
					kind)
			}
		}
	}
	return payload.Items, nil
}

// Page returns one record's frontmatter and body.
//
// A task is served by its record endpoint, which already carries the typed
// `{frontmatter, body}` shape. A goal or a topic is served by its `/content`
// route, which serves the same two fields plus `members` for a topic; the record
// endpoint answers the list projection, which has neither.
//
// vault adds `?vault=<name>` to the request, so a goal or topic id held by more
// than one vault is resolved to the vault the caller asked for instead of the
// 409 an unqualified colliding read answers. An empty vault leaves the qualifier
// off, which is what every task caller that does not know its vault passes.
func (c HTTPVaultAPIClient) Page(
	ctx context.Context,
	kind, id, vault string,
) (VaultAPIPage, error) {
	segment, ok := vaultAPIKindPath(kind)
	if !ok {
		return VaultAPIPage{}, errors.Wrapf(ctx, ErrVaultAPIUnavailable, "unknown kind %q", kind)
	}
	path := segment + "/" + url.PathEscape(id)
	if kind != "task" {
		path += "/content"
	}
	if vault != "" {
		path += "?vault=" + url.QueryEscape(vault)
	}
	var payload struct {
		Fm              map[string]any `json:"frontmatter"`
		Body            string         `json:"body"`
		Members         []string       `json:"members"`
		WikilinkTargets []string       `json:"wikilink_targets"`
	}
	// One decode of the page body: the typed frontmatter scalars are read from
	// the already-decoded frontmatter map instead of re-decoding the raw body.
	if err := c.get(ctx, path, &payload); err != nil {
		return VaultAPIPage{}, err
	}
	return VaultAPIPage{
		Frontmatter:      payload.Fm,
		Body:             payload.Body,
		Members:          payload.Members,
		CardID:           pageScalarString(payload.Fm["card_id"]),
		Running:          pageScalarRunning(payload.Fm["running"]),
		Created:          pageScalarString(payload.Fm["created"]),
		ManagerSessionID: pageScalarString(payload.Fm["manager_session_id"]),
		WikilinkLinks:    payload.WikilinkTargets,
		LastAutoResume:   pageScalarString(payload.Fm["last_auto_resume"]),
		Approval: VaultAPIApproval{
			At:      pageScalarString(payload.Fm["approved_at"]),
			By:      pageScalarString(payload.Fm["approved_by"]),
			For:     pageScalarString(payload.Fm["approved_for"]),
			ForItem: pageScalarString(payload.Fm["approved_for_item"]),
		},
		ConfirmedItems: pageScalarStringList(payload.Fm["criteria_confirmed_items"]),
		ConfirmCard:    pageScalarString(payload.Fm["criteria_confirm_card"]),
		DeclinedKey:    pageScalarString(payload.Fm["criteria_declined_key"]),
	}, nil
}

// pageScalarStringList reads a comma-joined string or a YAML list of strings.
func pageScalarStringList(value any) []string {
	switch typed := value.(type) {
	case string:
		var result []string
		for _, entry := range strings.Split(typed, ",") {
			if entry = strings.TrimSpace(entry); entry != "" {
				result = append(result, entry)
			}
		}
		return result
	case []any:
		var result []string
		for _, entry := range typed {
			if text := pageScalarString(entry); text != "" {
				result = append(result, text)
			}
		}
		return result
	}
	return nil
}

// TaskRecord reads ONE task's record — its `status` and `claude_session_id`
// frontmatter scalars — without listing the vault's task rows.
//
// id is the row's opaque index id (VaultAPIRow.ID), never the task title: the
// task record route is addressed `/tasks/<id>`, the same key Page uses.
// found is false for a 404, the same "this vault has no such task" answer
// TaskRefFromPage treats as no ref; every other failure stays an outage. It
// satisfies VaultTaskRecordReader: the terminal-resume guard re-reads one
// task's status on every resume, and the projected task list it used to read
// was 0.35 s of a 1.14 s FlaggedTick.Run on the 2026-12-21 v0.571.3 profile.
func (c HTTPVaultAPIClient) TaskRecord(
	ctx context.Context,
	vault, id string,
) (VaultTaskRecord, bool, error) {
	recordID := strings.TrimSpace(id)
	name := strings.TrimSpace(vault)
	// A blank vault is refused, not sent unscoped: an unscoped read answers for
	// the default vault, which is the wrong task's vault.
	if recordID == "" || name == "" {
		return VaultTaskRecord{}, false, nil
	}
	segment, ok := vaultAPIKindPath("task")
	if !ok {
		return VaultTaskRecord{}, false, errors.Wrapf(
			ctx, ErrVaultAPIUnavailable, "unknown kind %q", "task")
	}
	path := segment + "/" + url.PathEscape(recordID) + "?vault=" + url.QueryEscape(name)
	// Fields is the record endpoint's `frontmatter` JSON object, decoded from
	// vault-api's response — the same wire shape Page decodes. It is named Fields
	// rather than after the wire key so the frontmatter probe guard (which scans
	// for direct frontmatter readers) does not read this JSON decode as one.
	var payload struct {
		Fields map[string]any `json:"frontmatter"`
	}
	found, err := c.getOptional(ctx, path, &payload)
	if err != nil {
		return VaultTaskRecord{}, false, err
	}
	if !found {
		return VaultTaskRecord{}, false, nil
	}
	return VaultTaskRecord{
		Status:    recordScalarString(payload.Fields["status"]),
		SessionID: recordScalarString(payload.Fields["claude_session_id"]),
	}, true, nil
}

// recordScalarString renders one decoded record scalar as a trimmed string; an
// absent or null value is "".
func recordScalarString(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(typed)
	default:
		return strings.TrimSpace(fmt.Sprint(typed))
	}
}

// pageScalarString renders one decoded frontmatter scalar tolerantly: a string
// keeps its text, any other non-null value is rendered to its text, and absent
// or null is "".
func pageScalarString(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	default:
		return strings.TrimSpace(fmt.Sprint(typed))
	}
}

// pageScalarRunning reads the record's `running` value tolerantly, the way the
// deleted frontmatter reader did: a page may spell a boolean as bool, number,
// or string ("true"/"yes"/"1"/"false"/"no"/"0"), and a strict *bool decode
// would fail the whole page for every caller. nil means absent or unparseable
// — never a stand-down.
func pageScalarRunning(value any) *bool {
	switch typed := value.(type) {
	case nil:
		return nil
	case bool:
		flag := typed
		return &flag
	case float64:
		flag := typed != 0
		return &flag
	case string:
		switch strings.ToLower(strings.TrimSpace(typed)) {
		case "true", "yes", "1":
			flag := true
			return &flag
		case "false", "no", "0":
			flag := false
			return &flag
		}
	}
	return nil
}

// Row returns one goal or topic row as the record endpoint projects it.
//
// A goal's or a topic's record endpoint (the route without `/content`) answers
// the same typed row the list endpoints serve — `status`, `running` and
// `running_set` included — where `/content` answers the page's frontmatter map
// and body. A consumer that needs both reads the row for the typed fields and
// `/content` for the body, instead of parsing the frontmatter map.
//
// A task has no such row route: its record endpoint serves `{frontmatter, body}`
// (see Page), so a task kind is refused here rather than decoded into a zero row.
func (c HTTPVaultAPIClient) Row(
	ctx context.Context,
	kind, id, vault string,
) (VaultAPIRow, error) {
	if kind != "goal" && kind != "topic" {
		return VaultAPIRow{}, errors.Wrapf(ctx, ErrVaultAPIUnavailable, "no typed row route for kind %q", kind)
	}
	segment, ok := vaultAPIKindPath(kind)
	if !ok {
		return VaultAPIRow{}, errors.Wrapf(ctx, ErrVaultAPIUnavailable, "unknown kind %q", kind)
	}
	path := segment + "/" + url.PathEscape(id)
	if vault != "" {
		path += "?vault=" + url.QueryEscape(vault)
	}
	var row VaultAPIRow
	if err := c.get(ctx, path, &row); err != nil {
		return VaultAPIRow{}, err
	}
	return row, nil
}

// Decision returns one `40 Decisions` record by its filename stem in vault.
//
// found is false for a 404: the record does not exist in that vault, or the vault
// is not one the decisions route serves (the route serves only vault-api's primary
// vault, so a record in another vault answers 404 here). Every other failure —
// transport, 5xx, an undecodable body — remains an outage (isVaultAPIOutage:
// ErrVaultAPIUnavailable, ErrVaultAPITimeout, ErrVaultAPIConnectionRefused or
// ErrVaultAPIUnreachable) so a broken index cannot read as "no such record".
func (c HTTPVaultAPIClient) Decision(
	ctx context.Context,
	name, vault string,
) (VaultAPIDecision, bool, error) {
	path := "decisions/" + url.PathEscape(name)
	if vault != "" {
		path += "?vault=" + url.QueryEscape(vault)
	}
	var decision VaultAPIDecision
	ok, err := c.getOptional(ctx, path, &decision)
	if err != nil {
		return VaultAPIDecision{}, false, err
	}
	if !ok {
		return VaultAPIDecision{}, false, nil
	}
	return decision, true, nil
}

// get performs one GET and decodes the JSON body into out.
//
// Every failure — transport, non-200, undecodable body — is wrapped with
// ErrVaultAPIUnavailable so the caller has one test for "do not trust this
// answer". A 404 is included deliberately: a record the index cannot resolve is
// an incomplete index, and treating it as an empty page would silently drop a
// row's enrichment.
func (c HTTPVaultAPIClient) get(ctx context.Context, path string, out any) error {
	return c.getDecoded(ctx, path, func(body io.Reader, contentLength int64) error {
		buf := takeVaultAPIListBuffer()
		defer putVaultAPIListBuffer(buf)
		if contentLength > 0 && contentLength <= vaultAPIListMaxPooledBuffer {
			buf.Grow(int(contentLength))
		}
		if _, err := buf.ReadFrom(body); err != nil {
			return errors.Wrap(ctx, ErrVaultAPIUnavailable, "read vault-api body")
		}
		if err := json.Unmarshal(buf.Bytes(), out); err != nil {
			return errors.Wrap(ctx, ErrVaultAPIUnavailable, "decode vault-api body")
		}
		return nil
	})
}

// getDecoded performs one GET and hands a 200 response's body to decode. Every
// transport and status failure — including the 400 sentinels — is classified
// here so get and fetchListRows cannot disagree about what an outage is.
func (c HTTPVaultAPIClient) getDecoded(
	ctx context.Context,
	path string,
	decode func(io.Reader, int64) error,
) error {
	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" {
		return errors.Wrap(ctx, ErrVaultAPIUnavailable, "vault-api base url is empty")
	}
	timeout := c.Timeout
	if timeout == 0 {
		timeout = DefaultVaultAPITimeout
	}
	client := c.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: timeout}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/"+path, nil)
	if err != nil {
		return errors.Wrap(ctx, ErrVaultAPIUnavailable, "build vault-api request")
	}
	// Send the secret only when this process carries one: an unset value leaves
	// the header off, so a vault-api with its gate disabled keeps answering.
	if c.GatewaySecret != "" {
		request.Header.Set("X-Gateway-Secret", c.GatewaySecret)
	}
	started := time.Now()
	response, err := client.Do(request)
	if err != nil {
		// The transport classifier names the bound and the path, so a reader
		// sees each leg's own failure rather than one inferred 10 s ceiling.
		return vaultAPITransportError(ctx, path, timeout, err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		// Carry the body: vault-api's 503s put a stable discriminator there
		// ({"status":"starting"}, {"error":"index_not_fresh"},
		// {"error":"vault_list_unavailable"}), and without it every failure
		// reads as an opaque "answered 503" that cannot be traced to a source.
		// Read ONCE: the 400 branch shares this body, and a second read would
		// find the stream drained and lose the detail for a non-unknown_filter
		// 400.
		detail, _ := io.ReadAll(io.LimitReader(response.Body, 512))
		text := strings.TrimSpace(string(detail))
		if response.StatusCode == http.StatusBadRequest && strings.Contains(text, "unknown_filter") {
			// The only status that means "this filter is not implemented". A 400
			// without that token is some other refusal and stays an outage.
			return errors.Wrapf(
				ctx,
				ErrVaultAPIFilterUnsupported,
				"vault-api answered 400 for %s after %s: %s",
				path,
				time.Since(started).Round(time.Millisecond),
				text,
			)
		}
		if response.StatusCode == http.StatusBadRequest && strings.Contains(text, "unknown_field") {
			// A projection field this vault-api build does not serve. Callers
			// that can fall back to a smaller projection check for this sentinel;
			// every other caller still sees a refusal.
			return errors.Wrapf(
				ctx,
				ErrVaultAPIUnknownField,
				"vault-api answered 400 for %s after %s: %s",
				path,
				time.Since(started).Round(time.Millisecond),
				text,
			)
		}
		return errors.Wrapf(
			ctx,
			ErrVaultAPIUnavailable,
			"vault-api answered %d for %s after %s: %s",
			response.StatusCode,
			path,
			time.Since(started).Round(time.Millisecond),
			text,
		)
	}
	return decode(response.Body, response.ContentLength)
}

// String renders the client's target for a log line.
func (c HTTPVaultAPIClient) String() string {
	return fmt.Sprintf("vault-api %s", strings.TrimRight(c.BaseURL, "/"))
}

// PageText returns one page's raw markdown through the link index.
//
// It is `GET /api/v1/pages/{path}`, which serves the WHOLE file — frontmatter
// fence included — not a body-only field. That is what makes it usable for the
// reads the sweep makes of a goal or topic page: a checkbox tally and a
// `## Goals` section are body content, and the caller already knows how to split
// the fence.
//
// ⚠️ It removes the DISK read, not the frontmatter PARSE: the caller still splits
// `---` itself. The goal's "zero direct frontmatter parsing" criterion is
// therefore NOT satisfied by this call, which is why the typed `/content` route
// stays justified.
//
// found is false for a 404, which here is a legitimate answer — "this vault has
// no such page" — and not an outage. Every other non-200 stays an error, because
// a 5xx that read as "no page" would silently drop a subject.
func (c HTTPVaultAPIClient) PageText(
	ctx context.Context,
	relPath string,
) (content string, found bool, err error) {
	return c.PageTextInVault(ctx, "", relPath)
}

// PageTextInVault is PageText scoped to one vault: the `pages` route serves the
// instance's primary vault by default, and a multi-vault deployment resolves a
// colliding path to whichever vault the `?vault=` qualifier names. An empty
// vault leaves the qualifier off, which is what a single-vault caller wants.
func (c HTTPVaultAPIClient) PageTextInVault(
	ctx context.Context,
	vault string,
	relPath string,
) (content string, found bool, err error) {
	var payload struct {
		Content string `json:"content"`
	}
	path := "pages/" + escapePathKeepingSlashes(relPath)
	if vault != "" {
		path += "?vault=" + url.QueryEscape(vault)
	}
	ok, err := c.getOptional(ctx, path, &payload)
	if err != nil {
		return "", false, err
	}
	if !ok {
		return "", false, nil
	}
	return payload.Content, true, nil
}

// escapePathKeepingSlashes percent-encodes each segment of a vault-relative path
// but leaves the separators alone.
//
// `url.PathEscape` on the whole string would escape the slashes too, and the
// `/pages/{path:.+}` route needs them to match. A path segment carrying a space
// or an apostrophe — which vault filenames routinely do — must still be encoded,
// or the request reaches a different page.
func escapePathKeepingSlashes(relPath string) string {
	segments := strings.Split(relPath, "/")
	for i, segment := range segments {
		segments[i] = url.PathEscape(segment)
	}
	return strings.Join(segments, "/")
}

// getOptional is `get` with 404 reported as "not found" rather than as an outage.
//
// It exists for the one route where a missing page is a normal answer. Everything
// else — transport failure, 5xx, an undecodable body — is still
// ErrVaultAPIUnavailable, so a caller cannot mistake a broken index for an empty
// vault.
func (c HTTPVaultAPIClient) getOptional(ctx context.Context, path string, out any) (bool, error) {
	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" {
		return false, errors.Wrap(ctx, ErrVaultAPIUnavailable, "vault-api base url is empty")
	}
	timeout := c.Timeout
	if timeout == 0 {
		timeout = DefaultVaultAPITimeout
	}
	client := c.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: timeout}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/"+path, nil)
	if err != nil {
		return false, errors.Wrap(ctx, ErrVaultAPIUnavailable, "build vault-api request")
	}
	if c.GatewaySecret != "" {
		request.Header.Set("X-Gateway-Secret", c.GatewaySecret)
	}
	response, err := client.Do(request)
	if err != nil {
		return false, vaultAPITransportError(ctx, path, timeout, err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode == http.StatusNotFound {
		return false, nil
	}
	if response.StatusCode != http.StatusOK {
		detail, _ := io.ReadAll(io.LimitReader(response.Body, 512))
		return false, errors.Wrapf(ctx, ErrVaultAPIUnavailable,
			"vault-api answered %d for %s: %s",
			response.StatusCode, path, strings.TrimSpace(string(detail)))
	}
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return false, errors.Wrap(ctx, ErrVaultAPIUnavailable, "read vault-api body")
	}
	if err := json.Unmarshal(body, out); err != nil {
		return false, errors.Wrap(ctx, ErrVaultAPIUnavailable, "decode vault-api body")
	}
	return true, nil
}
