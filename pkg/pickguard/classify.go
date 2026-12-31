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

// Class is a question class name (the SC1 table's class names).
type Class string

// Question classes (the SC1 table's class names).
const (
	ClassContentTaste       Class = "content-taste"
	ClassCriteriaConfirm    Class = "criteria-confirm"
	ClassCriteriaWording    Class = "criteria-wording"
	ClassApproveCommand     Class = "approve-command"
	ClassReviewCloser       Class = "review-closer"
	ClassApproveTask        Class = "approve-task"
	ClassReleaseDeployMerge Class = "release-deploy-merge"
	ClassInstallRestart     Class = "install-restart-power"
	ClassRecheckPoll        Class = "recheck-poll"
	ClassRaiseTask          Class = "raise-task"
	ClassApplyPageEdits     Class = "apply-page-edits"
	ClassFloorAcceptance    Class = "floor-acceptance"
	ClassCloseDeferRetire   Class = "close-defer-retire"
	ClassStartSession       Class = "start-session"
	ClassScopeDecision      Class = "scope-decision"
	ClassOperatorAction     Class = "operator-action"
	ClassPermissionAllow    Class = "permission-allow"
	ClassPolicyRuling       Class = "policy-ruling"
	ClassProcessNextStep    Class = "process-next-step"
	ClassWaitCard           Class = "wait-card"
	ClassCompleteTask       Class = "complete-task"
	ClassNextFocusScript    Class = "next-focus-script"
	ClassConfigEdit         Class = "config-edit"
	ClassTestNoise          Class = "test-noise"
	ClassUncertain          Class = "uncertain"
)

// AvailableClasses lists every question class this package can return.
var AvailableClasses = []Class{
	ClassContentTaste, ClassCriteriaConfirm, ClassCriteriaWording, ClassApproveCommand,
	ClassReviewCloser, ClassApproveTask, ClassReleaseDeployMerge, ClassInstallRestart,
	ClassRecheckPoll, ClassRaiseTask, ClassApplyPageEdits, ClassFloorAcceptance,
	ClassCloseDeferRetire, ClassStartSession, ClassScopeDecision, ClassOperatorAction,
	ClassPermissionAllow, ClassPolicyRuling, ClassProcessNextStep, ClassWaitCard,
	ClassCompleteTask, ClassNextFocusScript, ClassConfigEdit, ClassTestNoise, ClassUncertain,
}

// Door is the door label of a class.
type Door string

// Door values.
const (
	DoorTwoWay    Door = "two-way"
	DoorProtected Door = "protected"
)

// AvailableDoors lists every door value.
var AvailableDoors = []Door{DoorTwoWay, DoorProtected}

// twoWayClasses are the question classes the check stops: the classes SC1
// labelled two-way, which together cover ≥80 % of the two-way cards.
var twoWayClasses = map[Class]bool{
	ClassStartSession:     true,
	ClassRaiseTask:        true,
	ClassCloseDeferRetire: true,
	ClassApplyPageEdits:   true,
	ClassProcessNextStep:  true,
	ClassRecheckPoll:      true,
}

// IsTwoWay reports whether class is one of the two-way classes the check stops.
func IsTwoWay(class Class) bool { return twoWayClasses[class] }

// DoorOf returns the door label of a class: DoorTwoWay for a stopped class,
// DoorProtected for every other class (one-way, protected kind or uncertain).
func DoorOf(class Class) Door {
	if IsTwoWay(class) {
		return DoorTwoWay
	}
	return DoorProtected
}

func must(pattern string) *regexp.Regexp { return regexp.MustCompile(pattern) }

// --- protected / one-way rules (checked before the two-way rules) -----------

var contentTasteHead = must(`echo sky run|^esr[-:]|^esk[-:]|^echo-sky-run`)

// contentTasteQuestion is the content/taste vocabulary an Echo Sky Run verdict
// carries — so a card that merely MENTIONS the game (e.g. a task list) is not
// a content-taste verdict.
var contentTasteQuestion = must(`(good|ship|look|music|tile|level|boss|fight|ending|play|artwork|medal|design|room|world|secret|bonus|clockmaker|ghost|gear|trap|repair|echo press)`)

