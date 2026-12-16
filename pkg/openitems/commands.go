// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package openitems

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

// cloneOrdered makes a shallow copy preserving key order.
func cloneOrdered(source *ordered) *ordered {
	copy := newOrdered()
	for _, key := range source.Keys() {
		copy.Set(key, source.Get(key))
	}
	return copy
}

// optionalAny maps an optional flag to the JSON value Python would hold.
func optionalAny(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}

// uuidHex8 is `uuid.uuid4().hex[:8]`.
func uuidHex8() string {
	buffer := make([]byte, 4)
	if _, err := rand.Read(buffer); err != nil {
		return fmt.Sprintf("%08x", time.Now().UnixNano()&0xffffffff)
	}
	return hex.EncodeToString(buffer)
}

var addSpecs = []optionSpec{
	{name: "--kind", kind: optionValue, required: true,
		choices: []string{"asked-of-me", "asked-of-you", "pushed"}},
	{name: "--text", kind: optionValue, required: true},
	{name: "--task", kind: optionValue},
	{name: "--resolves-on", kind: optionValue},
	{name: "--held-in-pane", kind: optionValue},
	{name: "--option", kind: optionAppend},
	{name: "--recommend", kind: optionValue},
}

var setSpecs = []optionSpec{
	{name: "--id", kind: optionValue, required: true},
	{name: "--task", kind: optionValue, required: true},
	{name: "--resolves-on", kind: optionValue},
}

var answerSpecs = []optionSpec{
	{name: "--id", kind: optionValue, required: true},
	{name: "--answer", kind: optionValue, required: true},
}

var noteSpecs = []optionSpec{
	{name: "--id", kind: optionValue, required: true},
	{name: "--text", kind: optionValue, required: true},
}

var withdrawSpecs = []optionSpec{
	{name: "--id", kind: optionValue, required: true},
	{name: "--reason", kind: optionValue, required: true},
}

var closeSpecs = []optionSpec{
	{name: "--id", kind: optionValue, required: true},
	{name: "--evidence", kind: optionValue, required: true},
}

var listSpecs = []optionSpec{
	{name: "--state", kind: optionValue, choices: []string{"all", "open", "closed"}},
	{name: "--include-closed", kind: optionFlag},
	{name: "--format", kind: optionValue, choices: []string{"text", "json"}},
}

var optionsSpecs = []optionSpec{
	{name: "--id", kind: optionValue, required: true},
	{name: "--option", kind: optionAppend, required: true},
	{name: "--recommend", kind: optionValue},
}

var cardAnswerSpecs = []optionSpec{
	{name: "--item-id", kind: optionValue, required: true},
	{name: "--text", kind: optionValue, required: true},
}

func exitMessage(errOut io.Writer, message string) int {
	fmt.Fprintln(errOut, message)
	return 1
}

func runAdd(globals globalArgs, out, errOut io.Writer) int {
	flags, code, ok := parseSub("add", globals.rest, addSpecs, out, errOut)
	if !ok {
		return code
	}
	sid, code, ok := sessionID(globals, errOut)
	if !ok {
		return code
	}
	kind := flags.str("--kind")
	text := flags.str("--text")
	held := flags.ptr("--held-in-pane")
	if code, ok := validateAdd(kind, text, held, errOut); !ok {
		return code
	}
	doc, err := loadLedger(globals.ctx, sid, nowString)
	if err != nil {
		return exitMessage(errOut, err.Error())
	}
	dirs := taskDirsFor(globals.ctx, globals.tasksDir)
	task := flags.ptr("--task")
	item, taskPath := buildAddItem(flags, kind, text, held, sid, dirs, task)
	id := strOf(item.Get("id"))
	items := itemsOf(doc)
	items = append(items, item)
	doc.Set("items", items)
	if err := saveLedger(doc, nowString); err != nil {
		return exitMessage(errOut, err.Error())
	}
	fmt.Fprintf(out, "added %s [%s] %s\n", id, kind, text)
	var taskValue any
	if task != nil {
		taskValue = *task
	}
	warnUnresolvableTask(taskValue, taskPath, dirs, errOut)
	if kind == "asked-of-you" {
		posted := postCard(globals.ctx, item, sid, errOut)
		if posted != nil {
			item.Set("card_item_id", *posted)
			if err := saveLedger(doc, nowString); err != nil {
				return exitMessage(errOut, err.Error())
			}
			fmt.Fprintf(out, "card %s posted for entry %s\n", *posted, id)
		} else {
			warnNoCard(item, errOut)
		}
	}
	return 0
}

