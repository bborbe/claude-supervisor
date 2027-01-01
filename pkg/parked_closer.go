// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/reapcloser"
)

// parkedCloserTailBytes bounds one closer read.
//
// A closer lives at the end of a session's event stream by definition, so the
// read is a bounded tail: a 9 MB event file costs the same as a small one. This
// window is deliberately separate from transcriptTailBytes — the two bound
// different reads and must be able to change independently.
const parkedCloserTailBytes = 256 * 1024

// ParkedClass is the closed set of observables a closer can park on.
type ParkedClass string

const (
	// ParkedOnCard is a wait on an attention card being answered.
	ParkedOnCard ParkedClass = "parked-on-card"
	// ParkedOnPR is a wait on a pull request reaching a state.
	ParkedOnPR ParkedClass = "parked-on-pr"
	// ParkedOnHost is a wait on a host answering on a port.
	ParkedOnHost ParkedClass = "parked-on-host"
	// ParkedUntil is a wait on a date, or on anything this build cannot probe.
	ParkedUntil ParkedClass = "parked-until"
	// ParkedNoDeclaration is a hold on a closer that declares no `⏰ Ends:` at
	// all. It is NOT a park — nothing is declared to wait on, so no probe runs —
	// and ClassifyParked never returns it. The park gate produces it for a row
	// that would otherwise reopen on every tick with nothing changed. The token
	// sits deliberately outside the `parked-on-*` family so a log reader can tell
	// "nothing was declared" from "a declared wait is unsatisfied".
	ParkedNoDeclaration ParkedClass = "held-no-park"
)

// PullRequestRef is the pull request a closer names, split into separate argv
// elements so no shell is ever involved.
type PullRequestRef struct {
	Owner  string
	Repo   string
	Number int
}

// ParkedDeclaration is one classified `⏰ Ends:` declaration.
type ParkedDeclaration struct {
	// Class is the wait's class and is also the skip reason the tick records.
	Class ParkedClass
	// Text is the declaration with the marker and surrounding space removed.
	Text string
	// CardIDs are the attention card item ids a parked-on-card declaration names,
	// in the order they appear. Empty when the declaration names no full item id
	// (for example `card 3f9a1c7e answered`), in which case the card probe falls
	// back to the row's own session.
	CardIDs []string
	// PR is the first pull request a parked-on-pr declaration names.
	PR PullRequestRef
	// OtherPRs are the further pull requests the same line names. A change on any
	// of them releases the row, but only PR's terminal state satisfies the wait.
	OtherPRs []PullRequestRef
	// Bounded is set when the pull request wait was not declared with a bare
	// owner/repo#number on `⏰ Ends:`: it came from a `⏰ Next:` line, or only a
	// reference wrapped in punctuation names it. A bounded park expires after
	// MAX_AGE_S and is released by movement, never by a state that was already
	// terminal at first sighting.
	Bounded bool
	// Host and Port are set for parked-on-host; Port is 22 when the
	// declaration names none.
	Host string
	Port int
	// Deadline is the clock a parked-until declaration names. It is nil when
	// the declaration names something this build cannot probe.
	Deadline *time.Time
}

var (
	// parkedCardPattern matches any declaration mentioning a card, case
	// insensitively, wherever the word sits in the text.
	parkedCardPattern = regexp.MustCompile(`(?i)\bcard\b`)
	// parkedCardIDPattern matches one attention card item id: 32 lowercase hex
	// characters. The store writes item ids in exactly this shape, and the
	// `⏰ Ends:` line names them verbatim (`operator answer on card 952a0064…`,
	// ``card `5928190800fd8b41c31c8ca0aea60913` leaves `open` ``).
	parkedCardIDPattern = regexp.MustCompile(`\b[0-9a-f]{32}\b`)
	// parkedPRPattern matches one owner/repo#number token, after parkedPRRefs has
	// trimmed the punctuation around it.
	// It is anchored and starts alphanumeric, so a leading `-` cannot match and
	// no flag can be smuggled into the argv. The number is at least 1.
	parkedPRPattern = regexp.MustCompile(
		`^([A-Za-z0-9][A-Za-z0-9._-]*)/([A-Za-z0-9][A-Za-z0-9._-]*)#([1-9][0-9]*)$`,
	)
	// parkedHostPortPattern matches one name:port token. The name must either
	// start with a letter or contain a dot, so a bare numeric token such as
	// `14:30` — a clock, not a host — cannot match. The port range is checked
	// after parsing.
	parkedHostPortPattern = regexp.MustCompile(
		`^([A-Za-z][A-Za-z0-9.-]*|[A-Za-z0-9][A-Za-z0-9.-]*\.[A-Za-z0-9.-]*):([0-9]+)$`,
	)
	// parkedIPv4Pattern matches four numeric octets; the 0-255 range is checked
	// after parsing, so `v1.2.3` and `999.1.1.1` both fail.
	parkedIPv4Pattern = regexp.MustCompile(`^([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})$`)
)

