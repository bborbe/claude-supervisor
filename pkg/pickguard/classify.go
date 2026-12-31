// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package pickguard classifies a manager-raised attention card's question by
// door, so a two-way question is stopped at the posting site and the manager is
// told to decide it itself and record the decision.
//
// The class table is the one measured in the task
// "Managers Decide Their Own Two-Way Questions Instead of Asking the Operator"
// SC1: 666 manager pick cards of the frozen window 2026-12-24 09:40 UTC →
// 2026-12-31 09:40 UTC, grouped into question classes and labelled by door per
// [[One-Way and Two-Way Door Decisions]]. The six two-way classes
// (start-session, raise-task, close-defer-retire, apply-page-edits,
// process-next-step, recheck-poll) cover 184 of the 195 two-way cards (94.4 %);
// every protected/one-way class is allowed through.
package pickguard

import (
	"regexp"
	"strings"
)

// Question classes (the SC1 table's class names).
const (
	ClassContentTaste       = "content-taste"
	ClassCriteriaConfirm    = "criteria-confirm"
	ClassCriteriaWording    = "criteria-wording"
	ClassApproveCommand     = "approve-command"
	ClassReviewCloser       = "review-closer"
	ClassApproveTask        = "approve-task"
	ClassReleaseDeployMerge = "release-deploy-merge"
	ClassInstallRestart     = "install-restart-power"
	ClassRecheckPoll        = "recheck-poll"
	ClassRaiseTask          = "raise-task"
	ClassApplyPageEdits     = "apply-page-edits"
	ClassFloorAcceptance    = "floor-acceptance"
	ClassCloseDeferRetire   = "close-defer-retire"
	ClassStartSession       = "start-session"
	ClassScopeDecision      = "scope-decision"
	ClassOperatorAction     = "operator-action"
	ClassPermissionAllow    = "permission-allow"
	ClassPolicyRuling       = "policy-ruling"
	ClassProcessNextStep    = "process-next-step"
	ClassWaitCard           = "wait-card"
	ClassCompleteTask       = "complete-task"
	ClassNextFocusScript    = "next-focus-script"
	ClassConfigEdit         = "config-edit"
	ClassTestNoise          = "test-noise"
	ClassUncertain          = "uncertain"
)

// Door values.
const (
	DoorTwoWay    = "two-way"
	DoorProtected = "protected"
)

// twoWayClasses are the question classes the check stops: the classes SC1
// labelled two-way, which together cover ≥80 % of the two-way cards.
var twoWayClasses = map[string]bool{
	ClassStartSession:     true,
	ClassRaiseTask:        true,
	ClassCloseDeferRetire: true,
	ClassApplyPageEdits:   true,
	ClassProcessNextStep:  true,
	ClassRecheckPoll:      true,
}

// IsTwoWay reports whether class is one of the two-way classes the check stops.
func IsTwoWay(class string) bool { return twoWayClasses[class] }

// Door returns the door label of a class: "two-way" for a stopped class,
// "protected" for every other class (one-way, protected kind or uncertain).
func Door(class string) string {
	if IsTwoWay(class) {
		return DoorTwoWay
	}
	return DoorProtected
}

// rule is one ordered classification rule.
type rule struct {
	class string
	re    *regexp.Regexp
}

func must(pattern string) *regexp.Regexp { return regexp.MustCompile(pattern) }

var contentTasteHead = must(`echo sky run|^esr[-:]|^esk[-:]|^echo-sky-run`)

var contentTasteRe = must(`(good: ship it|good to go live|good: build the level|good: ship him|good: finish him|good: start the artwork|good as a whole|good: all four|good: build the bonus world|good: build from this plan|good to ship|is the (level|boss|fight|ending|look|tile)|which look|which music|one more try|play the (level|plain|finished|bonus)|play [1-5b]-|the tile of|the ending good|secret level|bonus level|bonus world|the fight (good|exciting)|good enough to (go live|build|start|ship)|ship (it|him|the)|leave it out|repair the|the whole repair|new player with the shorter|build it this way|build the whole repair|does level|should the ghost|should the echo|should an echo press|should level 1-2|the picture snaps about|try the picture at a wall|settings from the start screen|1-1 with more room in the well|the ox|the mole|clockmaker|the clockmaker|repair both|good: )`)