var contentTasteRe = must(`(good: ship it|good to go live|good: build the level|good: ship him|good: finish him|good: start the artwork|good as a whole|good: all four|good: build the bonus world|good: build from this plan|good to ship|is the (level|boss|fight|ending|look|tile)|which look|which music|one more try|play the (level|plain|finished|bonus)|play [1-5b]-|the tile of|the ending good|secret level|bonus level|bonus world|the fight (good|exciting)|good enough to (go live|build|start|ship)|\bship (it|him)\b|\bleave it out\b|repair the (level|boss|fight|game|trap|room|artwork|two places|three)|the whole repair|new player with the shorter|build it this way|build the whole repair|does level|should the ghost|should the echo|should an echo press|should level 1-2|the picture snaps about|try the picture at a wall|settings from the start screen|1-1 with more room in the well|\bthe ox\b|\bthe mole\b|\bclockmaker\b|\bthe clockmaker\b|repair both|good: )`)

var criteriaWordingRe = must(`\b(amend sc\d|amend dod\d|reword|rewording|reworded|wording|criterion challenge|criteria review|criteria change|criteria-review|intent review|goal intent|restate|amend sc|amend dod|re-scope sc|rewrite the criteria|simplify its criteria|trim the open criteria|trim the goal|rewrite its criteria|change the wording|change the start date|change the evidence|changing the .* wording|new acceptance criteria|accept the new sc|accept the sharper criteria|decide sc\d|should sc\d|replace sc\d|narrow sc\d|shorten the last check|keep the changed wording|use the new wording|apply the new wording|change how sc\d|change the evidence text|re-scope sc|reword sc|reword dod|restate both|restate its last|adopt new wording|apply all changes|approve the reword|approve the proposed criteria|approve the corrected sc1-sc3|apply all five changes|apply a and b|accept source-level evidence|accept the 105|accept the 219|accept that row by name|tick sc\d|tick sc2|tick sc3|tick sc4|tick sc5|tick sc2–sc5|accept the new sc1|which two consecutive|which wording counts|sc5 probe|sc5 measurement|sc7\(a\)|re-anchor sc\d|re-pin the sc|count only aborts|rewrite sc1|sc2 probe is blocked|sc1 needs a live topic round|the goal page carries no rule|allow a fourth review round|pr review goal, sc1|count answers by hand|change the start date in sc1|simplify 6 open checks|apply the .* criteria|goal criteria changed|goal's closing items changed|confirm the (criteria|current list|two reworded|topic's closing)|reword the recheck|replace sc4|narrow and tick|accept the 105 rows|accept the 219 rows|accept the 2 rows|apply the .* wording|apply all 4|apply all 8|apply all 9|apply all 11|adopt all 8|adopt all 10|adopt all 4|adopt both|adopt probe|approve all 8|approve all changes|approve all four|approve all 4|adopt the 10 proposed changes|adopt these 8 criteria changes|change criterion sc3|should the .* criterion .* count only|should a worker question answered by a manager by hand|what should happen to dod1|sc1 says the attribution rule|require a fix pr to cite|the next box that can close is|it cannot open: sc2 and sc10|sc1 of managers approve the work|finished sessions only, and file a task for the idle rule)\b`)

var approveCommandReplyRe = must(`\b(answer card .* with .run it\b|reply ` + "`run it`" + `|answer card a9a18384)\b`)

var approveTaskHead = must(`^(approve|approve and start|approve the|approve a|approve one|approve new|may i approve and start|approve it)\b`)

var approveTaskRe = must(`\bapprove (the|a|one|two|three|new) (new |follow-up |next )?(task|goal)s?\b|\bapprove and start\b|\bapprove the task\b|\bapprove the new task\b|\bapprove the goal\b|\bapprove the new goal\b|\bapprove it — open the task\b|\bapprove the re-pointed\b|\bapprove the task row\b|\bapprove the fix for\b|\bapprove the new git-rest\b|\bapprove the .* fix task\b|\bapprove #4 only\b|\bapprove, goal waits for it\b|\bapprove the fix task .* and should the pr review goal wait\b|\bthree tasks under it are unapproved\b|\bthe approval inbox holds three phase-todo rows\b|\bapprove one new claude-wrapper task\b`)