func buildAddItem(
	flags *parsedFlags,
	kind, text string,
	held *string,
	sid string,
	dirs []string,
	task *string,
) (*ordered, any) {
	item := newOrdered()
	id := uuidHex8()
	item.Set("id", id)
	item.Set("kind", kind)
	item.Set("text", text)
	item.Set("created_at", nowString())
	var resolvesOn any
	if requested := flags.ptr("--resolves-on"); requested != nil && *requested != "" {
		resolvesOn = *requested
	} else if kind == "asked-of-you" {
		resolvesOn = "the operator's explicit answer"
	} else {
		resolvesOn = nil
	}
	item.Set("resolves_on", resolvesOn)
	item.Set("task", optionalAny(task))
	var taskPath any
	if task != nil && *task != "" {
		if resolved := resolveTask(*task, dirs, OsExists); resolved != "" {
			taskPath = resolved
		}
	}
	item.Set("task_path", taskPath)
	item.Set("held_in_pane", optionalAny(held))
	if kind == "asked-of-you" {
		item.Set("origin_pane", currentPane())
		item.Set("origin_session", sid)
	} else {
		item.Set("origin_pane", nil)
		item.Set("origin_session", nil)
	}
	item.Set("state", "open")
	item.Set("answer", nil)
	item.Set("answered_at", nil)
	item.Set("note", nil)
	item.Set("noted_at", nil)
	item.Set("closed_at", nil)
	item.Set("closed_evidence", nil)
	item.Set("card_item_id", nil)
	if kind == "asked-of-you" {
		item.Set("card_options", append([]string{}, flags.list("--option")...))
		item.Set("card_recommend", optionalAny(flags.ptr("--recommend")))
	} else {
		item.Set("card_options", nil)
		item.Set("card_recommend", nil)
	}
	return item, taskPath
}

func validateAdd(kind, text string, held *string, errOut io.Writer) (int, bool) {
	if kind == "asked-of-you" && held != nil && *held != "" {
		return exitMessage(errOut, fmt.Sprintf(
			"error: an `asked-of-you` held in pane %s is not a ledger entry — nothing "+
				"written.\n"+
				"  Its only close path is `answer`, which needs THIS session to receive the\n"+
				"  operator's words. A gate in a worker's pane is released by the operator's\n"+
				"  own keystroke there, and a relay never releases a gate — so this session\n"+
				"  never receives them, and the entry would sit open forever.\n"+
				"  Surface the gate and hand over the pane instead, saying a direct go is\n"+
				"  needed — the jump link, never a relay:\n"+
				"    python3 ${CLAUDE_PLUGIN_ROOT}/scripts/jump-link.py %s\n"+
				"  Omit --held-in-pane for a question this session CAN receive the answer to:\n"+
				"  a relayable non-gate question, or a headless worker's gate answered over\n"+
				"  the supervisor's permission channel. Those close normally.",
			*held, *held)), false
	}
	if kind == "pushed" && tickSummaryRE.MatchString(tickSummaryText(text)) {
		return exitMessage(errOut,
			"error: a manager-loop tick summary is not a `pushed` entry — nothing "+
				"written.\n"+
				"  `pushed` is for a task this manager filed or spawned on the operator's\n"+
				"  behalf, and it resolves when that task reads `status: completed`. A tick\n"+
				"  summary names no task, so that condition can never fire and the entry\n"+
				"  would sit open forever — indistinguishable from an ask still outstanding.\n"+
				"  The tick's record belongs in the sweep output, not in the ledger. If the\n"+
				"  tick DID file a task, add an entry whose text is that task:\n"+
				"    claude-wrapper open-items add --kind pushed \\\n"+
				"      --text \"<the task>\" --task \"<the task>\"\n"+
				"  An operator instruction that happens to quote a tick is `asked-of-me`,\n"+
				"  which this guard deliberately does not touch."), false
	}
	return 0, true
}

