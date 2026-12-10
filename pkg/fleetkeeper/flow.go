// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetkeeper

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// deathCorroborated is `(ok, why, retryable)` — ok only when every independent
// read agrees the session is gone. `session-liveness.py` ABSENT alone is NOT
// trusted (it read ABSENT for live sessions three times on 2026-11-06): no
// registry entry may carry the id and the transcript must be silent ResumeSettle
// seconds.
func (s *run) deathCorroborated(sid string, now float64) (bool, string, bool) {
	entries, err := os.ReadDir(s.cfg.SessionsDir)
	if err != nil {
		return false, fmt.Sprintf("the registry at %s could not be read", s.cfg.SessionsDir), true
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(s.cfg.SessionsDir, name))
		var rec any
		if err == nil {
			err = unmarshalAny(raw, &rec)
		}
		if err != nil {
			// Half-written — possibly this very session mid-rewrite. Never proof of absence.
			return false, fmt.Sprintf("registry entry %s could not be parsed", name), true
		}
		if fields, ok := rec.(map[string]any); ok && equal(fields["sessionId"], sid) {
			return false, fmt.Sprintf("registry entry %s still carries the session — it is alive", name), false
		}
	}
	projects, err := os.ReadDir(s.cfg.ProjectsDir)
	if err != nil {
		return false, fmt.Sprintf("the transcripts under %s could not be read", s.cfg.ProjectsDir), true
	}
	var newest float64
	found := false
	for _, project := range projects {
		path := filepath.Join(s.cfg.ProjectsDir, project.Name(), sid+".jsonl")
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		mtime := float64(info.ModTime().UnixNano()) / 1e9
		if !found || mtime > newest {
			newest, found = mtime, true
		}
	}
	if !found {
		return false, "no transcript found for the session, so its silence cannot be measured", false
	}
	quiet := now - newest
	if quiet < ResumeSettle {
		return false, fmt.Sprintf("the transcript was written %ds ago (< %ds)", int(quiet), ResumeSettle), true
	}
	return true, fmt.Sprintf("no registry entry, transcript silent %ds", int(quiet)), false
}

// restartOutcome runs one claude-wrapper restart call and splits the answer.
func (s *run) restartCall(args []string) (ExecResult, bool, error) {
	callCtx, cancel := context.WithTimeout(s.ctx, RestartTimeout)
	defer cancel()
	result, err := s.k.restart(callCtx, args...)
	if err != nil && errors.Is(err, context.DeadlineExceeded) {
		return result, true, nil
	}
	return result, false, err
}