// LastCloser returns the session's last closer text from its event stream, or
// "".
//
// The closer is the last text the session produced. It is read from the last
// assistant record that carries text, because a session whose FINAL record is a
// tool call still stated its closer one or more records earlier in the same
// turn — the shape that read `broken` while the wait was there. Only when no
// assistant record in the tail carries text is the last `result` event's own
// text used; assistant text always takes precedence, so the two sources cannot
// disagree about which one is the closer. A missing, unreadable or undecodable
// file yields "" rather than an error — no closer means the row keeps the
// existing clock resume.
func LastCloser(path string) string {
	closer, ok := lastCloserText(path)
	if !ok {
		return ""
	}
	return closer
}

// CloserFromTranscript is `closer_from_transcript()`: the closer LINE a
// session's transcript tail carries, or "".
//
// It is LastCloser plus the dialect extraction, and it exists so the close path
// has ONE definition of "a closer" rather than a third parser. LastCloser answers
// "what is the last text"; closerLines answers "which line of it is the closer".
//
// ⚠️ Scope, stated rather than implied: this returns the `👤 You:` line when the
// block carries one, else the `⏰ Next:` line, else "". Those are the two shapes
// the gate check keys on. The Python's `_closer_line` also falls back to a resume
// block and a `📌` / `⏰ Ends:` panel; neither is produced here, and a consumer
// that needs them must ask for them explicitly rather than read this as the full
// dialect set.
func CloserFromTranscript(path string) string {
	you, next := closerLines(LastCloser(path))
	if you != "" {
		return you
	}
	return next
}

// lastCloserText returns the session's last closer text and whether the file
// could be read at all.
//
// The closer is read from the CURRENT turn only: the last assistant record
// carrying text after the last `result` event. A closer from a previous turn is
// not this turn's wait — a session that finished one turn and then went
// tool-only in the next must not report the finished turn's closer. Only a
// `result` event that ENDS the turn (nothing after it) is used as the fallback
// when the current turn carries no assistant text; a result with records after
// it belongs to a finished turn and is not reused.
func lastCloserText(path string) (string, bool) {
	lines, ok := readCloserTail(path)
	if !ok {
		return "", false
	}
	boundary := -1
	result := ""
	for i, line := range lines {
		var record transcriptRecord
		if json.Unmarshal([]byte(line), &record) != nil {
			return "", false
		}
		if record.Type != "result" {
			continue
		}
		boundary = i
		result = ""
		if strings.TrimSpace(record.Result) != "" {
			result = record.Result
		}
	}
	for i := len(lines) - 1; i > boundary; i-- {
		var record transcriptRecord
		if json.Unmarshal([]byte(lines[i]), &record) != nil {
			return "", false
		}
		if record.Type != "assistant" {
			continue
		}
		if text := assistantText(lines[i]); strings.TrimSpace(text) != "" {
			return text, true
		}
	}
	if result != "" && boundary == len(lines)-1 {
		return result, true
	}
	return "", true
}

// readCloserTail returns the newline-terminated records in the file's bounded
// tail, trimmed, with blank lines dropped, and false when the file cannot be
// read at all.
//
// It is the legacy closer read (LastCloser), which needs complete records only: a
// fragment ending at io.EOF is a partial write and is dropped rather than parsed.
// The scan itself lives in pkg/reapcloser, so the daemon and the sweep gate share
// one reader instead of each keeping its own.
func readCloserTail(path string) ([]string, bool) {
	tail, err := reapcloser.TailLines(path, reapcloser.WindowBytes)
	if err != nil {
		return nil, false
	}
	lines := tail.Lines
	if !tail.NewestComplete && len(lines) > 0 {
		lines = lines[1:]
	}
	out := make([]string, 0, len(lines))
	for i := len(lines) - 1; i >= 0; i-- {
		out = append(out, lines[i])
	}
	return out, true
}

// assistantText joins the text blocks of one encoded assistant record.
//
// A record with no text block yields "", which is what makes a tool-only last
// record produce no closer.
func assistantText(line string) string {
	return assistantTextBytes([]byte(line))
}

// assistantTextBytes is assistantText over a raw line, so a caller that already
// holds the line as bytes does not copy it into a string first.
func assistantTextBytes(line []byte) string {
	var record transcriptRecord
	if json.Unmarshal(line, &record) != nil {
		return ""
	}
	var body messageBody
	if json.Unmarshal(record.Message, &body) != nil {
		return ""
	}
	return messageBodyText(body)
}