func runSet(globals globalArgs, out, errOut io.Writer) int {
	flags, code, ok := parseSub("set", globals.rest, setSpecs, out, errOut)
	if !ok {
		return code
	}
	sid, code, ok := sessionID(globals, errOut)
	if !ok {
		return code
	}
	doc, err := loadLedger(globals.ctx, sid, nowString)
	if err != nil {
		return exitMessage(errOut, err.Error())
	}
	item, failure := findItem(doc, flags.str("--id"))
	if failure != "" {
		return exitMessage(errOut, failure)
	}
	itemID := strOf(item.Get("id"))
	if strOf(item.Get("state")) == "closed" {
		return exitMessage(errOut, fmt.Sprintf(
			"error: %s is already closed — nothing written.\n"+
				"  A closed entry is terminal, so its task is history rather than a resolution\n"+
				"  path: re-pointing it would rewrite the record of a decision already taken.",
			itemID))
	}
	if strOf(item.Get("kind")) == "asked-of-you" {
		return exitMessage(errOut, fmt.Sprintf(
			"error: an `asked-of-you` cannot take a task — nothing written.\n"+
				"  This kind resolves on the operator's ANSWER and makes no file claim, so a\n"+
				"  task named on it is not a resolution path, and naming one would render\n"+
				"  `⚠️ UNRESOLVABLE` on a question the answer resolves.\n"+
				"  Record the link with `note` instead:  note --id %s --text \"<the link>\"",
			itemID))
	}
	task := flags.str("--task")
	if strings.TrimSpace(task) == "" {
		return exitMessage(errOut,
			"error: set --task needs a non-empty value — nothing written.\n"+
				"  An empty task names nothing, so the entry would carry no resolution path.")
	}
	if requested := flags.ptr("--resolves-on"); requested != nil &&
		strings.TrimSpace(*requested) == "" {
		return exitMessage(errOut,
			"error: set --resolves-on needs a non-empty value — nothing written.\n"+
				"  An empty close condition is one nothing can check. Omit the flag to leave\n"+
				"  the entry's existing condition unchanged.")
	}
	dirs := taskDirsFor(globals.ctx, globals.tasksDir)
	previous := item.Get("task")
	item.Set("task", task)
	var taskPath any
	if resolved := resolveTask(task, dirs, OsExists); resolved != "" {
		taskPath = resolved
	}
	item.Set("task_path", taskPath)
	if requested := flags.ptr("--resolves-on"); requested != nil && *requested != "" {
		item.Set("resolves_on", *requested)
	}
	if err := saveLedger(doc, nowString); err != nil {
		return exitMessage(errOut, err.Error())
	}
	fmt.Fprintf(out, "set task on %s [%s]: %s\n", itemID, strOf(item.Get("kind")), task)
	if pythonTruthy(previous) && pythonStr(previous) != task {
		fmt.Fprintf(errOut,
			"⚠️  replaced task %s with %s on %s — the prior title is not recorded\n",
			pythonRepr(pythonStr(previous)), pythonRepr(task), itemID)
	}
	warnUnresolvableTask(task, taskPath, dirs, errOut)
	return 0
}