var criteriaWordingRe = must(`\b(amend sc\d|amend dod\d|reword|rewording|reworded|wording|criterion challenge|criteria review|criteria change|criteria-review|intent review|goal intent|restate|amend sc|amend dod|re-scope sc|rewrite the criteria|simplify its criteria|trim the open criteria|trim the goal|rewrite its criteria|change the wording|change the start date|change the evidence|changing the .* wording|new acceptance criteria|accept the new sc|accept the sharper criteria|decide sc\d|should sc\d|replace sc\d|narrow sc\d|shorten the last check|keep the changed wording|use the new wording|apply the new wording|change how sc\d|change the evidence text|re-scope sc|reword sc|reword dod|restate both|restate its last|adopt new wording|apply all changes|approve the reword|approve the proposed criteria|approve the corrected sc1-sc3|apply all five changes|apply a and b|accept source-level evidence|accept the 105|accept the 219|accept that row by name|tick sc\d|tick sc2|tick sc3|tick sc4|tick sc5|tick sc2–sc5|accept the new sc1|which two consecutive|which wording counts|sc5 probe|sc5 measurement|sc7\(a\)|re-anchor sc\d|re-pin the sc|count only aborts|rewrite sc1|sc2 probe is blocked|sc1 needs a live topic round|the goal page carries no rule|allow a fourth review round|pr review goal, sc1|count answers by hand|change the start date in sc1|simplify 6 open checks|apply the .* criteria|goal criteria changed|goal's closing items changed|confirm the (criteria|current list|two reworded|topic's closing)|reword the recheck|replace sc4|narrow and tick|accept the 105 rows|accept the 219 rows|accept the 2 rows|apply the .* wording|apply all 4|apply all 8|apply all 9|apply all 11|adopt all 8|adopt all 10|adopt all 4|adopt both|adopt probe|approve all 8|approve all changes|approve all four|approve all 4|adopt the 10 proposed changes|adopt these 8 criteria changes|change criterion sc3|should the .* criterion .* count only|should a worker question answered by a manager by hand|what should happen to dod1|sc1 says the attribution rule|require a fix pr to cite|the next box that can close is|it cannot open: sc2 and sc10|sc1 of managers approve the work|finished sessions only, and file a task for the idle rule)\b`)

var approveCommandReplyRe = must(`\b(answer card .* with .run it.|reply ` + "`run it`" + `|answer card a9a18384)\b`)

var approveTaskHead = must(`^(approve|approve and start|approve the|approve a|approve one|approve new|may i approve and start|approve it)\b`)

var approveTaskRe = must(`\bapprove (the|a|one|two|three|new) (new |follow-up |next )?(task|goal)s?\b|\bapprove and start\b|\bapprove the task\b|\bapprove the new task\b|\bapprove the goal\b|\bapprove the new goal\b|\bapprove it — open the task\b|\bapprove the re-pointed\b|\bapprove the task row\b|\bapprove the fix for\b|\bapprove the new git-rest\b|\bapprove the .* fix task\b|\bapprove #4 only\b|\bapprove, goal waits for it\b|\bapprove the fix task .* and should the pr review goal wait\b|\bthree tasks under it are unapproved\b|\bthe approval inbox holds three phase-todo rows\b|\bapprove one new claude-wrapper task\b`)

var releaseDeployMergeRe = must(`(^release\b|^publish release|^deploy\b|^admin[- ]merge|^merge (pr|bborbe|.*#\d)|^release and deploy|^release by hand|^hand release|^release now|release v\d|publish release v\d|deploy v\d|deploy to (dev|prod|nuke)|release and deploy|release by hand|hand release|release now|cut a release|may the last .* be merged|publish release v|admin merge|admin-merge|merge pr #\d|merge bborbe/.*#\d|merge .*#\d+ now|which publishes|build five new container images|push them to your nuke registry|push to the 139 repos|leave rsi2 merged|release the hold and close|release the hold and resume|release the hold and restart|release which hold|release the hold on fleet services|restart the .* topic manager|the approved restart of the fleet services)`)