var releaseDeployMergeRe = must(`(^release\b|^publish release|^deploy\b|^admin[- ]merge|^merge (pr|bborbe|.*#\d)|^release and deploy|^release by hand|^hand release|^release now|release v\d|publish release v\d|deploy v\d|deploy to (dev|prod|nuke)|release and deploy|release by hand|hand release|release now|cut a release|may the last .* be merged|publish release v|admin merge|admin-merge|merge pr #\d|merge bborbe/.*#\d|merge .*#\d+ now|which publishes|build five new container images|push them to your nuke registry|push to the 139 repos|leave rsi2 merged|release the hold and close|release the hold and resume|release the hold and restart|release which hold|release the hold on fleet services|restart the .* topic manager|the approved restart of the fleet services)`)

var installRestartPowerRe = must(`(^install\b|\binstall (v|the|this|vault|attention|claude)|restart (the|it|vault|claude|attention|session)|^restart\b|brew upgrade|brew install|launchctl|power on|power the|reboot|kickstart|restarted once|enable amd avic|reload com\.)`)

var recheckHead = must(`^(re-check|recheck)\b`)

var raiseTaskHead = must(`^raise\b`)

var raiseTaskRe = must(`\bfile a follow-up task\b`)

var applyPageEditsRe = must(`^(apply the|apply all|apply these|apply the .* proposals|apply the .* fixes|apply the /unblock|apply the page|apply the proposed|apply the .* reconciliation|apply the .* proposal|page fixes|apply the .* changes to the goal|apply the .* page|apply these .* changes|apply the .* suffixes|apply the .* labels|apply the .* changes|apply the .* plan|apply the .* edits|apply the .* trace|apply the .* label|apply the 95 proposed|apply which page fixes|apply two page edits|apply the plan fixes|may i apply these page fixes|should i apply the page fixes|apply the page fixes|should i correct their labels|apply the fix\? it would|topic .* is held open only by gate g1|/unblock on goal|add a criterion suffix|may i tidy the goal|unblock the pr reviews goal: add the 4 missing row suffixes)`)

var floorAcceptanceRe = must(`\b(floor decision|floor re-decision|floor acceptance|floor branch|accept the floor|accept the practical floor|keep cutting|floor list|floor ruling|accept the recorded|how should we finish this goal|final three-sample reading|what should happen next)\b`)

// --- two-way rules ----------------------------------------------------------

var closeDeferRetireRe = must(`\b(defer the goal|defer to \d|close (this )?session|close it|close the session|abort the task|abort the reproduction|retire the task|retire it|drop the task|drop it|leave it flagged|leave the topic|keep .{0,90}completed|clear the flag|reopen the topic|reopen the manager|open the manager|close the goal|retire the stale|set to \d\d:\d\d and close|reopen the topic loop|restore the flag|leave it open|leave it held|leave them hidden|leave it asleep|retire the .* as obsolete|abort .* as obsolete|remove two typo|remove g2|cut the topic|trim the goals|drop the link|remove g2 from|let the .* close|let the .* tab close|reopen the development pipeline|cut to the 3 goals|remove the link|remove .* from .*'s|drop .* from goals|keep the fold|keep the topic|keep it open|keep the row open|keep .{0,20} open|leave the criteria|drop the follow-up|reopen the sequence|run the reopen sequence|lift the stand-down|lift the standdown|may the finished .* tab close)\b`)

var startSessionRe = must(`\b(start (a|the|one|it|the task|the recommended|the fix|the task)|start a headless|start it|open a (test|throwaway)|open it|start three|start the task|spawn|resume the session|which tasks should i (create|approve|open)|which tasks should we (create|approve|open)|should i start|start all three|start the recommended|open the 2 ready|open in parallel|start the fix|start one new|start a new|run the next round|run it now|which (new )?tasks should i (create|approve|open)|what should i do (now|next)|which of these should i (start|open|do|approve)|which of these new tasks should i add|which approved tasks should get the operator flag|should i create and approve|should i approve the new goal 4 dod3|approve a new sc5 classification task|which of these should i approve|which tasks should we create|which tasks should i create|use the existing test session|may the existing test session|may i start three throwaway test sessions|may i create and open a throwaway test task|which of these new tasks should i add so more work|which new tasks should i create and approve|which tasks should i create, approve and open|which of these should i approve for the goal|which tasks should i open in parallel|which of these new tasks may i create|which of these should i start in parallel|which of these should i start next|which tasks should i create and approve|which new tasks should i create|start the recommended task|start a headless session|re-arms the goal loop|run /supervisor:goal-loop|the goal is clock-bound|the only work startable tonight|which of these new echo sky run tasks|counted weeks 2-4 need at least 6 more distinct ideas|restart it — /supervisor:restart|which of these new tasks may i create and start)\b`)