func runOptions(globals globalArgs, out, errOut io.Writer) int {
	flags, code, ok := parseSub("options", globals.rest, optionsSpecs, out, errOut)
	if !ok {
		return code
	}
	options := flags.list("--option")
	if len(options) < minCardOptions {
		return exitMessage(errOut, fmt.Sprintf(
			"error: %d option(s) is fewer than a card may carry (%d) — nothing written.\n"+
				"  A card with one option, or none, is a notification wearing a question's\n"+
				"  shape: the operator cannot answer it, so the entry would stay open forever\n"+
				"  while looking asked. If the ask genuinely has one outcome, it is not a\n"+
				"  question for this ledger — record it as `asked-of-me` instead.",
			len(options), minCardOptions))
	}
	sid, code, ok := sessionID(globals, errOut)
	if !ok {
		return code
	}
	doc, err := loadLedger(globals.ctx, sid, nowString)
	if err != nil {
		return exitMessage(errOut, err.Error())
	}
	item, failure := findItem(doc, flags.str("--id"))
	if failure != "" {
		return exitMessage(errOut, failure)
	}
	if strOf(item.Get("kind")) != "asked-of-you" {
		return exitMessage(errOut, fmt.Sprintf(
			"error: entry %s is `%s`, not `asked-of-you` — nothing written.\n"+
				"  Only an `asked-of-you` resolves on the operator's answer, so only it can\n"+
				"  be carried by a board card; the other kinds close on their task file.",
			strOf(item.Get("id")), strOf(item.Get("kind"))))
	}
	item.Set("card_options", append([]string{}, options...))
	item.Set("card_recommend", optionalAny(flags.ptr("--recommend")))
	if err := saveLedger(doc, nowString); err != nil {
		return exitMessage(errOut, err.Error())
	}
	posted := postCard(globals.ctx, item, sid, errOut)
	if posted != nil {
		item.Set("card_item_id", *posted)
		if err := saveLedger(doc, nowString); err != nil {
			return exitMessage(errOut, err.Error())
		}
		fmt.Fprintf(out, "options recorded on %s; card %s posted\n", strOf(item.Get("id")), *posted)
	} else {
		fmt.Fprintf(out, "options recorded on %s\n", strOf(item.Get("id")))
		warnNoCard(item, errOut)
	}
	return 0
}

func runCardAnswer(globals globalArgs, out, errOut io.Writer) int {
	flags, code, ok := parseSub("card-answer", globals.rest, cardAnswerSpecs, out, errOut)
	if !ok {
		return code
	}
	sid, code, ok := sessionID(globals, errOut)
	if !ok {
		return code
	}
	doc, err := loadLedger(globals.ctx, sid, nowString)
	if err != nil {
		return exitMessage(errOut, err.Error())
	}
	itemID := flags.str("--item-id")
	text := flags.str("--text")
	matches := []*ordered{}
	for _, item := range itemsOf(doc) {
		if value := item.Get("card_item_id"); value != nil && pythonStr(value) == itemID {
			matches = append(matches, item)
		}
	}
	if len(matches) == 0 {
		return exitMessage(errOut, fmt.Sprintf(
			"error: no entry in session %s carries card %s — nothing written.\n"+
				"  Either the card belongs to another session's ledger (the link is per\n"+
				"  ledger), or its entry predates the link and has not been backfilled:\n"+
				"    claude-wrapper open-items card-sync\n"+
				"  If the card is genuinely not this session's, it was posted by another\n"+
				"  session and only that session can close its own entry.",
			firstChars(sid, 8), itemID))
	}
	if len(matches) > 1 {
		ids := make([]string, len(matches))
		for index, item := range matches {
			ids[index] = strOf(item.Get("id"))
		}
		sort.Strings(ids)
		return exitMessage(errOut, fmt.Sprintf(
			"error: %d entries in session %s carry card %s — nothing written.\n"+
				"  One card belongs to one entry, so this is a ledger defect rather than a\n"+
				"  caller error. Closing the first would leave the others open against a card\n"+
				"  that is already answered:\n    %s\n"+
				"  Inspect with `list --state all --include-closed` and repair by hand.",
			len(matches), firstChars(sid, 8), itemID, strings.Join(ids, "\n    ")))
	}
	item := matches[0]
	if strOf(item.Get("state")) == "closed" {
		evidence := "(none recorded)"
		if pythonTruthy(item.Get("closed_evidence")) {
			evidence = pythonStr(item.Get("closed_evidence"))
		}
		return exitMessage(errOut, fmt.Sprintf(
			"error: entry %s is already closed — nothing written.\n"+
				"  Closing it again would replace its recorded close evidence with a new\n"+
				"  claim, which a later reader cannot distinguish from the original. A\n"+
				"  replayed `ANSWERED %s` is the usual cause; the entry is already resolved.\n"+
				"  Current evidence: %s",
			strOf(item.Get("id")), itemID, evidence))
	}
	stamp := nowString()
	item.Set("answer", text)
	item.Set("answered_at", stamp)
	item.Set("state", "closed")
	item.Set("closed_at", stamp)
	item.Set("closed_evidence", fmt.Sprintf("operator answered on card %s: %s", itemID, text))
	if err := saveLedger(doc, nowString); err != nil {
		return exitMessage(errOut, err.Error())
	}
	fmt.Fprintf(out, "answered + closed %s on card %s: %s\n",
		strOf(item.Get("id")), itemID, text)
	return 0
}