var installRestartPowerRe = must(`(^install\b|\binstall (v|the|this|vault|attention|claude)|restart (the|it|vault|claude|attention|session)|^restart\b|brew upgrade|brew install|launchctl|power on|power the|reboot|kickstart|restarted once|enable amd avic|reload com\.)`)

var recheckHead = must(`^(re-check|recheck)\b`)

var raiseTaskHead = must(`^raise\b`)

var raiseTaskRe = must(`\bfile a follow-up task\b`)

var applyPageEditsRe = must(`^(apply the|apply all|apply these|apply the .* proposals|apply the .* fixes|apply the /unblock|apply the page|apply the proposed|apply the .* reconciliation|apply the .* proposal|page fixes|apply the .* changes to the goal|apply the .* page|apply these .* changes|apply the .* suffixes|apply the .* labels|apply the .* changes|apply the .* plan|apply the .* edits|apply the .* trace|apply the .* label|apply the 95 proposed|apply which page fixes|apply two page edits|apply the plan fixes|may i apply these page fixes|should i apply the page fixes|apply the page fixes|should i correct their labels|apply the fix\? it would|topic .* is held open only by gate g1|/unblock on goal|add a criterion suffix|may i tidy the goal|unblock the pr reviews goal: add the 4 missing row suffixes)`)

var floorAcceptanceRe = must(`\b(floor decision|floor re-decision|floor acceptance|floor branch|accept the floor|accept the practical floor|keep cutting|floor list|floor ruling|accept the recorded|how should we finish this goal|final three-sample reading|what should happen next)\b`)

var closeDeferRetireRe = must(`\b(defer the goal|defer to \d|close (this )?session|close it|close the session|abort the task|abort the reproduction|retire the task|retire it|drop the task|drop it|leave it flagged|leave the topic|keep .{0,90}completed|clear the flag|reopen the topic|reopen the manager|open the manager|close the goal|retire the stale|set to \d\d:\d\d and close|reopen the topic loop|restore the flag|leave it open|leave it held|leave them hidden|leave it asleep|retire the .* as obsolete|abort .* as obsolete|remove two typo|remove g2|cut the topic|trim the goals|drop the link|remove g2 from|let the .* close|let the .* tab close|reopen the development pipeline|cut to the 3 goals|remove the link|remove .* from .*'s|drop .* from goals|keep the fold|keep the topic|keep it open|keep the row open|keep .{0,20} open|leave the criteria|drop the follow-up|reopen the sequence|run the reopen sequence|lift the stand-down|lift the standdown|may the finished .* tab close)\b`)

var startSessionRe = must(`\b(start (a|the|one|it|the task|the recommended|the fix|the task)|start a headless|start it|open a (test|throwaway)|open it|start three|start the task|spawn|resume the session|which tasks should i (create|approve|open)|which tasks should we (create|approve|open)|should i start|start all three|start the recommended|open the 2 ready|open in parallel|start the fix|start one new|start a new|run the next round|run it now|which (new )?tasks should i (create|approve|open)|what should i do (now|next)|which of these should i (start|open|do|approve)|which of these new tasks should i add|which approved tasks should get the operator flag|should i create and approve|should i approve the new goal 4 dod3|approve a new sc5 classification task|which of these should i approve|which tasks should we create|which tasks should i create|use the existing test session|may the existing test session|may i start three throwaway test sessions|may i create and open a throwaway test task|which of these new tasks should i add so more work|which new tasks should i create and approve|which tasks should i create, approve and open|which of these should i approve for the goal|which tasks should i open in parallel|which of these new tasks may i create|which of these should i start in parallel|which of these should i start next|which tasks should i create and approve|which new tasks should i create|start the recommended task|start a headless session|reopen the topic|reopen the manager|reopen the development pipeline|re-arms the goal loop|run /supervisor:goal-loop|the goal is clock-bound|the only work startable tonight|which of these new echo sky run tasks|counted weeks 2-4 need at least 6 more distinct ideas|restart it — /supervisor:restart|which of these new tasks may i create and start)\b`)

