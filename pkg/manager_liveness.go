// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg/managerliveness"
)

// The manager-liveness tick reports a lapsed manager loop to the operator, and
// acts only on their answer.
//
// A lapse used to be measured, announced once to a log, then suppressed for
// every minute after until a human looked at a screen. The tick that fixes that
// ran as `com.bborbe.manager-liveness-notify` + `manager-liveness-notify-tick.sh`
// from outside the fleet; it now runs here.
//
// ⚠️ **A failed send is NOT consumed.** The lapse stays pending and is
// re-emitted on the next poll, so a transport that was down at detection time is
// retried without anyone touching it. Only `--delivered` — called here, and only
// after the transport returns success — stops the re-emission. Measured
// 2026-11-07: 43 failed sends sat in this ledger, none retried, because the old
// tick marked the lapse reported at DETECTION time and every later poll was
// silent.
const (
	// DefaultManagerLivenessDir holds the tick's own ledger and heartbeat.
	DefaultManagerLivenessDir = "~/.claude/state/manager-liveness-loop"
	// DefaultManagerLivenessInterval matches the shell tick's cadence.
	DefaultManagerLivenessInterval = 60 * time.Second
	// ManagerLivenessJobName is the name this job writes in its `job=` lines.
	ManagerLivenessJobName = "manager-liveness-notify"
	// lapseOwedExitCode is what the checker returns when a lapse is owed a report.
	lapseOwedExitCode = 10
	// maxVerdictRunes bounds the verdict column of one ledger row.
	maxVerdictRunes = 300
	// maxPublishRunes bounds the escalation message, so one bad poll cannot
	// produce an unbounded payload.
	maxPublishRunes = 1000
	// ManagerLivenessProducerID names this tick's lapse cards on the attention
	// board. The producer is also the dedupe scope.
	ManagerLivenessProducerID = "claude-wrapper-manager-liveness"
	// ManagerLivenessCardPrefix namespaces one lapse card's dedup key by slug, so
	// a goal and a topic sharing a name never collapse onto one card.
	ManagerLivenessCardPrefix = "manager-lapse|"
	// lapseCardTimeout bounds every attention-store call the tick makes, on a
	// detached context so a budget-expired tick still posts or clears its card.
	lapseCardTimeout = 5 * time.Second
)

// OpenCardLister lists the attention store's open cards. BoardStore satisfies it.
type OpenCardLister interface {
	Open(ctx context.Context) ([]BoardItem, error)
}

// LapseCheck runs the checker and reports its output and exit code.
//
// The predicate stays in `manager-liveness` for this iteration, the same way
// the flagged tick execs `flagged-rows.py`: re-deriving a 1000-line liveness
// rule in Go would put two implementations of "is this loop dead" in the fleet,
// and they would disagree.
type LapseCheck func(ctx context.Context) (output string, exitCode int, err error)

// LapsePublisher delivers one escalation. A non-nil error means the send FAILED
// and the lapse stays owed.
type LapsePublisher func(ctx context.Context, message string) error

// LapseDelivered marks one slug delivered, which is the only thing that stops
// the checker re-emitting it.
type LapseDelivered func(ctx context.Context, slug string) error

// ManagerLivenessJob runs the manager-liveness tick inside the daemon.
type ManagerLivenessJob struct {
	Check         LapseCheck
	Publish       LapsePublisher
	MarkDelivered LapseDelivered
	// Dir holds `ledger.txt` and `heartbeat`. Empty means
	// DefaultManagerLivenessDir.
	Dir string
	// Interval is how often the check runs. Zero means
	// DefaultManagerLivenessInterval.
	Interval time.Duration
	// Now supplies the clock. Nil means the process clock.
	Now libtime.CurrentDateTimeGetter
	// Logf writes the job's lines. Nil means log.Printf.
	Logf func(line string)
	// Poster posts one attention card per LAPSED subject. Nil disables carding.
	Poster AttentionPoster
	// Cards finds an already-open card by producer and dedup key. Nil falls back
	// to the in-process record only.
	Cards CardLookup
	// CardCloser withdraws a lapse card once the manager next arms. Nil leaves
	// the card on the board.
	CardCloser AttentionCloser
	// OpenCards lists the producer's open cards, so a card posted before a daemon
	// restart is still cleared when its manager arms. Nil skips that sweep.
	OpenCards OpenCardLister
	// SessionID returns the session id for a slug. Nil reads the `<slug>.session`
	// marker from the liveness state dir.
	SessionID func(slug string) string

	// carded remembers slug -> the card this process posted. Written only from the
	// tick goroutine (RunTick is serial), so it needs no lock.
	carded map[string]lapseCard
	// owedCards remembers slug -> the lapse whose card is still owed: the checker
	// reports a LAPSED subject once (the tick acks it), so a failed card post is
	// retried from here until the card exists or the manager arms.
	owedCards map[string]owedLapseCard
}