func nonBlank(text string) []string {
	var lines []string
	for _, line := range pySplitlines(text) {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

func lastLine(text string) string {
	lines := pySplitlines(text)
	return lines[len(lines)-1]
}

// resumeAbsentSession resumes a DEAD fleet manager. The only resume this file
// holds; reached only from actOnAnswer.
func (s *run) resumeAbsentSession(sid string) (bool, string) {
	result, timedOut, err := s.restartCall([]string{
		"--restart-session", sid, "--restart-absent", "--restart-prompt", FreshPrompt,
	})
	if timedOut {
		return false, fmt.Sprintf("outcome UNKNOWN — the wrapper did not finish within "+
			"%d s, so a pane may have been spawned; check for one before starting it again",
			int(RestartTimeout/time.Second))
	}
	if err != nil {
		return false, fmt.Sprintf("could not run claude-wrapper, nothing was spawned: %v", err)
	}
	lines := nonBlank(result.Stdout)
	stderr := strings.TrimSpace(result.Stderr)
	if result.Code == 0 {
		if len(lines) > 0 {
			return true, lines[len(lines)-1]
		}
		return true, "resumed"
	}
	// A traceback has an empty stdout: report stderr's last line, never index an empty list.
	reason := "no output"
	if len(lines) > 0 {
		reason = lines[0]
	} else if stderr != "" {
		reason = lastLine(stderr)
	}
	return false, fmt.Sprintf("exit %d: %s", result.Code, reason)
}

// actOnAnswer runs the resume once for this card, only on `resume it`, only on a
// corroborated death. Every answer is used at most once: the consumed_item marker
// is written BEFORE the resume runs. The return is "" nothing ran / dropped, else
// "true"/"false" for the resume's own result (the caller ignores it, like Python).
func (s *run) actOnAnswer(sid, condition, item string, now float64) {
	episodes := s.loadEpisodes()
	ep := episodes[condition]
	if ep == nil {
		ep = record{}
	}
	if equal(ep["consumed_item"], item) {
		return
	}
	option, answered, hasAnswered := s.answerOf(item)
	if option != ResumeOption {
		return
	}
	// The bound runs from the STORE's answer time when it has one, else from first sight.
	seen, seenOK := number(ep["answer_seen_at"])
	if !equal(ep["answer_seen_item"], item) || !seenOK {
		if hasAnswered {
			seen = answered
		} else {
			seen = now
		}
		ep["answer_seen_at"], ep["answer_seen_item"] = seen, item
	}
	ok, why, retryable := s.deathCorroborated(sid, now)
	if !ok && retryable && now-seen < ResumeDeferMax {
		s.logLine(fmt.Sprintf("resume answered for %s, waiting — %s", short(sid), why), now)
		firstNotice := !equal(ep["held_noticed"], item)
		ep["held_noticed"] = item
		episodes[condition] = ep
		// Posted only once the marker that suppresses the NEXT post is on disk.
		if s.saveEpisodes(episodes) && firstNotice {
			s.notify("fleet-keeper-resume-held-"+item,
				fmt.Sprintf("You answered '%s' for the fleet manager (session %s). "+
					"Not run yet: %s. The keeper waits at most %d min from "+
					"your answer for that to clear, then drops it unrun.",
					ResumeOption, short(sid), why, ResumeDeferMax/60),
				[]string{"acknowledge"}, "")
		}
		return
	}
	ep["consumed_item"] = item
	episodes[condition] = ep
	if !s.saveEpisodes(episodes) {
		s.logLine(fmt.Sprintf("cannot persist the answer marker for %s; refusing to resume", short(sid)), now)
		return
	}
	if !ok {
		reason := why
		if retryable {
			reason = fmt.Sprintf("%s, still after %ds", why, int(now-seen))
		}
		s.logLine(fmt.Sprintf("resume answer for %s consumed UNRUN — %s", short(sid), reason), now)
		s.notify("fleet-keeper-resume-dropped-"+item,
			fmt.Sprintf("Your '%s' for the fleet manager (session %s) was NOT run and "+
				"is now used up: %s. If it is still dead, the next card asks again.",
				ResumeOption, short(sid), reason),
			[]string{"acknowledge"}, "")
		return
	}
	done, detail := s.resumeAbsentSession(sid)
	status := "FAILED"
	if done {
		status = "ok"
	}
	s.logLine(fmt.Sprintf("resume of %s on answer %s: %s — %s", short(sid), item, status, detail), now)
	payload := fmt.Sprintf("The resume you asked for did NOT complete for session %s: %s. "+
		"Nothing was killed.", short(sid), detail)
	if done {
		payload = fmt.Sprintf("Resumed the fleet manager (session %s) on your answer: %s. It must "+
			"re-arm its loop (/supervisor:fleet-loop) — a dead session's jobs died with it.",
			short(sid), detail)
	}
	s.notify("fleet-keeper-resumed-"+item, payload, []string{"acknowledge"}, "")
}

// restartFreshSession kills a LAPSED fleet manager and starts a fresh one. The
// only kill this file holds; reached only from actOnFreshAnswer.
func (s *run) restartFreshSession(sid string) (bool, string) {
	result, timedOut, err := s.restartCall([]string{
		"--restart-session", sid, "--restart-prompt", FreshPrompt,
		"--restart-reason", "lapse", "--restart-allow-busy",
	})
	if timedOut {
		return false, fmt.Sprintf("outcome UNKNOWN — the wrapper did not finish within "+
			"%d s, so the manager may be stopped and a pane "+
			"spawned; check before answering again", int(RestartTimeout/time.Second))
	}
	if err != nil {
		return false, fmt.Sprintf("could not run claude-wrapper, nothing was signalled: %v", err)
	}
	lines := nonBlank(result.Stdout)
	stderr := strings.TrimSpace(result.Stderr)
	if result.Code == 0 {
		if len(lines) > 0 {
			return true, strings.TrimSpace(lines[len(lines)-1])
		}
		return true, "restarted fresh"
	}
	// ⚠️ The ERROR line, never lines[0]: restart-worker prints a header first.
	var errorLines []string
	for _, line := range lines {
		if strings.HasPrefix(strings.TrimLeft(line, " \t"), "❌") {
			errorLines = append(errorLines, line)
		}
	}
	reason := "no output"
	switch {
	case len(errorLines) > 0:
		reason = errorLines[len(errorLines)-1]
	case len(lines) > 0:
		reason = lines[len(lines)-1]
	case stderr != "":
		reason = lastLine(stderr)
	}
	return false, fmt.Sprintf("exit %d: %s", result.Code, strings.TrimSpace(reason))
}

// actOnFreshAnswer runs `restart fresh` once for this lapse card, only on that
// answer.
func (s *run) actOnFreshAnswer(sid string, lapse record, now float64) {
	item, _ := lapse["reported"].(string)
	if item == "" || sid == "" || equal(lapse["fresh_consumed"], item) {
		return
	}
	option, _, _ := s.answerOf(item)
	if option != FreshOption {
		return
	}
	lapse["fresh_consumed"] = item
	// fresh_first_try is written in the SAME record: the ABSENT branch runs in a
	// later process and needs it to bound how long a restart may suppress the card.
	first, hasFirst := number(lapse["fresh_first_try"])
	if !hasFirst {
		first = now
		lapse["fresh_first_try"] = now
	}
	// fresh_sid stays unset until the restart SUCCEEDS.
	lapse["fresh_sid"] = nil
	if !s.saveLapse(lapse) {
		s.logLine(fmt.Sprintf("cannot persist the fresh-restart marker for %s; refusing to restart", short(sid)), now)
		return
	}
	done, detail := s.restartFreshSession(sid)
	if done {
		lapse["fresh_sid"] = sid
		s.saveLapse(lapse)
	}
	if !done && strings.Contains(detail, "busy-target") && now-first < ResumeDeferMax {
		// A mid-turn manager is refused, never killed. Re-arm the SAME answer for the
		// next tick rather than spend it, bounded like the resume's wait.
		lapse["fresh_consumed"] = nil
		s.saveLapse(lapse)
		s.logLine(fmt.Sprintf("fresh restart of %s waiting — manager mid-turn (%ds of %ds)",
			short(sid), int(now-first), ResumeDeferMax), now)
		return
	}
	status := "FAILED"
	if done {
		status = "ok"
	}
	s.logLine(fmt.Sprintf("fresh restart of %s on answer %s: %s — %s", short(sid), item, status, detail), now)
	payload := fmt.Sprintf("The fresh restart you asked for did NOT complete for session %s: %s. "+
		"If it was refused as busy, the manager was mid-turn and was not killed; the answer "+
		"is used up — answer the next lapse card again.", short(sid), detail)
	if done {
		payload = fmt.Sprintf("Restarted the fleet manager fresh on your answer (old session %s): %s. "+
			"The new session's first turn arms /supervisor:fleet-loop.", short(sid), detail)
	}
	s.notify("fleet-keeper-fresh-"+item, payload, []string{"acknowledge"}, "")
}

// raiseOnce posts ONE card per episode of condition (re-raised once per day of the
// episode) and returns the item id, or "" when none exists.
func (s *run) raiseOnce(condition, payload string, now float64, detail string, options []string) string {
	episodes := s.loadEpisodes()
	ep := episodes[condition]
	since := now
	if value, ok := number(ep["since"]); ok && len(ep) > 0 {
		since = value
	}
	epDay := int(math.Floor((now - since) / 86400))
	if len(ep) > 0 && truthy(ep["item"]) {
		stored := 0.0
		if value, ok := number(ep["day"]); ok {
			stored = value
		}
		if stored == float64(epDay) {
			item, _ := ep["item"].(string)
			return item
		}
	}
	item := s.notify(fmt.Sprintf("fleet-keeper-%s-%d-d%d", condition, int(since), epDay), payload, options, detail)
	updated := record{}
	for key, value := range ep {
		updated[key] = value
	}
	updated["since"], updated["day"] = since, epDay
	if item == "" {
		updated["item"] = nil
	} else {
		updated["item"] = item
	}
	episodes[condition] = updated
	if !s.saveEpisodes(episodes) {
		s.notify("fleet-keeper-state-unwritable-"+day(now),
			fmt.Sprintf("The fleet keeper cannot write %s, so it cannot remember which conditions "+
				"it already reported; it may repost them.", s.cfg.episodes()),
			[]string{"acknowledge"}, detail)
	}
	return item
}

// unclearable reports a lapse record that could not be cleared.
func (s *run) unclearable(now float64, detail string) int {
	item := s.notify("fleet-keeper-state-unclearable-"+day(now),
		fmt.Sprintf("The fleet keeper cannot clear its state (%s or %s). An old 'already "+
			"reported' marker there would make the NEXT fleet lapse or condition look already "+
			"handled, so it would never be reported.", s.cfg.lapse(), s.cfg.episodes()),
		[]string{"acknowledge"}, detail)
	s.report("cannot-tell", "cannot clear lapse state — reported"+card(item), now)
	return 1
}

// main is one tick.
func (s *run) main(ledger string, now float64) int {
	s.heartbeat(now)

	state, detail := s.verdict(ledger)

	if state == "ok" {
		recovered := s.loadLapse()
		if !removeFile(s.cfg.lapse()) || !removeFile(s.cfg.episodes()) {
			return s.unclearable(now, detail)
		}
		tail := ""
		if recovered != nil {
			since, _ := number(recovered["since"])
			tail = fmt.Sprintf("; the lapse since %s recovered", clock(since))
		}
		sentence := detail
		if sentence == "" {
			sentence = "the fleet round is inside its limit"
		}
		s.report("ok", sentence+tail, now)
		return 0
	}

	if state == "unknown" {
		item := s.raiseOnce("unknown", "The fleet keeper cannot read the digest ledger, so it cannot tell whether the "+
			"fleet round is running. It is NOT treating that as healthy.", now, detail, []string{"acknowledge"})
		s.report("cannot-tell", fmt.Sprintf("%s — reported, never treated as fine%s", detail, card(item)), now)
		return 1
	}

	// ---- stale ----
	stood := s.standDown()
	if stood == "STOPPED" {
		if !removeFile(s.cfg.lapse()) || !removeFile(s.cfg.episodes()) {
			return s.unclearable(now, detail)
		}
		s.report("stopped", "the fleet loop was stood down with /supervisor:stop — a deliberate "+
			"stop, not a lapse; left alone until it is re-armed", now)
		return 0
	}

	sid := s.fleetSession()
	live := ""
	if sid != "" {
		live = s.liveness(sid)
	}
	if live == "UNKNOWN" || live == "AMBIGUOUS" || live == "MALFORMED" {
		// An undecidable probe is never death — but it IS a fault, carded at once.
		s.raiseOnce("liveness-unknown", fmt.Sprintf("The fleet round is stale and the liveness probe for the fleet manager (session "+
			"%s) answers %s, so the keeper cannot tell whether the session is alive.", short(sid), live),
			now, detail, []string{"acknowledge"})
		s.logLine(fmt.Sprintf("liveness %s for %s — carded; lapse timing continues", live, short(sid)), now)
	}
	if live == "ABSENT" {
		freshLapse := s.loadLapse()
		if freshLapse == nil {
			freshLapse = record{}
		}
		freshAt, freshAtOK := number(freshLapse["fresh_first_try"])
		if truthy(freshLapse["fresh_consumed"]) &&
			equal(freshLapse["fresh_sid"], sid) &&
			freshAtOK && now-freshAt >= 0 && now-freshAt < ResumeDeferMax {
			s.report("pending",
				fmt.Sprintf("fleet manager was restarted fresh %ds ago on the "+
					"operator's answer; session %s is the one the keeper stopped, so its "+
					"ABSENT reading is not carded", int(now-freshAt), short(sid)), now)
			return 0
		}
		condition := "absent-" + short(sid)
		stopCaveat := ""
		if stood == "" {
			stopCaveat = " ⚠️ The keeper could not read whether the fleet was stood down on " +
				"purpose — if it was (/supervisor:stop), do not resume it."
		}
		item := s.raiseOnce(condition, fmt.Sprintf("The fleet manager (session %s) is ABSENT — the session is gone, not merely "+
			"lapsed. Nothing supervises the fleet until one is started. Answer "+
			"'%s' to have the keeper resume it once, after it confirms the death; it "+
			"never starts or restarts one on its own.%s", short(sid), ResumeOption, stopCaveat),
			now, detail, []string{ResumeOption, "acknowledge"})
		if item != "" {
			s.actOnAnswer(sid, condition, item, now)
		}
		s.report("dead", fmt.Sprintf("fleet manager %s is ABSENT — reported%s", short(sid), card(item)), now)
		return 1
	}

	lapse := s.loadLapse()
	if lapse != nil {
		if since, _ := number(lapse["since"]); since > now {
			// A start time in the future is clock skew; restart the timer.
			lapse = nil
		}
	}
	if lapse == nil {
		lapse = record{"since": now, "reported": nil}
		if !s.saveLapse(lapse) {
			item := s.notify("fleet-keeper-state-unwritable-"+day(now),
				fmt.Sprintf("The fleet keeper cannot write %s, so it cannot time a lapse: every tick "+
					"would start a fresh 40-minute timer and a real lapse would never be reported. "+
					"The fleet round is stale right now.", s.cfg.lapse()),
				[]string{"acknowledge"}, detail)
			s.report("cannot-tell", "cannot persist lapse state — reported"+card(item), now)
			return 1
		}
	}

	since, _ := number(lapse["since"])
	held := now - since
	if held < ReportAfter {
		s.report("pending",
			fmt.Sprintf("stale for %ds of the %ds that make a lapse — possibly a "+
				"slow but healthy round; not reported yet", int(held), ReportAfter), now)
		return 0
	}

	lapseDay := int(math.Floor(held / 86400))
	if reported, _ := lapse["reported"].(string); truthy(lapse["reported"]) {
		storedDay, _ := number(lapse["reported_day"])
		if storedDay == float64(lapseDay) {
			if live == "LIVE" {
				s.actOnFreshAnswer(sid, lapse, now)
			}
			s.report("reported",
				fmt.Sprintf("lapse since %s already reported%s; nothing more until it recovers",
					clock(since), card(reported)), now)
			return 1
		}
	}

	who := "no registered fleet manager"
	if sid != "" {
		who = "session " + short(sid)
	}
	fresh := sid != "" && live == "LIVE"
	caveat := ""
	if stood == "" {
		caveat = " ⚠️ The keeper could not read whether the fleet was stood down on purpose, so " +
			"this may be a deliberate /supervisor:stop."
	}
	body := fmt.Sprintf("The fleet round has been stale for %d min (%s). That is past the "+
		"longest healthy round measured, so this is a lapse, not a slow round. ", int(math.Floor(held/60)), who)
	options := []string{"acknowledge"}
	if fresh {
		body += fmt.Sprintf("Answer '%s' to have the keeper stop it and start a NEW fleet manager "+
			"(fresh context, first turn /supervisor:fleet-loop) once; it never does so on its own. ", FreshOption)
		options = []string{FreshOption, "acknowledge"}
	} else {
		body += "Check its tab and re-arm its loop (/supervisor:fleet-loop), or restart it deliberately. "
	}
	body += strings.TrimLeft(caveat, " \t\n\r\f\v")
	item := s.notify(fmt.Sprintf("fleet-keeper-lapse-%d-d%d", int(since), lapseDay), body, options, detail)
	note := ""
	if stood == "" {
		note = " (stop state unreadable)"
	}
	if item == "" {
		// The card could not be posted: fail loudly and leave the lapse unmarked so
		// the next tick retries.
		s.report("cannot-tell", fmt.Sprintf("stale for %ds — lapse NOT reported: notify failed, "+
			"will retry next tick%s", int(held), note), now)
		return 1
	}
	lapse["reported"] = item
	lapse["reported_day"] = lapseDay
	if !s.saveLapse(lapse) {
		note += " (reported-marker not persisted; next tick re-posts under the same key)"
	}
	s.report("reported", fmt.Sprintf("stale for %ds — lapse reported for %s%s%s", int(held), who, card(item), note), now)
	return 1
}

// heartbeat rewrites the keeper's heartbeat. Written FIRST, so a keeper that dies
// mid-tick is still distinguishable from one that never ran.
func (s *run) heartbeat(now float64) {
	if err := os.MkdirAll(s.cfg.StateDir, 0o755); err != nil {
		return
	}
	tmp := s.cfg.heartbeat() + ".tmp"
	if err := os.WriteFile(tmp, []byte(fmt.Sprintf("%.0f\n", now)), 0o644); err != nil {
		return
	}
	_ = os.Rename(tmp, s.cfg.heartbeat())
}