type postedRow struct{ entryID, itemID string }

type closedRow struct{ entryID, itemID, content string }

func syncAskedCards(
	globals globalArgs,
	doc *ordered,
	sid string,
	errOut io.Writer,
) ([]*ordered, []postedRow, []closedRow, []*ordered) {
	asked := []*ordered{}
	for _, item := range itemsOf(doc) {
		if strOf(item.Get("kind")) == "asked-of-you" && strOf(item.Get("state")) == "open" {
			asked = append(asked, item)
		}
	}
	posted := []postedRow{}
	reported := []*ordered{}
	closed := []closedRow{}
	for _, item := range asked {
		entryID := strOf(item.Get("id"))
		if !pythonTruthy(item.Get("card_item_id")) {
			if len(listStrings(item.Get("card_options"))) < minCardOptions {
				reported = append(reported, item)
				continue
			}
			got := postCard(globals.ctx, item, sid, errOut)
			if got != nil {
				item.Set("card_item_id", *got)
				posted = append(posted, postedRow{entryID: entryID, itemID: *got})
			} else {
				reported = append(reported, item)
			}
			continue
		}
		cardID := strOf(item.Get("card_item_id"))
		state, content := pollCard(globals.ctx, cardID, errOut)
		if state != "answered" {
			continue
		}
		stamp := nowString()
		item.Set("answer", content)
		item.Set("answered_at", stamp)
		item.Set("state", "closed")
		item.Set("closed_at", stamp)
		item.Set("closed_evidence", fmt.Sprintf("operator answered on card %s: %s", cardID, content))
		closed = append(closed, closedRow{entryID: entryID, itemID: cardID, content: content})
	}
	return asked, posted, closed, reported
}

func runCardSync(globals globalArgs, out, errOut io.Writer) int {
	flags, code, ok := parseSub("card-sync", globals.rest, nil, out, errOut)
	if !ok {
		return code
	}
	_ = flags
	sid, code, ok := sessionID(globals, errOut)
	if !ok {
		return code
	}
	doc, err := loadLedger(globals.ctx, sid, nowString)
	if err != nil {
		return exitMessage(errOut, err.Error())
	}
	asked, posted, closed, reported := syncAskedCards(globals, doc, sid, errOut)
	if len(posted) > 0 || len(closed) > 0 {
		if err := saveLedger(doc, nowString); err != nil {
			return exitMessage(errOut, err.Error())
		}
	}
	for _, row := range posted {
		fmt.Fprintf(out, "posted card %s for entry %s\n", row.itemID, row.entryID)
	}
	for _, row := range closed {
		fmt.Fprintf(out, "closed %s on card %s: %s\n", row.entryID, row.itemID, row.content)
	}
	if len(reported) > 0 {
		entryWord := "entries"
		carr := "y"
		if len(reported) == 1 {
			entryWord = "entry"
			carr = "ies"
		}
		fmt.Fprintf(errOut,
			"%d open `asked-of-you` %s carr%s no board card and no option set — each needs "+
				"its own options before it can be posted (see `options`):\n",
			len(reported), entryWord, carr)
		for _, item := range reported {
			fmt.Fprintf(errOut, "    %s  %s\n", strOf(item.Get("id")),
				firstRunes(strOf(item.Get("text")), 100))
		}
	}
	fmt.Fprintf(out,
		"card-sync: %d open asked-of-you · %d posted · %d closed · %d needing options\n",
		len(asked), len(posted), len(closed), len(reported))
	return 0
}