// lapseCard is one lapse card this process posted: its item id and the instant
// it was posted, which the re-arm comparison reads.
type lapseCard struct {
	itemID   string
	postedAt time.Time
}

// owedLapseCard is one lapse whose card is still owed: the checker's detail and
// the instant the lapse was detected.
type owedLapseCard struct {
	detail     string
	detectedAt time.Time
}

// Run ticks until ctx is done.
func (j *ManagerLivenessJob) Run(ctx context.Context) error {
	interval := j.Interval
	if interval <= 0 {
		interval = DefaultManagerLivenessInterval
	}
	return RunTick(ctx, interval, j.TickAndLog)
}

// TickAndLog runs one poll and writes its lines.
func (j *ManagerLivenessJob) TickAndLog(ctx context.Context) {
	slugs, notified, err := j.Tick(ctx)
	if err != nil {
		j.logf(JobLine(ManagerLivenessJobName, "failed", "error", err.Error()))
		return
	}
	j.logf(JobLine(ManagerLivenessJobName, "tick",
		"lapses", strconv.Itoa(len(slugs)),
		"notified", notified,
	))
}

// Tick runs one poll. It returns the lapsed slugs it saw and how delivery went.
func (j *ManagerLivenessJob) Tick(ctx context.Context) ([]string, string, error) {
	output, code, checkErr := j.check(ctx)
	if checkErr != nil {
		return nil, "check-failed", errors.Wrap(ctx, checkErr, "liveness check failed")
	}
	slugs := lapsedSlugs(output)
	notified := "-"
	// 0 is "nothing owed", 10 is "a lapse is owed". Any other code is the checker
	// failing, and recording it as a quiet row would make a crashed checker look
	// like a healthy loop.
	if code != 0 && code != lapseOwedExitCode {
		notified = "check-failed"
		if recordErr := j.record(ctx, code, output, notified); recordErr != nil {
			return slugs, notified, errors.Wrap(ctx, recordErr, "record liveness row failed")
		}
		return slugs, notified, errors.Errorf(ctx, "liveness check exited %d", code)
	}
	if code == lapseOwedExitCode && len(slugs) > 0 {
		notified = j.deliver(ctx, slugs, output)
	}
	j.reconcileLapseCards(ctx, output)
	if recordErr := j.record(ctx, code, output, notified); recordErr != nil {
		return slugs, notified, errors.Wrap(ctx, recordErr, "record liveness row failed")
	}
	return slugs, notified, nil
}

// lapsedSubject is one LAPSED line of the checker's output: its slug and the
// detail that carries the age.
type lapsedSubject struct {
	slug   string
	detail string
}

// lapsedSubjects pulls the slug and detail from every LAPSED line. Only LAPSED
// lines get a card: a STALE reading keeps its existing escalation and no card.
func lapsedSubjects(output string) []lapsedSubject {
	var lapsed []lapsedSubject
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "LAPSED" {
			continue
		}
		detail := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), fields[0]))
		detail = strings.TrimSpace(strings.TrimPrefix(detail, fields[1]))
		lapsed = append(lapsed, lapsedSubject{slug: fields[1], detail: detail})
	}
	return lapsed
}