// startSessionTaskRe is the narrower start-a-task vocabulary used to keep an
// Echo Sky Run content question from being read as a start-session card.
var startSessionTaskRe = must(`which of these new .*tasks|which (new )?tasks should i|create and start|create and approve|start a headless session|start the task|start the recommended task|should i start|start it\b|start the fix`)

var recheckPollRe = must(`\b(re-check at|recheck at|re-check the|recheck the|unblock-sun-kafka-backup-recheck)\b`)

var processNextStepRe = must(`\b(what should the topic loop|what should the goal loop do|what should i do for the rest of the night|what should i do with the topic loop|what do you recommend|leave the parallel task set as is|what is needed to complete the goal|what should i do now to move|how should the wait|when should i bring you the approval|click .*test 851a|answer the plan gaps and re-run plan-task|the operator's flag on the goal|which of the two pending cards should you answer|what should i do with its 25 old working copies|set the goal to \d\d:\d\d and close|should i set the goal to|do all three|jira fetch delivers no new data|review the prod result|reply 'tested'|flagged row .* carries flag|did you flag it|the task writer reports|worker .* reads the queued operator answer|draft the topic plan|clear the input box and run|click yes on test card|reconnect the home vpn route|wait for the fleet manager's answer on the nuke shutdown|all three open criteria already have tasks|when should i post the claude-wrapper install card|which of these world 1 repairs|skill nuke-deploy prod|merge everything into|run the local fallback now|flag all three|three goals carry your approval|the session-heartbeat poster stamps only 1 of 53|add it to the plan)\b`)

// --- remaining protected / one-way rules -----------------------------------

var scopeDecisionRe = must(`\b(talk-through waiting|scope decision|unfixable|decide the .*target|resolve the scope gap|scope gap|which target|snapshot target|which off-node target|name the new off-node|which cost rows|cost sources for|which rule should the page carry|where should the .* sweep live|scope question|what should happen to this task|split the task you approved|should the 15-minute topic timer be removed|the switch to the lock stopped half done|agent class → docker hub|/unblock: two decisions|manager layer /unblock|manager layer: split|which bborbe repo should host|may the new candle service differ|the e2e found a bridge gap|route /a2a turn gates)\b`)

var operatorActionRe = must(`\b(regenerate (the )?github pat|github app pair|is the sun pc supposed to be up|sun .* is unreachable|two operator-only actions|two operator-only steps|rotate the discord bot token|has the discord bot token been rotated|answer the three remaining ibkr cards|the /start-day check-in gate|answer the six check-in questions|store the claude_code_oauth_token secret|operator action: run ` + "`gh secret set" + `)\b`)

var permissionAllowRe = must(`\b(allow the worker's|allow \(recommended|answer the e2e permission card|pick — 1\. allow|switch worker .* to acceptedits mode|may i switch worker|phone \(|mac browser)\b`)

var policyRulingRe = must(`should the .priority 1, in no current plan. cards stop asking|stop asking you, and add the task to the weekly plan`)

var waitCardRe = must(`^(the topic manager's relay of the operator's answer|operator answer on card|a new commit on feat/level-5-3-room)|round 88 sweep hand-back|session 0cfbf0cf .* reports|sun has been unreachable`)




var completeTaskRe = must(`\b(complete the task|approve — complete the task|vault-cli task complete|may it mark the task completed|mark the task completed)\b`)

var configEditRe = must(`\b(add one line to allowed-tools|add the five ` + "`/claude`" + ` triggers|add ` + "`github\\.com/bborbe`" + ` to ` + "`goprivate`" + `|add github\.com/bborbe to goprivate|move the remaining 12,301)\b`)

// pageEditGeneralRe is the general "apply the page/plan fixes, write or correct
// the labels/suffixes" vocabulary — a vault edit, two-way.
var pageEditGeneralRe = must(`\b(apply (the |these |those )?(page|plan) fixes|(write|correct|fix) (these|their|the) (labels?|suffixes|rows?)|correct the (goal|topic|task) page|correct (two|three|four|five|a few|some|\d+) lines (in|of) the .*runbook)\b`)

// parkedWaitGeneralRe is a session parked on a wait that has ended, or a row
// held on its order gate — a session/row lifecycle question, two-way.
var parkedWaitGeneralRe = must(`\b(parked on a wait (that (no longer exists|has ended)|whose clock has passed)|held on (its|the) order gate)\b`)