// messageBodyText joins the text blocks of a decoded message body.
func messageBodyText(body messageBody) string {
	texts := make([]string, 0, len(body.Content))
	for _, block := range body.Content {
		if block.Type == "text" {
			texts = append(texts, block.Text)
		}
	}
	return strings.Join(texts, "\n")
}

// ClassifyParked turns a closer's last `⏰ Ends:` declaration into exactly one
// wait class.
//
// A closer with no `⏰ Ends:` line is a park only when inferredPRWait accepts its
// `⏰ Next:` line; otherwise the returned bool is false. A declaration that names something
// this build cannot address safely falls through to ParkedUntil with a nil
// Deadline, so nothing out of range ever reaches a command or a dial.
func ClassifyParked(closer string) (ParkedDeclaration, bool) {
	text, ok := parkedDeclarationText(closer)
	if !ok {
		return inferredPRWait(closer)
	}
	declaration := ParkedDeclaration{Class: ParkedUntil, Text: text}
	if parkedCardPattern.MatchString(text) {
		declaration.Class = ParkedOnCard
		declaration.CardIDs = parkedCardIDs(text)
		return declaration, true
	}
	refs, bare := parkedPRRefs(text)
	if bare {
		declaration.Class = ParkedOnPR
		declaration.PR = refs[0]
		declaration.OtherPRs = refs[1:]
		return declaration, true
	}
	// ⚠️ The clock is checked BEFORE the host, and the order is load-bearing: a
	// declaration naming both a clock and a host token must bound at the clock,
	// because a `parked-on-host` row is never released by MAX_AGE_S — classifying
	// it as a host would pin the row past the clock it named.
	if deadline := parkedDeadline(text); deadline != nil {
		declaration.Class = ParkedUntil
		declaration.Deadline = deadline
		return declaration, true
	}
	if host, port, ok := parkedHost(text); ok {
		declaration.Class = ParkedOnHost
		declaration.Host = host
		declaration.Port = port
		return declaration, true
	}
	// ⚠️ A reference recognised only by trimming its punctuation is checked LAST and
	// is bounded. Such a line used to fall through to an unprobeable parked-until,
	// released after MAX_AGE_S; an unbounded pull request park would turn that hour
	// into a permanent hold, and checking it earlier would override a named clock.
	if len(refs) > 0 {
		declaration.Class = ParkedOnPR
		declaration.PR = refs[0]
		declaration.OtherPRs = refs[1:]
		declaration.Bounded = true
	}
	return declaration, true
}

// parkedDeclarationText returns the trimmed remainder of the last line carrying
// the machine-wait marker, and false when no line carries one.
func parkedDeclarationText(closer string) (string, bool) {
	text := ""
	found := false
	for _, line := range strings.Split(closer, "\n") {
		index := strings.Index(line, machineWaitEnds)
		if index < 0 {
			continue
		}
		text = strings.TrimSpace(line[index+len(machineWaitEnds):])
		found = true
	}
	return text, found
}

// parkedCardIDs returns each distinct 32-hex attention card id the declaration
// names, in the order they appear.
//
// The closer names the card it waits on, not the session that posted it. A card
// posted by a manager session carries that manager's producer id, so a probe
// keyed on the row's own session id never finds it; the declared id is the join
// that holds regardless of which session posted the card.
func parkedCardIDs(text string) []string {
	matches := parkedCardIDPattern.FindAllString(text, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(matches))
	ids := make([]string, 0, len(matches))
	for _, match := range matches {
		if _, found := seen[match]; found {
			continue
		}
		seen[match] = struct{}{}
		ids = append(ids, match)
	}
	return ids
}

// closerStateIcons open a closer's state line.
var closerStateIcons = []string{"🟢", "🟡", "🔴", "🔵", "⚪"}

// inferredPRWait reads a pull request wait from a closer that declares no
// `⏰ Ends:`.
//
// Workers write the same wait on `⏰ Next:`. Left unparked, such a row is resumed
// with nothing to do until the resume cap holds it, and the review it waited for
// then does not release it. Three conditions keep a forward pointer from being
// mistaken for a wait: the closer's last state line reads 🟡 WAITING, its
// `👤 You:` line asks the operator for nothing, and the `⏰ Next:` line names a
// qualified pull request and no card.
func inferredPRWait(closer string) (ParkedDeclaration, bool) {
	if !strings.HasPrefix(closerStateLine(closer), machineWaitGlyph) {
		return ParkedDeclaration{}, false
	}
	you, next := closerLines(closer)
	if you != "" && !strings.HasPrefix(strings.ToLower(you), "nothing") {
		return ParkedDeclaration{}, false
	}
	if nextCardPattern.MatchString(next) {
		return ParkedDeclaration{}, false
	}
	refs, _ := parkedPRRefs(next)
	if len(refs) == 0 {
		return ParkedDeclaration{}, false
	}
	return ParkedDeclaration{
		Class:    ParkedOnPR,
		Text:     next,
		PR:       refs[0],
		OtherPRs: refs[1:],
		Bounded:  true,
	}, true
}