func firstRunes(value string, n int) string {
	runes := []rune(value)
	if len(runes) <= n {
		return value
	}
	return string(runes[:n])
}

func runAnswer(globals globalArgs, out, errOut io.Writer) int {
	flags, code, ok := parseSub("answer", globals.rest, answerSpecs, out, errOut)
	if !ok {
		return code
	}
	sid, code, ok := sessionID(globals, errOut)
	if !ok {
		return code
	}
	doc, err := loadLedger(globals.ctx, sid, nowString)
	if err != nil {
		return exitMessage(errOut, err.Error())
	}
	item, failure := findItem(doc, flags.str("--id"))
	if failure != "" {
		return exitMessage(errOut, failure)
	}
	stamp := nowString()
	answer := flags.str("--answer")
	itemID := strOf(item.Get("id"))
	if strOf(item.Get("kind")) == "asked-of-you" {
		item.Set("answer", answer)
		item.Set("answered_at", stamp)
		item.Set("state", "closed")
		item.Set("closed_at", stamp)
		item.Set("closed_evidence", "operator answered in session: "+answer)
		fmt.Fprintf(out, "answered + closed %s: %s\n", itemID, answer)
	} else {
		item.Set("note", answer)
		item.Set("noted_at", stamp)
		item.Set("state", "open")
		fmt.Fprintf(out, "noted on %s: %s (still open — %s resolves on its task reading status: completed)\n",
			itemID, answer, strOf(item.Get("kind")))
	}
	if err := saveLedger(doc, nowString); err != nil {
		return exitMessage(errOut, err.Error())
	}
	return 0
}

func runNote(globals globalArgs, out, errOut io.Writer) int {
	flags, code, ok := parseSub("note", globals.rest, noteSpecs, out, errOut)
	if !ok {
		return code
	}
	sid, code, ok := sessionID(globals, errOut)
	if !ok {
		return code
	}
	doc, err := loadLedger(globals.ctx, sid, nowString)
	if err != nil {
		return exitMessage(errOut, err.Error())
	}
	item, failure := findItem(doc, flags.str("--id"))
	if failure != "" {
		return exitMessage(errOut, failure)
	}
	text := flags.str("--text")
	item.Set("note", text)
	item.Set("noted_at", nowString())
	if err := saveLedger(doc, nowString); err != nil {
		return exitMessage(errOut, err.Error())
	}
	fmt.Fprintf(out, "noted on %s: %s (still %s — nothing about a note resolves an entry)\n",
		strOf(item.Get("id")), text, strOf(item.Get("state")))
	return 0
}