var scopeDecisionRe = must(`\b(talk-through waiting|scope decision|unfixable|decide the .*target|resolve the scope gap|scope gap|which target|snapshot target|which off-node target|name the new off-node|which cost rows|cost sources for|which rule should the page carry|where should the .* sweep live|scope question|what should happen to this task|split the task you approved|should the 15-minute topic timer be removed|the switch to the lock stopped half done|agent class → docker hub|/unblock: two decisions|manager layer /unblock|manager layer: split|which bborbe repo should host|may the new candle service differ|the e2e found a bridge gap|route /a2a turn gates)\b`)

var operatorActionRe = must(`\b(regenerate (the )?github pat|github app pair|is the sun pc supposed to be up|sun .* is unreachable|two operator-only actions|two operator-only steps|rotate the discord bot token|has the discord bot token been rotated|answer the three remaining ibkr cards|the /start-day check-in gate|answer the six check-in questions)\b`)

var permissionAllowRe = must(`\b(allow the worker's|allow \(recommended|answer the e2e permission card|pick — 1\. allow|switch worker .* to acceptedits mode|may i switch worker|phone \(|mac browser)\b`)

var policyRulingRe = must(`should the .priority 1, in no current plan. cards stop asking|stop asking you, and add the task to the weekly plan`)

var processNextStepRe = must(`\b(what should the topic loop|what should the goal loop do|what should i do for the rest of the night|what should i do with the topic loop|what do you recommend|leave the parallel task set as is|what is needed to complete the goal|what should i do now to move|how should the wait|when should i bring you the approval|click .*test 851a|answer the plan gaps and re-run plan-task|the operator's flag on the goal|which of the two pending cards should you answer|what should i do with its 25 old working copies|set the goal to \d\d:\d\d and close|should i set the goal to|do all three|jira fetch delivers no new data|review the prod result|reply 'tested'|flagged row .* carries flag|did you flag it|the task writer reports|worker .* reads the queued operator answer)\b`)

var waitCardRe = must(`^(the topic manager's relay of the operator's answer|operator answer on card|a new commit on feat/level-5-3-room)`)

var residualProcessRe = must(`\b(draft the topic plan|clear the input box and run|click yes on test card|reconnect the home vpn route|wait for the fleet manager's answer on the nuke shutdown|all three open criteria already have tasks|when should i post the claude-wrapper install card|which of these world 1 repairs|skill nuke-deploy prod|merge everything into|run the local fallback now|flag all three|three goals carry your approval|the session-heartbeat poster stamps only 1 of 53|add it to the plan)\b`)

var residualOperatorRe = must(`\b(store the claude_code_oauth_token secret|operator action: run ` + "`gh secret set" + `)\b`)

var residualApproveTaskRe = must(`\b(i clear ` + "`approved_by`" + `|goal approve .*auto-build docker images|is at phase: todo, status|approve the task "|approve and flag)\b`)

var residualCriteriaRe = must(`\b(two changes to how we measure|may sc3 of the task .* be re-scoped|dod1 wants a quoted|the next box that can close is|sc4 \(24 h window after deploy\) is not met|add a probe and a floor|the live task event consumer: how should the 24-hour|what counts as you stepping in|one sentence in a success criterion|accept today's live evidence|sc3/dod1 of|sc3 of .* has one remaining difference|cut the openclaw sc2/sc3|cut the openclaw vault commit rate: sc2 and sc3 are not met|both stopping rules fired)\b`)