// reconcileLapseCards keeps exactly one attention card per lapsed subject: it
// posts a card naming the subject, its session and its age on the tick the
// checker reports the subject LAPSED, posts nothing while the card stays open,
// and withdraws the card once the manager next arms.
//
// ⚠️ **An absent LAPSED line is NOT a re-arm.** The checker emits `LAPSED` only
// while its pending entry is unacked: `Tick` acks it with `--delivered` on the
// posting tick, and the next `--check` sees the lapse already notified, emits
// nothing and exits 0 while the manager is STILL lapsed. A card cleared on the
// absent line would live one tick. The card is therefore cleared only when the
// subject's cadence record (`--arm`'s write) is newer than the card itself.
//
// A failure never changes the tick's verdict: the card is a report, and an
// unreachable store must not stop the liveness poll.
func (j *ManagerLivenessJob) reconcileLapseCards(ctx context.Context, output string) {
	if j.Poster == nil {
		return
	}
	// Detach from the tick's body deadline: a budget-expired tick reaches this
	// call with ctx already done, and a card posted on it fails every time.
	cardCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lapseCardTimeout)
	defer cancel()
	openCards, openKnown := j.openLapseCards(cardCtx)
	lapsed := lapsedSubjects(output)
	for _, l := range lapsed {
		if j.owedCards == nil {
			j.owedCards = map[string]owedLapseCard{}
		}
		j.owedCards[l.slug] = owedLapseCard{detail: l.detail, detectedAt: j.now()}
	}
	// Withdraw the armed cards first, so a stale pre-restart card is cleared
	// before the posting pass and never suppresses the card for a new lapse.
	j.closeArmedLapseCards(cardCtx, openCards, openKnown)
	seen := make(map[string]bool, len(lapsed))
	for _, l := range lapsed {
		seen[l.slug] = true
		j.postOwedLapseCard(cardCtx, l.slug, openCards, openKnown)
	}
	// Retry the subjects the checker no longer reports (the ack silenced it) —
	// one attempt per slug per tick.
	for slug := range j.owedCards {
		if seen[slug] {
			continue
		}
		j.postOwedLapseCard(cardCtx, slug, openCards, openKnown)
	}
}

// postOwedLapseCard posts one owed subject's card unless it already has an open
// card or its manager has armed since the lapse was detected. A failed post keeps
// the subject owed for the next tick — the checker reports the lapse only once.
func (j *ManagerLivenessJob) postOwedLapseCard(
	ctx context.Context,
	slug string,
	openCards map[string]BoardItem,
	openKnown bool,
) {
	owed, ok := j.owedCards[slug]
	if !ok {
		return
	}
	key := ManagerLivenessCardPrefix + slug
	if j.managerArmedSince(slug, owed.detectedAt, !owed.detectedAt.IsZero()) {
		delete(j.owedCards, slug)
		return
	}
	if openKnown {
		if _, open := openCards[key]; open {
			delete(j.owedCards, slug)
			return
		}
	} else if j.hasOpenLapseCard(ctx, slug) {
		delete(j.owedCards, slug)
		return
	}
	itemID, err := j.Poster.Post(ctx, AttentionPostRequest{
		ProducerID:      ManagerLivenessProducerID,
		ProducerKind:    "cron",
		LivenessRef:     "owner:" + ManagerLivenessProducerID,
		DedupKey:        key,
		InterruptClass:  "routine",
		Payload:         managerLapsePayload(slug, owed.detail, j.sessionID(slug)),
		AnswerMechanism: "ack",
	})
	if err != nil {
		j.logf(JobLine(ManagerLivenessJobName, "lapse-card",
			"slug", slug, "outcome", "post-failed", "error", err.Error()))
		return
	}
	postedAt := j.now()
	if j.carded == nil {
		j.carded = map[string]lapseCard{}
	}
	j.carded[slug] = lapseCard{itemID: itemID, postedAt: postedAt}
	if openKnown {
		openCards[key] = BoardItem{
			ItemID: itemID, ProducerID: ManagerLivenessProducerID, DedupKey: key,
			State: "open", CreatedAt: postedAt.Format(time.RFC3339),
		}
	}
	delete(j.owedCards, slug)
	j.logf(JobLine(ManagerLivenessJobName, "lapse-card",
		"slug", slug, "outcome", "posted", "card", itemID))
}

// openLapseCards reads the producer's open lapse cards once per tick, keyed by
// dedup key. `known` is false when no listing reader is configured, so the
// caller falls back to a per-slug lookup.
func (j *ManagerLivenessJob) openLapseCards(ctx context.Context) (map[string]BoardItem, bool) {
	if j.OpenCards == nil {
		return nil, false
	}
	items, err := j.OpenCards.Open(ctx)
	if err != nil {
		j.logf(JobLine(ManagerLivenessJobName, "lapse-card",
			"outcome", "list-failed", "error", err.Error()))
		return nil, false
	}
	cards := make(map[string]BoardItem)
	for _, item := range items {
		if item.ProducerID == ManagerLivenessProducerID &&
			strings.HasPrefix(item.DedupKey, ManagerLivenessCardPrefix) {
			cards[item.DedupKey] = item
		}
	}
	return cards, true
}