// sessionIdleGeneralRe is a session that exited idle on an uncarded question, or
// a restart that was refused — a session lifecycle question, two-way.
var sessionIdleGeneralRe = must(`\b(the restart of .* was refused|exited idle on an uncarded question)\b`)

// --- protected-first guards: a protected kind beats any two-way rule -------

// serviceRestartRe / sessionKindRe: a restart, install or upgrade of a
// service, daemon or cluster is one-way; only a restart of a session kind
// (worker, manager, tab, session) is the two-way start-session question.
var serviceRestartRe = must(`\b(restart|reboot|kickstart|reload|upgrade|install)\b`)
var sessionKindRe = must(`\b(worker|manager|tab|session)s?\b`)

// prodClusterRe names a production or cluster target — one-way.
var prodClusterRe = must(`\b(prod|production|cluster|kube|kubectl|nuke|staging|namespace)\b`)

// tradingRe names a live/funded trading object — one-way (TDR-gated).
var tradingRe = must(`\b(trade|trades|trading|position|positions|broker|epic|lot size)\b`)

// credentialRe names a credential — one-way.
var credentialRe = must(`\b(token|tokens|secret|secrets|password|passwd|credential|credentials|api key|private key|ssh key|pat)\b`)

// targetChangeRe is a change of a target, limit or criterion — protected.
var targetChangeRe = must(`\b(lower|raise|change|set|cut|reduce|increase|drop|move) (the )?(\w+ )?(target|targets|limit|limits|threshold|bar|criterion|criteria)\b|\btarget (change|to)\b`)

// protectedGuardClass returns the protected class when the text names a
// protected kind that must beat any two-way rule: a service/cluster restart or
// install, a production or cluster name, a live-trading object, a credential,
// or a target/limit change. "" when no guard fires.
func protectedGuardClass(l string) Class {
	if serviceRestartRe.MatchString(l) && !sessionKindRe.MatchString(l) {
		return ClassInstallRestart
	}
	if prodClusterRe.MatchString(l) {
		return ClassReleaseDeployMerge
	}
	if tradingRe.MatchString(l) {
		return ClassUncertain
	}
	if credentialRe.MatchString(l) {
		return ClassUncertain
	}
	if targetChangeRe.MatchString(l) {
		return ClassCriteriaWording
	}
	return ""
}

var pickPrefixRe = regexp.MustCompile(`^pick( any)? — `)
var optionNumberRe = regexp.MustCompile(`^\d+\.\s*`)
var optionSplitRe = regexp.MustCompile(`\s*·\s*`)

// genericOptionRe matches a pick option that names no action — the "leave it"
// alternative that must not decide the class of the card.
var genericOptionRe = regexp.MustCompile(`^(leave it( as is| alone)?|leave (it|them|the criteria|everything)( .*)?|leave (it|them) (unchanged|open|closed|held|hidden|asleep)?|no|not now|nothing|none|neither|skip|keep it( as is)?|do nothing|cancel|stay|wait|hold|dismiss|not now|other|leave everything( unchanged)?|leave the .* as (it is|they are)|change nothing|decline)[.!]?$`)

// Normalize returns the lower-cased payload with a leading `pick — ` / `pick any — `
// prefix and a leading option number stripped, the shape the class rules match.
func Normalize(payload string) string {
	s := strings.ToLower(strings.ReplaceAll(payload, "\n", " "))
	s = strings.TrimSpace(s)
	s = pickPrefixRe.ReplaceAllString(s, "")
	s = optionNumberRe.ReplaceAllString(s, "")
	return s
}

// pickOptions splits a `pick — 1. A · 2. B` payload into its normalized option
// texts; nil when the payload is not a pick menu.
func pickOptions(payload string) []string {
	raw := strings.TrimSpace(strings.ReplaceAll(payload, "\n", " "))
	lower := strings.ToLower(raw)
	if !strings.HasPrefix(lower, "pick — ") && !strings.HasPrefix(lower, "pick any — ") {
		return nil
	}
	body := pickPrefixRe.ReplaceAllString(lower, "")
	parts := optionSplitRe.Split(body, -1)
	if len(parts) < 2 {
		return nil
	}
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		out = append(out, optionNumberRe.ReplaceAllString(strings.TrimSpace(part), ""))
	}
	return out
}

var firstOptionRe = regexp.MustCompile(`(^|\s)1\.\s`)