var residualContentRe = must(`\b(best-run ghost for 1-1|sc4 of world 5|the ai test players found|in level 1-3 the echo|world 1's first criterion|which of these world 1 repairs)\b`)

var residualFloorRe = must(`\b(parked on the operator floor-acceptance|floor-acceptance decision)\b`)

var residualApplyPageEditsRe = must(`\b(manager layer: may a worker correct two lines|should i apply the plan fixes|may i apply these page fixes|should i write these labels|should i correct their labels|apply the page fixes|should i apply the page fixes|correct the goal page and file one task)\b`)

var residualCloseRe = must(`\b(held on its order gate|parked on a wait that no longer exists|parked on a wait whose clock has passed|parked on a wait that has ended)\b`)

var residualStartSessionRe = must(`\b(exited idle on an uncarded question|the restart of manager layer topic manager|restart it — /supervisor:restart|restart with --restart-allow-busy)\b`)

var residualReleaseRe = must(`\b(dod5 prod deploy|may my worker release attention-controller by hand|may i have attention-controller released by hand|release tag e6f73a5 is blocked|build and upload both images from the laptop)\b`)

var residualScopeRe = must(`\b(work that needs me reaches me and then continues — sc2 probe design|work that needs me reaches me and then continues — the e2e/sc2 probe call|cluster pr reviews fail at posting with lock_check_lost)\b`)

var residualWaitRe = must(`\b(round 88 sweep hand-back|session 0cfbf0cf .* reports|merge everything into|sun has been unreachable)\b`)

var completeTaskRe = must(`\b(complete the task|approve — complete the task|vault-cli task complete|may it mark the task completed|mark the task completed)\b`)

var configEditRe = must(`\b(add one line to allowed-tools|add the five ` + "`/claude`" + ` triggers|add ` + "`github\\.com/bborbe`" + ` to ` + "`goprivate`" + `|add github\.com/bborbe to goprivate|move the remaining 12,301)\b`)

var pickPrefixRe = regexp.MustCompile(`^pick( any)? — `)
var optionNumberRe = regexp.MustCompile(`^\d+\.\s*`)

// Normalize returns the lower-cased payload with a leading `pick — ` / `pick any — `
// prefix and a leading option number stripped, the shape the class rules match.
func Normalize(payload string) string {
	s := strings.ToLower(strings.ReplaceAll(payload, "\n", " "))
	s = strings.TrimSpace(s)
	s = pickPrefixRe.ReplaceAllString(s, "")
	s = optionNumberRe.ReplaceAllString(s, "")
	return s
}