// hasOpenLapseCard is the per-slug fallback when no open-card listing reader is
// configured. A lookup error answers true: posting on a lookup error would stack
// one card per tick during a store outage.
func (j *ManagerLivenessJob) hasOpenLapseCard(ctx context.Context, slug string) bool {
	if j.Cards != nil {
		existing, err := j.Cards.ExistingCard(ctx,
			ManagerLivenessProducerID, ManagerLivenessCardPrefix+slug)
		if err != nil {
			j.logf(JobLine(ManagerLivenessJobName, "lapse-card",
				"slug", slug, "outcome", "lookup-failed", "error", err.Error()))
			return true
		}
		return existing != ""
	}
	_, ok := j.carded[slug]
	return ok
}

// closeArmedLapseCards withdraws every open lapse card whose manager has armed
// since the card was posted. The in-process record carries the post time; the
// store listing catches a card posted before a daemon restart through its
// `created_at`.
func (j *ManagerLivenessJob) closeArmedLapseCards(
	ctx context.Context,
	openCards map[string]BoardItem,
	openKnown bool,
) {
	if j.CardCloser == nil {
		return
	}
	type candidate struct {
		itemID   string
		postedAt time.Time
		hasTime  bool
	}
	candidates := make(map[string]candidate, len(j.carded))
	for slug, card := range j.carded {
		candidates[slug] = candidate{
			itemID: card.itemID, postedAt: card.postedAt, hasTime: !card.postedAt.IsZero(),
		}
	}
	if openKnown {
		for key, item := range openCards {
			slug := strings.TrimPrefix(key, ManagerLivenessCardPrefix)
			if _, seen := candidates[slug]; seen {
				continue
			}
			postedAt, err := time.Parse(time.RFC3339, item.CreatedAt)
			candidates[slug] = candidate{
				itemID: item.ItemID, postedAt: postedAt, hasTime: err == nil,
			}
		}
	}
	for slug, card := range candidates {
		if openKnown {
			if _, stillOpen := openCards[ManagerLivenessCardPrefix+slug]; !stillOpen {
				// The card is no longer open (the operator acked it); nothing to
				// withdraw, only the stale in-process record to forget.
				delete(j.carded, slug)
				continue
			}
		}
		if !j.managerArmedSince(slug, card.postedAt, card.hasTime) {
			continue
		}
		if err := j.CardCloser.Close(ctx, card.itemID); err != nil {
			j.logf(JobLine(ManagerLivenessJobName, "lapse-card",
				"slug", slug, "outcome", "close-failed", "card", card.itemID, "error", err.Error()))
			continue
		}
		delete(j.carded, slug)
		delete(openCards, ManagerLivenessCardPrefix+slug)
		j.logf(JobLine(ManagerLivenessJobName, "lapse-card",
			"slug", slug, "outcome", "cleared", "card", card.itemID))
	}
}

// managerArmedSince reports whether the subject's cadence record was written
// after the card was posted — the manager next armed — or the record is gone (the
// subject is not armed, so no lapse card belongs on the board). An unreadable
// state dir or an unknown post time keeps the card: the failure direction is a
// stale card, never a missing one.
func (j *ManagerLivenessJob) managerArmedSince(
	slug string, postedAt time.Time, hasTime bool,
) bool {
	modified, exists, ok := managerLivenessCadenceMtime(slug)
	if !ok {
		return false
	}
	if !exists {
		return true
	}
	if !hasTime {
		return false
	}
	return modified > float64(postedAt.UnixNano())/1e9
}