func runWithdraw(globals globalArgs, out, errOut io.Writer) int {
	flags, code, ok := parseSub("withdraw", globals.rest, withdrawSpecs, out, errOut)
	if !ok {
		return code
	}
	sid, code, ok := sessionID(globals, errOut)
	if !ok {
		return code
	}
	doc, err := loadLedger(globals.ctx, sid, nowString)
	if err != nil {
		return exitMessage(errOut, err.Error())
	}
	rawID := flags.str("--id")
	item, failure := findItem(doc, rawID)
	if failure != "" {
		return exitMessage(errOut, failure)
	}
	if strOf(item.Get("kind")) == "asked-of-you" {
		return exitMessage(errOut, fmt.Sprintf(
			"error: an `asked-of-you` cannot be withdrawn — nothing written.\n"+
				"  Its only close path is `answer`, because the operator replying to a\n"+
				"  question is the fact that resolves it; a withdrawal would record an\n"+
				"  operator act on a question they may never have seen.\n"+
				"  If the operator answered it:  answer --id %s --answer \"<their words>\"\n"+
				"  If it was filed in error:     close  --id %s --evidence \"<on-disk fact>\"",
			rawID, rawID))
	}
	if strOf(item.Get("state")) == "closed" {
		evidence := "(none recorded)"
		if pythonTruthy(item.Get("closed_evidence")) {
			evidence = pythonStr(item.Get("closed_evidence"))
		}
		return exitMessage(errOut, fmt.Sprintf(
			"error: %s is already closed — nothing written.\n"+
				"  Its close record is on disk: %s\n"+
				"  Overwriting it would record a resolved ask as one that was never real, and\n"+
				"  `withdrawn_at` is the only field that tells the two apart.\n"+
				"  A close you believe is wrong is corrected by a new entry, not by re-closing\n"+
				"  this one.",
			strOf(item.Get("id")), evidence))
	}
	reason := flags.str("--reason")
	if strings.TrimSpace(reason) == "" {
		return exitMessage(errOut,
			"error: withdraw needs a non-empty --reason — nothing written.\n"+
				"  The recorded evidence is 'operator withdrew it: <reason>', so a blank reason\n"+
				"  records a withdrawal the operator never voiced.")
	}
	stamp := nowString()
	item.Set("state", "closed")
	item.Set("closed_at", stamp)
	item.Set("closed_evidence", "operator withdrew it: "+reason)
	item.Set("withdrawn_at", stamp)
	if err := saveLedger(doc, nowString); err != nil {
		return exitMessage(errOut, err.Error())
	}
	fmt.Fprintf(out, "withdrew %s [%s] — operator withdrew it: %s\n",
		strOf(item.Get("id")), strOf(item.Get("kind")), reason)
	return 0
}

func runClose(globals globalArgs, out, errOut io.Writer) int {
	flags, code, ok := parseSub("close", globals.rest, closeSpecs, out, errOut)
	if !ok {
		return code
	}
	sid, code, ok := sessionID(globals, errOut)
	if !ok {
		return code
	}
	doc, err := loadLedger(globals.ctx, sid, nowString)
	if err != nil {
		return exitMessage(errOut, err.Error())
	}
	item, failure := findItem(doc, flags.str("--id"))
	if failure != "" {
		return exitMessage(errOut, failure)
	}
	evidence := flags.str("--evidence")
	if evidence == "" {
		return exitMessage(errOut,
			"error: close needs --evidence (rule 6: entries close on evidence only)")
	}
	item.Set("state", "closed")
	item.Set("closed_at", nowString())
	item.Set("closed_evidence", evidence)
	if err := saveLedger(doc, nowString); err != nil {
		return exitMessage(errOut, err.Error())
	}
	fmt.Fprintf(out, "closed %s — evidence: %s\n", strOf(item.Get("id")), evidence)
	return 0
}

// filterItems applies the list/classify state filter.
func filterItems(items []*ordered, state string, includeClosed bool) []*ordered {
	filtered := []*ordered{}
	for _, item := range items {
		current := strOf(item.Get("state"))
		if state != "all" {
			if current == state {
				filtered = append(filtered, item)
			}
			continue
		}
		if includeClosed || current != "closed" {
			filtered = append(filtered, item)
		}
	}
	return filtered
}

func runList(globals globalArgs, out, errOut io.Writer) int {
	flags, code, ok := parseSub("list", globals.rest, listSpecs, out, errOut)
	if !ok {
		return code
	}
	sid, code, ok := sessionID(globals, errOut)
	if !ok {
		return code
	}
	doc, err := loadLedger(globals.ctx, sid, nowString)
	if err != nil {
		return exitMessage(errOut, err.Error())
	}
	dirs := taskDirsFor(globals.ctx, globals.tasksDir)
	for _, warning := range forkedFrom(globals.ctx, sid, doc) {
		fmt.Fprintf(errOut, "⚠️  FORKED LEDGER: %s\n", warning)
	}
	state := flags.str("--state")
	if state == "" {
		state = "all"
	}
	format := flags.str("--format")
	if format == "" {
		format = "text"
	}
	items := filterItems(itemsOf(doc), state, flags.flag("--include-closed"))
	if format == "json" {
		renderListJSON(out, sid, items, dirs)
		return 0
	}
	if len(items) == 0 {
		fmt.Fprintln(out, "(none open)")
		return 0
	}
	renderListText(out, items, dirs)
	return 0
}