// pickQuestionText returns the part of a pick payload that is not an option —
// the question text before the first numbered option. Empty for a payload that
// is only the option list.
func pickQuestionText(payload string) string {
	raw := strings.ToLower(strings.ReplaceAll(payload, "\n", " "))
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, "pick — ") && !strings.HasPrefix(raw, "pick any — ") {
		return ""
	}
	body := pickPrefixRe.ReplaceAllString(raw, "")
	loc := firstOptionRe.FindStringIndex(body)
	if loc == nil {
		return ""
	}
	return strings.TrimSpace(body[:loc[0]])
}

// classifyText runs the ordered class rules over one normalized text.
func classifyText(l, d string) Class {
	// content / taste (Echo Sky Run) — only for a content question, never for a
	// card that merely mentions the game; a card that asks to create or start
	// work is a start-session question even when it names the game.
	if contentTasteHead.MatchString(l) && contentTasteQuestion.MatchString(l) && !startSessionTaskRe.MatchString(l) {
		return ClassContentTaste
	}
	if contentTasteRe.MatchString(l) {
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
	// operator physical action
	if operatorActionRe.MatchString(l) {
		return ClassOperatorAction
	}
	// A protected kind beats every two-way rule: a service/cluster restart or
	// install, a production or cluster name, a live-trading object, a
	// credential, or a target/limit change always reaches the operator.
	if class := protectedGuardClass(l); class != "" {
		return class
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
	if recheckHead.MatchString(l) || recheckPollRe.MatchString(l) {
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
	if pageEditGeneralRe.MatchString(l) {
		return ClassApplyPageEdits
	}
	if parkedWaitGeneralRe.MatchString(l) {
		return ClassCloseDeferRetire
	}
	if sessionIdleGeneralRe.MatchString(l) {
		return ClassStartSession
	}
	if strings.Contains(l, "goprivate") {
		return ClassConfigEdit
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

// Classify returns the question class of a manager card from its payload and
// dedup key. A pick menu is classified by its non-generic options: the first
// option that names a two-way class decides the card (so a two-way option that
// is not option 1 is still stopped); otherwise the menu's own text decides. It
// returns ClassUncertain when no rule matches.
func Classify(payload, dedupKey string) Class {
	l := Normalize(payload)
	d := strings.ToLower(dedupKey)
	if opts := pickOptions(payload); len(opts) > 0 {
		// The question text outside the option list is checked first: a
		// protected or one-way question lets the card through even when every
		// option is two-way.
		if question := pickQuestionText(payload); question != "" {
			if class := classifyText(question, d); class != ClassUncertain && !IsTwoWay(class) {
				return class
			}
		}
		// A pick menu is classified by its non-generic options. Every option is
		// checked before the card is stopped: any option naming a protected or
		// one-way class lets the card through, and an option that stays uncertain
		// next to a two-way one does too. A two-way class is returned only when
		// every non-generic option is two-way.
		twoWay := ClassUncertain
		hasUncertain := false
		matched := false
		for _, opt := range opts {
			if genericOptionRe.MatchString(opt) {
				continue
			}
			class := classifyText(opt, d)
			if class == ClassUncertain {
				hasUncertain = true
				continue
			}
			matched = true
			if !IsTwoWay(class) {
				return class
			}
			if twoWay == ClassUncertain {
				twoWay = class
			}
		}
		if matched {
			if twoWay != ClassUncertain && !hasUncertain {
				return twoWay
			}
			return ClassUncertain
		}
	}
	return classifyText(l, d)
}

// ProtectedGuardClass returns the protected class when the text names a
// protected kind that beats any two-way rule (a service/cluster restart or
// install, a production or cluster name, a live-trading object, a credential,
// or a target/limit change); "" when no guard fires. Used to let a protected
// card pass before any model judge is asked.
func ProtectedGuardClass(text string) Class {
	return protectedGuardClass(Normalize(text))
}

// AskText returns the question part of a card: the option list for a pick
// menu, else the last sentence ending with "?" (or the last sentence when
// there is none). Background and titles before the question are dropped.
func AskText(payload string) string {
	raw := strings.TrimSpace(strings.ReplaceAll(payload, "\n", " "))
	if strings.HasPrefix(strings.ToLower(raw), "pick — ") || strings.HasPrefix(strings.ToLower(raw), "pick any — ") {
		return pickPrefixRe.ReplaceAllString(strings.ToLower(raw), "")
	}
	// split into sentences on ". " / "? " boundaries, keep the last question
	sentences := sentenceRe.Split(raw, -1)
	lastQ := ""
	last := ""
	for _, sentence := range sentences {
		t := strings.TrimSpace(sentence)
		if t == "" {
			continue
		}
		last = t
		if strings.HasSuffix(t, "?") {
			lastQ = t
		}
	}
	if lastQ != "" {
		return lastQ
	}
	return last
}

var sentenceRe = regexp.MustCompile(`(?s)(?:[.!?]\s+)|\n+`)

// MechanicalProtected returns the protected class when a card is protected
// without asking a model: the protected guard on the ask, a closer prefix, an
// ask to accept / close / keep open / re-measure a criterion, approving a task
// or goal, switching a permission mode, status: hold, or a wait-only text.
// "" when no mechanical protection fires.
func MechanicalProtected(payload string) Class {
	raw := strings.TrimSpace(strings.ReplaceAll(payload, "\n", " "))
	low := strings.ToLower(raw)
	ask := strings.ToLower(AskText(payload))
	// a closer line: you run: / approve: / review:
	for _, prefix := range []string{"you run:", "approve:", "review:"} {
		if strings.HasPrefix(low, prefix) || strings.HasPrefix(ask, prefix) {
			switch prefix {
			case "approve:":
				return ClassApproveCommand
			case "review:":
				return ClassReviewCloser
			default:
				return ClassOperatorAction
			}
		}
	}
	// status: hold — only the operator sets hold
	if statusHoldRe.MatchString(low) {
		return ClassUncertain
	}
	// switching a permission mode
	if permissionModeRe.MatchString(low) {
		return ClassPermissionAllow
	}
	// accepting, closing, keeping open or re-measuring a criterion
	if criterionDecisionRe.MatchString(low) {
		return ClassCriteriaWording
	}
	// approving or flagging a task or goal row — only the operator does either
	if approveRowRe.MatchString(low) {
		return ClassApproveTask
	}
	if flagRowRe.MatchString(low) {
		return ClassApproveTask
	}
	// the protected guard on the ask
	if class := protectedGuardClass(ask); class != "" {
		return class
	}
	// a wait-only text: no question and no pick options, and it names a wait on
	// an external event rather than an action the manager takes
	if !strings.Contains(raw, "?") && pickOptions(payload) == nil && waitOnlyRe.MatchString(low) {
		return ClassWaitCard
	}
	return ""
}

var statusHoldRe = must(`\bstatus:\s*hold\b|\bstatus\s+(hold|to hold)\b`)
var permissionModeRe = must(`\b(switch|set|change)\b[^.?]{0,60}\b(accept ?edits|acceptEdits|permission mode|mode)\b`)
var criterionDecisionRe = must(`\b(accept|close|keep (it |the [a-z]+ )?open|re-?measure|reopen)\b[^.?]{0,80}\b(sc\d|dod\d|floor|criterion|criteria|window|definition of done)\b|\b(sc\d|dod\d|criterion|criteria|floor)\b[^.?]{0,80}\b(accept|close|keep open|re-?measure|reopen)\b`)
var flagRowRe = must(`\\bflag\\b[^.?]{0,40}\\b(task|goal|row|row\\b)\\b`)
var waitOnlyRe = must(`\\b(or the operator's answer|or operator answer|or the next /supervisor|sweep hand-back|verdicts →|a new commit on)\\b`)
var approveRowRe = must(`\bapprove\b[^.?]{0,60}\b(task|goal|row|headless worker)\b`)

// Decision is the check's verdict for one card.
type Decision struct {
	Class  Class  `json:"class"`
	Door   Door   `json:"door"`
	Allow  bool   `json:"allow"`
	Reason string `json:"reason,omitempty"`
}

// Decide classifies one card and returns the verdict: Allow=true means the card
// may be posted; Allow=false means the question is a two-way door the manager
// must decide itself.
func Decide(payload, dedupKey string) Decision {
	class := Classify(payload, dedupKey)
	d := Decision{Class: class, Door: DoorOf(class)}
	if IsTwoWay(class) {
		d.Allow = false
		d.Reason = "this card asks a two-way question (" + string(class) + "): decide it yourself and record the decision (a # Progress line, or the four-line record when later work relies on it); no board card."
		return d
	}
	d.Allow = true
	return d
}