// managerLivenessCadenceMtime stats the subject's cadence record under either
// name. It returns (mtime, exists, ok): ok false is a state dir that could not be
// read, which is never evidence that the record is gone.
func managerLivenessCadenceMtime(slug string) (float64, bool, bool) {
	if slug == "" || strings.ContainsAny(slug, `/\`) || strings.Contains(slug, "..") {
		return 0, false, false
	}
	dir := managerliveness.ConfigFromEnv(os.LookupEnv).StateDir
	names := []string{slug + ".cadence"}
	if _, base, found := strings.Cut(slug, "--"); found && base != "" {
		names = append(names, base+".cadence")
	}
	for _, name := range names {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return 0, false, false
		}
		return float64(info.ModTime().UnixNano()) / 1e9, true, true
	}
	return 0, false, true
}

// lapseAgePattern pulls the age the checker printed (`age=<n>s`) out of a
// LAPSED line's detail.
var lapseAgePattern = regexp.MustCompile(`\bage=(\d+)s\b`)

// managerLapsePayload renders one lapse card: the subject, the session id and
// the age, then the checker's own detail.
func managerLapsePayload(slug, detail, sessionID string) string {
	age := "unknown"
	if match := lapseAgePattern.FindStringSubmatch(detail); len(match) == 2 {
		age = match[1] + "s"
	}
	session := sessionID
	if session == "" {
		session = "unknown"
	}
	return "Manager loop lapsed: " + slug + " — session " + session +
		" is live but has not re-armed, age " + age + " (" + detail + ")"
}

// sessionID resolves the session id for a slug, reading the `<slug>.session`
// marker the last `--arm` wrote when no resolver is injected.
func (j *ManagerLivenessJob) sessionID(slug string) string {
	if j.SessionID != nil {
		return j.SessionID(slug)
	}
	return managerLivenessSessionID(slug)
}

// managerLivenessSessionID reads `<slug>.session` from the liveness state dir,
// falling back to the pre-split `<base>.session` twin the checker still reads. A
// slug carrying a path separator or a parent reference is refused, so a malformed
// record cannot read outside the state dir.
func managerLivenessSessionID(slug string) string {
	if slug == "" || strings.ContainsAny(slug, `/\`) || strings.Contains(slug, "..") {
		return ""
	}
	dir := managerliveness.ConfigFromEnv(os.LookupEnv).StateDir
	names := []string{slug + ".session"}
	if _, base, found := strings.Cut(slug, "--"); found && base != "" {
		names = append(names, base+".session")
	}
	for _, name := range names {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		if sid := strings.TrimSpace(string(raw)); sid != "" {
			return sid
		}
	}
	return ""
}

// deliver reports the lapses and acks them only on a successful send.
//
// ⚠️ The ack is the ONLY thing that stops re-emission, so it must follow the
// transport's success and never precede it. A failed send leaves every slug
// pending, which is what makes the next poll retry it.
func (j *ManagerLivenessJob) deliver(
	ctx context.Context, slugs []string, output string,
) string {
	message := capRunes(livenessMessage(output), maxPublishRunes)
	if err := j.Publish(ctx, message); err != nil {
		j.logf(JobLine(ManagerLivenessJobName, "send-failed",
			"slugs", strings.Join(slugs, ","), "error", err.Error()))
		return "FAILED: " + err.Error()
	}
	for _, slug := range slugs {
		if err := j.MarkDelivered(ctx, slug); err != nil {
			// A delivered report whose ack failed is still delivered; it will be
			// re-sent once, which is the safe direction.
			j.logf(JobLine(ManagerLivenessJobName, "ack-failed",
				"slug", slug, "error", err.Error()))
		}
	}
	return "sent"
}

// livenessMessage words a lapse and a stand-down apart, so a deliberate stop is
// never announced as a failure. One poll can carry both, so the two parts are
// joined rather than one being chosen over the other.
func livenessMessage(output string) string {
	var parts []string
	if lapsed := lapsedLines(output); len(lapsed) > 0 {
		parts = append(parts, "Manager loop lapsed: "+strings.Join(lapsed, ";"))
	}
	if stopped := stoodDownLines(output); len(stopped) > 0 {
		parts = append(parts, "Manager stood down: "+strings.Join(stopped, ";"))
	}
	return strings.Join(parts, " | ")
}

// lapsedSlugs pulls the slug from every owed line.
//
// RECOVERED-PENDING counts: the manager came back, but nobody was ever told it
// lapsed, and a recovery does not cancel an unreported lapse. STOPPED counts
// too — a deliberate stand-down is still owed a report, even though it is not a
// lapse (see isStoodDownKind).
func lapsedSlugs(output string) []string {
	var slugs []string
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || !isOwedKind(fields[0]) {
			continue
		}
		slugs = append(slugs, fields[1])
	}
	return slugs
}

// lapsedLines is the LAPSE lines joined for the message, capped so one bad poll
// cannot produce an unbounded payload.
func lapsedLines(output string) []string {
	return owedLines(output, isLapseKind)
}

// stoodDownLines is the STAND-DOWN lines, kept apart from the lapses so a
// deliberate stop is never announced as a failure.
func stoodDownLines(output string) []string {
	return owedLines(output, isStoodDownKind)
}

// owedLines collects the lines whose first field matches `kind`.
func owedLines(output string, kind func(string) bool) []string {
	var owed []string
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 1 || !kind(fields[0]) {
			continue
		}
		owed = append(owed, strings.TrimSpace(line))
	}
	return owed
}

// isOwedKind is every line kind the sender must DELIVER and ack.
func isOwedKind(word string) bool {
	return isLapseKind(word) || isStoodDownKind(word)
}

// isLapseKind is a lapse: the loop stopped and was not stood down deliberately.
// LAPSED is the checker's own verdict for a manager that has not re-armed past
// the hard cap while its transcript still moves.
func isLapseKind(word string) bool {
	return word == "STALE" || word == "INVALID" || word == "RECOVERED-PENDING" || word == "LAPSED"
}

// isStoodDownKind is a deliberate stand-down. It is owed a report but is NOT a
// lapse, so it must never be counted as one — the checker prints it as STOPPED
// once the subject has been stood down past two of its own observed periods.
func isStoodDownKind(word string) bool {
	return word == "STOPPED"
}

// record appends the ledger row and refreshes the heartbeat.
//
// Columns: ts, rc, verdict, notified, source. `source` is the constant `wrapper`
// here rather than a derived parent-process name: the tick's parent is now the
// daemon, and a row claiming `claude-wrapper` is the fact that makes "this fired
// unattended" checkable.
func (j *ManagerLivenessJob) record(
	ctx context.Context, code int, output string, notified string,
) error {
	dir := j.dir()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return errors.Wrapf(ctx, err, "create %s failed", dir)
	}
	now := j.now()
	stamp := now.UTC().Format("2006-01-02T15:04:05Z")
	verdict := verdictField(output)
	// `notified` carries the transport's own error text on a failed send, which is
	// multi-line as often as not — the same flattening applies, or one bad send
	// splits the row and every later column reads as part of it.
	notified = flattenColumn(notified)
	row := strings.Join([]string{stamp, strconv.Itoa(code), verdict, notified, "wrapper"}, "\t")
	if err := appendLine(ctx, filepath.Join(dir, "ledger.txt"), row); err != nil {
		return err
	}
	heartbeat := strconv.FormatInt(now.Unix(), 10) + " " + stamp + " rc=" + strconv.Itoa(code)
	return appendLine(ctx, filepath.Join(dir, "heartbeat"), heartbeat)
}

func appendLine(ctx context.Context, path string, line string) error {
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return errors.Wrapf(ctx, err, "open %s failed", path)
	}
	defer func() { _ = file.Close() }()
	if _, writeErr := file.WriteString(line + "\n"); writeErr != nil {
		return errors.Wrapf(ctx, writeErr, "write %s failed", path)
	}
	return nil
}

// capRunes truncates on a rune boundary, so a multi-byte character is never cut
// in half.
func capRunes(s string, limit int) string {
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return string(runes[:limit])
}

func (j *ManagerLivenessJob) check(ctx context.Context) (string, int, error) {
	if j.Check == nil {
		return "", 0, errors.New(ctx, "liveness check is not configured")
	}
	return j.Check(ctx)
}

// verdictField flattens the checker's output into ONE tab-separated column.
//
// ⚠️ Tabs and newlines are replaced, not just newlines: the row is split on tabs,
// so a tab inside the verdict would shift every later column and make `notified`
// read as part of the verdict. The cut is on a rune boundary — slicing bytes at
// 300 can split a multi-byte character and leave the line invalid UTF-8.
func verdictField(output string) string {
	return capRunes(flattenColumn(output), maxVerdictRunes)
}

// flattenColumn makes any string safe as ONE tab-separated column: tabs and
// newlines become spaces, so a row split on tabs keeps its column count.
func flattenColumn(s string) string {
	return strings.NewReplacer("\n", " ", "\t", " ", "\r", "").Replace(strings.TrimSpace(s))
}

func (j *ManagerLivenessJob) dir() string {
	if j.Dir != "" {
		return expandedDir(j.Dir)
	}
	return expandedDir(DefaultManagerLivenessDir)
}

func (j *ManagerLivenessJob) now() time.Time {
	if j.Now == nil {
		return time.Now()
	}
	return j.Now.Now().Time()
}

func (j *ManagerLivenessJob) logf(line string) {
	if j.Logf != nil {
		j.Logf(line)
		return
	}
	log.Printf("%s", line)
}