func renderListJSON(out io.Writer, sid string, items []*ordered, dirs []string) {
	rendered := []*ordered{}
	for _, item := range items {
		taskState, path := TargetState(item.Map(), dirs, OsExists)
		row := cloneOrdered(item)
		row.Set("task_state", string(taskState))
		if path == "" {
			row.Set("task_path", nil)
		} else {
			row.Set("task_path", path)
		}
		rendered = append(rendered, row)
	}
	payload := newOrdered()
	payload.Set("session_id", sid)
	payload.Set("items", rendered)
	fmt.Fprintln(out, marshalPy(payload, 0))
}

func renderListText(out io.Writer, items []*ordered, dirs []string) {
	for _, item := range items {
		taskState, _ := TargetState(item.Map(), dirs, OsExists)
		marker := markerFor(item, taskState)
		fmt.Fprintf(out, "- %s · %s · %s · %s%s\n",
			strOf(item.Get("kind")), strOf(item.Get("text")),
			strOf(item.Get("state")), age(item.Get("created_at")), marker)
		detail := []string{}
		if pythonTruthy(item.Get("task")) {
			detail = append(detail, fmt.Sprintf("task: %s%s",
				pythonStr(item.Get("task")), detailSuffix(taskState)))
		}
		if pythonTruthy(item.Get("resolves_on")) {
			detail = append(detail, "resolves on: "+pythonStr(item.Get("resolves_on")))
		}
		if pythonTruthy(item.Get("held_in_pane")) {
			detail = append(detail, "pane: "+pythonStr(item.Get("held_in_pane")))
		}
		if pythonTruthy(item.Get("answer")) {
			detail = append(detail, "answer: "+pythonStr(item.Get("answer")))
		}
		if pythonTruthy(item.Get("note")) {
			detail = append(detail, "note: "+pythonStr(item.Get("note")))
		}
		if len(detail) > 0 {
			fmt.Fprintf(out, "  (%s) %s\n", strOf(item.Get("id")), strings.Join(detail, " — "))
		} else {
			fmt.Fprintf(out, "  (%s)\n", strOf(item.Get("id")))
		}
	}
}

func runClassify(globals globalArgs, out, errOut io.Writer) int {
	flags, code, ok := parseSub("classify", globals.rest, listSpecs, out, errOut)
	if !ok {
		return code
	}
	sid, code, ok := sessionID(globals, errOut)
	if !ok {
		return code
	}
	doc, err := loadLedger(globals.ctx, sid, nowString)
	if err != nil {
		return exitMessage(errOut, err.Error())
	}
	panes, panesOK := livePanes(globals.ctx)
	state := flags.str("--state")
	if state == "" {
		state = "all"
	}
	format := flags.str("--format")
	if format == "" {
		format = "text"
	}
	items := filterItems(itemsOf(doc), state, flags.flag("--include-closed"))
	if format == "json" {
		rendered := []*ordered{}
		for _, item := range items {
			row := cloneOrdered(item)
			row.Set("origin_verdict", classifyOrigin(item, panes, panesOK))
			rendered = append(rendered, row)
		}
		payload := newOrdered()
		payload.Set("session_id", sid)
		payload.Set("panes_readable", panesOK)
		payload.Set("items", rendered)
		fmt.Fprintln(out, marshalPy(payload, 0))
		return 0
	}
	if len(items) == 0 {
		fmt.Fprintln(out, "(none)")
		return 0
	}
	for _, item := range items {
		verdict := classifyOrigin(item, panes, panesOK)
		origin := "(none)"
		if pythonTruthy(item.Get("origin_pane")) {
			origin = pythonStr(item.Get("origin_pane"))
		}
		fmt.Fprintf(out, "- %s · %s · %s · origin %s · %s\n",
			strOf(item.Get("id")), strOf(item.Get("kind")), strOf(item.Get("state")),
			origin, verdict)
	}
	if !panesOK {
		fmt.Fprintln(errOut,
			"⚠️  `wezterm cli list` unreadable — pane existence unknown; every verdict is "+
				"`unknown`.")
	}
	return 0
}