// closerStateLine returns the last line that opens with a state icon, or "".
func closerStateLine(closer string) string {
	state := ""
	for _, line := range strings.Split(closer, "\n") {
		line = strings.TrimSpace(line)
		for _, icon := range closerStateIcons {
			if strings.HasPrefix(line, icon) {
				state = line
				break
			}
		}
	}
	return state
}

// parkedPRTokenTrim is the Markdown and punctuation a reference may be wrapped
// in. It must never contain `-`: trimming one would turn a rejected flag-shaped
// token into an accepted owner.
const parkedPRTokenTrim = "`*()[].,;:"

// nextCardPattern matches a card, or several, on a `⏰ Next:` line.
var nextCardPattern = regexp.MustCompile(`(?i)\bcards?\b`)

// parkedPRRefs returns each distinct owner/repo#number token. bare reports that
// at least one stands alone, without punctuation around it; the first bare one
// then leads, so a decorated reference never displaces it.
func parkedPRRefs(text string) (refs []PullRequestRef, bare bool) {
	seen := map[PullRequestRef]struct{}{}
	for _, token := range strings.Fields(text) {
		trimmed := strings.Trim(token, parkedPRTokenTrim)
		match := parkedPRPattern.FindStringSubmatch(trimmed)
		if match == nil {
			continue
		}
		number, err := strconv.Atoi(match[3])
		if err != nil {
			continue
		}
		ref := PullRequestRef{Owner: match[1], Repo: match[2], Number: number}
		if _, found := seen[ref]; !found {
			seen[ref] = struct{}{}
			refs = append(refs, ref)
		}
		if trimmed == token && !bare {
			bare = true
			refs = leadWith(refs, ref)
		}
	}
	return refs, bare
}

// leadWith moves ref to the front, keeping the order of the others.
func leadWith(refs []PullRequestRef, ref PullRequestRef) []PullRequestRef {
	out := make([]PullRequestRef, 0, len(refs))
	out = append(out, ref)
	for _, other := range refs {
		if other != ref {
			out = append(out, other)
		}
	}
	return out
}

// parkedHost returns the first host token, defaulting the port to 22 when the
// token carries no port. A bare word, a token with more than one colon, and a
// dotted token that is not four valid octets are all rejected.
func parkedHost(text string) (string, int, bool) {
	for _, token := range strings.Fields(text) {
		if match := parkedHostPortPattern.FindStringSubmatch(token); match != nil {
			// ⚠️ A dotted-numeric name must pass the SAME octet range check the bare
			// IPv4 form does. Without it `999.1.1.1:80` classifies as parked-on-host,
			// which is never released by MAX_AGE_S — so the row is pinned forever
			// instead of falling through to parked-until. The name pattern accepts it
			// because it contains dots. Measured 2026-11-18 by the PR reviewer.
			if ipv4 := parkedIPv4Pattern.FindStringSubmatch(match[1]); ipv4 != nil &&
				!octetsValid(ipv4[1:]) {
				continue
			}
			port, err := strconv.Atoi(match[2])
			if err == nil && port >= 1 && port <= 65535 {
				return match[1], port, true
			}
			continue
		}
		if match := parkedIPv4Pattern.FindStringSubmatch(token); match != nil {
			if octetsValid(match[1:]) {
				return token, 22, true
			}
		}
	}
	return "", 0, false
}

// octetsValid reports whether every IPv4 octet parses and is 0-255.
func octetsValid(octets []string) bool {
	for _, octet := range octets {
		value, err := strconv.Atoi(octet)
		if err != nil || value < 0 || value > 255 {
			return false
		}
	}
	return true
}

// parkedDeadline returns the first token that parses as a clock, or nil when no
// token names one.
//
// ⚠️ `2006-01-02T15:04` is accepted alongside RFC3339 because the live
// declarations write that shape — `2026-11-18T14:30` parsed as neither RFC3339
// nor a bare date, so it fell to the MAX_AGE_S expiry instead of the clock it
// named. Measured 2026-11-18 in review.
//
// There is deliberately no `"2006-01-02 15:04"` layout: the token comes from
// strings.Fields, which never yields a space-containing token, so such a layout
// could never match.
func parkedDeadline(text string) *time.Time {
	layouts := []string{time.RFC3339, "2006-01-02T15:04", "2006-01-02"}
	for _, token := range strings.Fields(text) {
		for _, layout := range layouts {
			if deadline, err := time.ParseInLocation(layout, token, time.Local); err == nil {
				return &deadline
			}
		}
	}
	return nil
}