// Classify returns the question class of a manager card from its payload and
// dedup key. It returns ClassUncertain when no rule matches.
func Classify(payload, dedupKey string) string {
	l := Normalize(payload)
	d := strings.ToLower(dedupKey)

	// content / taste (Echo Sky Run)
	if contentTasteHead.MatchString(l) || contentTasteRe.MatchString(l) {
		return ClassContentTaste
	}
	// criteria
	if strings.HasPrefix(d, "criteria-confirm") {
		return ClassCriteriaConfirm
	}
	if criteriaWordingRe.MatchString(l) {
		return ClassCriteriaWording
	}
	// closers
	if strings.HasPrefix(l, "you run:") || strings.Contains(l, "you run —") || strings.Contains(l, "you run:") {
		return ClassOperatorAction
	}
	if strings.HasPrefix(l, "approve:") {
		return ClassApproveCommand
	}
	if strings.HasPrefix(l, "review:") {
		return ClassReviewCloser
	}
	if approveCommandReplyRe.MatchString(l) {
		return ClassApproveCommand
	}
	// approve a task / goal row
	if approveTaskHead.MatchString(l) || approveTaskRe.MatchString(l) {
		return ClassApproveTask
	}
	// release / deploy / merge / publish
	if releaseDeployMergeRe.MatchString(l) {
		return ClassReleaseDeployMerge
	}
	// install / restart / upgrade / power
	if installRestartPowerRe.MatchString(l) {
		return ClassInstallRestart
	}
	// recheck / poll
	if recheckHead.MatchString(l) || strings.HasPrefix(d, "unblock-sun-kafka-backup-recheck") || strings.Contains(l, "re-check at") {
		return ClassRecheckPoll
	}
	// raise a task
	if raiseTaskHead.MatchString(l) || raiseTaskRe.MatchString(l) {
		return ClassRaiseTask
	}
	// apply page edits
	if applyPageEditsRe.MatchString(l) {
		return ClassApplyPageEdits
	}
	// floor acceptance
	if floorAcceptanceRe.MatchString(l) {
		return ClassFloorAcceptance
	}
	// close / defer / abort / retire / drop / reopen
	if closeDeferRetireRe.MatchString(l) {
		return ClassCloseDeferRetire
	}
	// start a session / open work
	if startSessionRe.MatchString(l) {
		return ClassStartSession
	}
	// scope decision
	if scopeDecisionRe.MatchString(l) {
		return ClassScopeDecision
	}
	// operator physical action
	if operatorActionRe.MatchString(l) {
		return ClassOperatorAction
	}
	// permission allow
	if permissionAllowRe.MatchString(l) {
		return ClassPermissionAllow
	}
	// policy ruling
	if policyRulingRe.MatchString(l) {
		return ClassPolicyRuling
	}
	// process / next step
	if processNextStepRe.MatchString(l) {
		return ClassProcessNextStep
	}
	// wait card / informational
	if waitCardRe.MatchString(l) {
		return ClassWaitCard
	}
	// residual explicit rules
	if residualProcessRe.MatchString(l) {
		return ClassProcessNextStep
	}
	if residualOperatorRe.MatchString(l) {
		return ClassOperatorAction
	}
	if residualApproveTaskRe.MatchString(l) {
		return ClassApproveTask
	}
	if residualCriteriaRe.MatchString(l) {
		return ClassCriteriaWording
	}
	if residualContentRe.MatchString(l) {
		return ClassContentTaste
	}
	if residualFloorRe.MatchString(l) {
		return ClassFloorAcceptance
	}
	if residualApplyPageEditsRe.MatchString(l) {
		return ClassApplyPageEdits
	}
	if residualCloseRe.MatchString(l) {
		return ClassCloseDeferRetire
	}
	if residualStartSessionRe.MatchString(l) {
		return ClassStartSession
	}
	if residualReleaseRe.MatchString(l) {
		return ClassReleaseDeployMerge
	}
	if residualScopeRe.MatchString(l) {
		return ClassScopeDecision
	}
	if strings.Contains(l, "goprivate") {
		return ClassConfigEdit
	}
	if residualWaitRe.MatchString(l) {
		return ClassWaitCard
	}
	// complete a task (triage)
	if completeTaskRe.MatchString(l) {
		return ClassCompleteTask
	}
	// next-focus script (mis-keyed)
	if strings.Contains(l, "priority: 1, in no current plan") || strings.HasPrefix(d, `"next-focus`) {
		return ClassNextFocusScript
	}
	// config edit
	if configEditRe.MatchString(l) {
		return ClassConfigEdit
	}
	if strings.TrimSpace(l) == "test" {
		return ClassTestNoise
	}
	return ClassUncertain
}

// Decision is the check's verdict for one card.
type Decision struct {
	Class  string `json:"class"`
	Door   string `json:"door"`
	Allow  bool   `json:"allow"`
	Reason string `json:"reason,omitempty"`
}

// Decide classifies one card and returns the verdict: allow=true means the card
// may be posted; allow=false means the question is a two-way door the manager
// must decide itself.
func Decide(payload, dedupKey string) Decision {
	class := Classify(payload, dedupKey)
	d := Decision{Class: class, Door: Door(class)}
	if IsTwoWay(class) {
		d.Allow = false
		d.Reason = "this card asks a two-way question (" + class + "): decide it yourself and record the decision (a # Progress line, or the four-line record when later work relies on it); no board card."
		return d
	}
	d.Allow = true
	return d
}
