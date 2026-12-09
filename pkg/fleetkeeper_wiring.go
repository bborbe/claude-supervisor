// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	libtime "github.com/bborbe/time"
)

// This file wires the ported keeper decision to the daemon's own facilities.
//
// Two execs remain, both deliberately: `fleet-keepalive.py` is the ONLY staleness
// input and is its own port, and `attention-ask.py` is the board's write path. Every
// other effect is Go: the stand-down read is the ported classifier, the lapse and
// episode records are files this package owns, and the two restart routes are the
// daemon's own restart machinery injected by the caller.
const (
	// DefaultFleetKeeperDir is `fleet-keeper.py`'s STATE_DIR default.
	DefaultFleetKeeperDir = "~/.claude/state/fleet-keeper"
	// FleetKeeperDirEnv overrides it.
	FleetKeeperDirEnv = "SUPERVISOR_FLEET_KEEPER_DIR"
	// DefaultFleetRegisterDir holds one registration per fleet session.
	DefaultFleetRegisterDir = "~/.claude/state/worker-manager"
	// FleetRegisterDirEnv overrides it.
	FleetRegisterDirEnv = "SUPERVISOR_WORKER_MANAGER_DIR"
	// FleetKeeperSubject / FleetKeeperBranch name the one subject this keeper owns.
	FleetKeeperSubject = "Fleet Manager"
	FleetKeeperBranch  = "fleet"
	// FleetKeeperProducerID is the keeper's identity on the attention board. A stable
	// string, because a launchd job has no Claude session to borrow one from.
	FleetKeeperProducerID = "fleet-keeper"
	// DefaultFleetSessionsDir is the harness registry the death corroboration reads.
	DefaultFleetSessionsDir = "~/.claude/sessions"
	// FleetSessionsDirEnv overrides it.
	FleetSessionsDirEnv = "SUPERVISOR_SESSIONS_DIR"
	// DefaultFleetProjectsDir holds the transcripts the silence limb measures.
	DefaultFleetProjectsDir = "~/.claude/projects"
	// FleetProjectsDirEnv overrides it.
	FleetProjectsDirEnv = "SUPERVISOR_PROJECTS_DIR"
	// DefaultClaudeWrapperBin runs the two restart routes.
	DefaultClaudeWrapperBin = "~/.local/bin/claude-wrapper"
)

// FleetKeeperWiring is everything the effects need, resolved once.
type FleetKeeperWiring struct {
	// StateDir holds the keeper's heartbeat, log, lapse and episode records.
	StateDir string
	// RegisterDir holds the fleet-session registrations.
	RegisterDir string
	// Liveness is the classifier's config for the stand-down read.
	Liveness CheckConfig
	// Now supplies the clock.
	Now libtime.CurrentDateTimeGetter
	// Keepalive is `fleet-keepalive.py` — the only staleness input, still exec'd.
	Keepalive func(ctx context.Context) (word, detail string)
	// Verdicts answers one session's liveness word from the Go verdicts.
	Verdicts func(ctx context.Context, sessionID string) string
	// Notify posts one card and returns its id, empty when the post failed.
	Notify func(ctx context.Context, dedupKey, payload string, options []string) string
	// ResumeAbsent runs `--restart-absent` for a corroborated death.
	ResumeAbsent func(ctx context.Context, sessionID string) (bool, string)
	// RestartFresh runs the lapse restart, the keeper's only kill path.
	RestartFresh func(ctx context.Context, sessionID string) (bool, string)
	// SessionsDir / ProjectsDir are the death corroboration's two reads.
	SessionsDir string
	ProjectsDir string
	// WrapperBin runs the two restart routes.
	WrapperBin string
	// Logf writes the keeper's own log line. Nil means the keeper log file.
	Logf func(ctx context.Context, line string)
}

// NewFleetKeeperCheckConfig resolves the keeper's directories from the environment.
func NewFleetKeeperCheckConfig() (stateDir, registerDir string) {
	home, _ := os.UserHomeDir()
	return resolveLivenessDir(os.Getenv, FleetKeeperDirEnv, DefaultFleetKeeperDir, home),
		resolveLivenessDir(os.Getenv, FleetRegisterDirEnv, DefaultFleetRegisterDir, home)
}

// Effects turns the wiring into the decision's injected side effects.
func (w FleetKeeperWiring) Effects() FleetKeeperEffects {
	return FleetKeeperEffects{
		Verdict: w.Keepalive,

		// The stand-down read is the ported classifier, not a `--state` subprocess.
		StandDown: func(ctx context.Context) (string, bool) {
			cfg := ClassifyConfig{
				StateDir:         w.Liveness.StateDir,
				GateLoopStateDir: w.Liveness.GateLoopStateDir,
				ProjectsDir:      w.Liveness.ProjectsDir,
				Now:              time.Time(w.Now.Now()),
				Registry:         w.Liveness.Registry,
			}
			state, _ := Classify(cfg, FleetKeeperBranch+"--"+BaseSlug(FleetKeeperSubject))
			switch state {
			case ManagerLivenessStopped:
				return "STOPPED", true
			case ManagerLivenessSleeping:
				// A sleeping subject is not a stand-down: the reference's `--state`
				// would answer SLEEPING, which is not STOPPED, so it reads "running".
				return "running", true
			case ManagerLivenessUnarmed, ManagerLivenessInvalid:
				// No record, or a record that cannot be read: the reference returns
				// None here, and None is what puts the caveat on the card.
				return "", false
			default:
				return "running", true
			}
		},

		FleetSession: func(ctx context.Context) (string, bool) {
			return newestFleetRegistration(w.RegisterDir)
		},

		Liveness: func(ctx context.Context, sessionID string) string {
			if w.Verdicts == nil || sessionID == "" {
				return "UNKNOWN"
			}
			return w.Verdicts(ctx, sessionID)
		},

		RaiseOnce: func(
			ctx context.Context, condition, payload, detail string, options []string,
		) string {
			return raiseOnceFleetKeeper(ctx, w, condition, payload, detail, options)
		},

		Notify: func(
			ctx context.Context, dedupKey, payload, detail string, options []string,
		) string {
			if w.Notify == nil {
				return ""
			}
			return w.Notify(ctx, dedupKey, payload, options)
		},

		ActOnAnswer: func(ctx context.Context, sessionID, condition, itemID string) {
			// ⚠️ The gate polls the card itself; nothing here acts on its own. Only an
			// actual `resume it` answer, corroborated and unspent, reaches the resume.
			ActOnAnswer(ctx, time.Time(w.Now.Now()), sessionID, condition, itemID, w.answerEffects())
		},

		ActOnFreshAnswer: func(ctx context.Context, sessionID string, lapse *FleetKeeperLapse) {
			live := "UNKNOWN"
			if w.Verdicts != nil {
				live = w.Verdicts(ctx, sessionID)
			}
			ActOnFreshAnswer(ctx, time.Time(w.Now.Now()), sessionID, lapse, live, w.answerEffects())
		},

		LoadLapse:  func(ctx context.Context) (*FleetKeeperLapse, bool) { return loadFleetLapse(w.StateDir) },
		SaveLapse:  func(ctx context.Context, lapse *FleetKeeperLapse) bool { return saveFleetLapse(w.StateDir, lapse) },
		ClearLapse: func(ctx context.Context) bool { return clearFleetLapse(w.StateDir) },
		EndEpisodes: func(ctx context.Context) bool {
			return clearFleetEpisodes(w.StateDir)
		},
		Logf: func(ctx context.Context, line string) {
			if w.Logf != nil {
				w.Logf(ctx, line)
				return
			}
			appendFleetKeeperLog(w.StateDir, line, time.Time(w.Now.Now()))
		},
	}
}

// NewInProcessFleetCheck runs the ported keeper in-process and renders its verdict
// pair. It is the SWAP TARGET for NewFleetCheck: the decision and its file-backed
// effects are complete, and the answer gate is what remains before the daemon can use
// it without losing the ability to act on `resume it`.
//
// ⚠️ `cfg.Now` is taken per call: the job ticks every five minutes, and a clock
// captured at construction would freeze the lapse timer with it.
func NewInProcessFleetCheck(wiring FleetKeeperWiring) FleetCheck {
	return func(ctx context.Context) (string, int, error) {
		now := time.Time(wiring.Now.Now())
		appendFleetKeeperHeartbeat(wiring.StateDir, now)
		run := RunFleetKeeper(ctx, now, wiring.Effects())
		return run.Word + "\n" + run.Sentence + "\n", run.ExitCode, nil
	}
}

// newestFleetRegistration is the newest registered fleet manager's session id.
//
// ⚠️ It is no longer only a label: since the answer-gated resume, the newest
// registration is also the session the keeper would resume. A stale newest record
// would be offered for resume — which is why the operator's answer, a corroborated
// death and `--absent`'s own refusals all stand between this read and any spawn.
func newestFleetRegistration(dir string) (string, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", false
	}
	type candidate struct {
		name  string
		mtime time.Time
	}
	newest := candidate{}
	found := false
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			continue
		}
		var record map[string]any
		if jsonErr := json.Unmarshal(raw, &record); jsonErr != nil {
			continue
		}
		subject, _ := record["subject"].(string)
		branch, _ := record["branch"].(string)
		if strings.TrimSpace(subject) != FleetKeeperSubject ||
			strings.TrimSpace(branch) != FleetKeeperBranch {
			continue
		}
		info, statErr := entry.Info()
		if statErr != nil {
			continue
		}
		if !found || info.ModTime().After(newest.mtime) {
			newest = candidate{
				name:  strings.TrimSuffix(entry.Name(), ".json"),
				mtime: info.ModTime(),
			}
			found = true
		}
	}
	return newest.name, found
}

// raiseOnceFleetKeeper posts ONE card per episode of a condition.
//
// ⚠️ Two failure modes this exists to close. The store collapses a re-push only
// while the matching item is still open AND its producer is still live, and a launchd
// tick is a fresh process every minute — so the keeper posts once per episode itself.
// And the store drops an open card whose ask identity matches an ANSWERED one, so a
// constant key would let the operator's first `acknowledge` swallow every later
// episode: the key therefore carries the episode's start time.
func raiseOnceFleetKeeper(
	ctx context.Context,
	w FleetKeeperWiring,
	condition, payload, detail string,
	options []string,
) string {
	now := time.Time(w.Now.Now())
	nowEpoch := float64(now.UnixNano()) / 1e9
	episodes := loadFleetEpisodes(w.StateDir)
	entry, hasEntry := episodes[condition]
	since := nowEpoch
	if hasEntry {
		if parsed, ok := entry["since"].(float64); ok {
			since = parsed
		}
	}
	// Re-raised once per day OF THE EPISODE, not per calendar day: a card expires
	// after its 24 h default, and an ABSENT fleet manager with no successor outlives
	// it. Day-of-episode means the day-0 card overlaps the day-1 card instead of
	// leaving a gap.
	episodeDay := int((nowEpoch - since) / 86400)
	if hasEntry {
		if item, ok := entry["item"].(string); ok && item != "" {
			if day, ok := entry["day"].(float64); ok && int(day) == episodeDay {
				return item
			}
		}
	}
	item := ""
	if w.Notify != nil {
		item = w.Notify(ctx,
			fmt.Sprintf("fleet-keeper-%s-%d-d%d", condition, int(since), episodeDay),
			payload, options)
	}
	episodes[condition] = map[string]any{
		"since": since,
		"item":  item,
		"day":   episodeDay,
	}
	if !saveFleetEpisodes(w.StateDir, episodes) && w.Notify != nil {
		w.Notify(ctx, "fleet-keeper-state-unwritable-"+utcDay(now),
			"The fleet keeper cannot write its episode record, so it cannot remember which "+
				"conditions it already reported; it may repost them.",
			[]string{FleetKeeperAcknowledgeOption})
	}
	_ = detail
	return item
}

// loadFleetLapse reads `lapse.json`, or reports none.
func loadFleetLapse(stateDir string) (*FleetKeeperLapse, bool) {
	raw, err := os.ReadFile(filepath.Join(stateDir, "lapse.json"))
	if err != nil {
		return nil, false
	}
	var record struct {
		Since         float64 `json:"since"`
		Reported      string  `json:"reported"`
		ReportedDay   int     `json:"reported_day"`
		FreshConsumed string  `json:"fresh_consumed"`
		FreshFirstTry float64 `json:"fresh_first_try"`
		FreshSid      string  `json:"fresh_sid"`
	}
	if jsonErr := json.Unmarshal(raw, &record); jsonErr != nil {
		return nil, false
	}
	return &FleetKeeperLapse{
		Since:         record.Since,
		Reported:      record.Reported,
		ReportedDay:   record.ReportedDay,
		FreshConsumed: record.FreshConsumed,
		FreshFirstTry: record.FreshFirstTry,
		FreshSid:      record.FreshSid,
	}, true
}

// saveFleetLapse writes `lapse.json`.
func saveFleetLapse(stateDir string, lapse *FleetKeeperLapse) bool {
	encoded, err := json.Marshal(map[string]any{
		"since":           lapse.Since,
		"reported":        nilIfEmpty(lapse.Reported),
		"reported_day":    lapse.ReportedDay,
		"fresh_consumed":  nilIfEmpty(lapse.FreshConsumed),
		"fresh_first_try": lapse.FreshFirstTry,
		"fresh_sid":       nilIfEmpty(lapse.FreshSid),
	})
	if err != nil {
		return false
	}
	return writeAtomic(stateDir, "lapse.json", string(encoded)+"\n") == nil
}

// clearFleetLapse removes `lapse.json`. A missing file is success.
func clearFleetLapse(stateDir string) bool {
	err := os.Remove(filepath.Join(stateDir, "lapse.json")) //nolint:gosec // G703: stateDir is this package's own state directory
	return err == nil || os.IsNotExist(err)
}

// loadFleetEpisodes reads `episodes.json` as condition -> record.
func loadFleetEpisodes(stateDir string) map[string]map[string]any {
	raw, err := os.ReadFile(filepath.Join(stateDir, "episodes.json"))
	if err != nil {
		return map[string]map[string]any{}
	}
	out := map[string]map[string]any{}
	if jsonErr := json.Unmarshal(raw, &out); jsonErr != nil {
		return map[string]map[string]any{}
	}
	return out
}

// saveFleetEpisodes writes `episodes.json` with sorted keys.
func saveFleetEpisodes(stateDir string, episodes map[string]map[string]any) bool {
	keys := make([]string, 0, len(episodes))
	for key := range episodes {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	encoded, err := json.Marshal(episodes)
	if err != nil {
		return false
	}
	return writeAtomic(stateDir, "episodes.json", string(encoded)+"\n") == nil
}

// clearFleetEpisodes removes `episodes.json`.
//
// ⚠️ A record that survives keeps its `item`, and `raiseOnce` returns early on that —
// so the next episode of the same condition would get NO card.
func clearFleetEpisodes(stateDir string) bool {
	err := os.Remove(filepath.Join(stateDir, "episodes.json")) //nolint:gosec // G703: stateDir is this package's own state directory
	return err == nil || os.IsNotExist(err)
}

// appendFleetKeeperHeartbeat rewrites the keeper's heartbeat FIRST, so a keeper that
// dies mid-tick is still distinguishable from one that never ran.
func appendFleetKeeperHeartbeat(stateDir string, now time.Time) {
	_ = writeAtomic(stateDir, "heartbeat", fmt.Sprintf("%d\n", now.Unix()))
}

// appendFleetKeeperLog appends one line to the keeper's own log. Never fails a tick.
func appendFleetKeeperLog(stateDir, line string, now time.Time) {
	//nolint:gosec // G301: 0755 matches the reference's own state directory
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return
	}
	path := filepath.Join(stateDir, "keeper.log")
	//nolint:gosec // G302: the keeper log is world-readable by design, as the reference wrote it
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer func() { _ = file.Close() }()
	_, _ = fmt.Fprintf(file, "%s\t%s\n", now.UTC().Format("2006-01-02T15:04:05Z"), line)
}

// nilIfEmpty renders an empty string as JSON null, matching the reference's shape.
func nilIfEmpty(value string) any {
	if value == "" {
		return nil
	}
	return value
}

// answerEffects builds the gate's effects from the daemon's own readers.
func (w FleetKeeperWiring) answerEffects() FleetKeeperAnswerEffects {
	return FleetKeeperAnswerEffects{
		AnswerOf: func(ctx context.Context, itemID string) (string, float64, bool) {
			return pollCardAnswer(ctx, itemID)
		},
		Corroborate: func(ctx context.Context, sessionID string, nowEpoch float64) (bool, string, bool) {
			return corroborateDeath(w.SessionsDir, w.ProjectsDir, sessionID, nowEpoch)
		},
		LoadEpisodes: func(ctx context.Context) map[string]map[string]any {
			return loadFleetEpisodes(w.StateDir)
		},
		SaveEpisodes: func(ctx context.Context, episodes map[string]map[string]any) bool {
			return saveFleetEpisodes(w.StateDir, episodes)
		},
		ResumeAbsent: func(ctx context.Context, sessionID string) (bool, string) {
			return restartSession(ctx, w.WrapperBin, sessionID,
				"--restart-absent", "--restart-prompt", FleetKeeperFreshPrompt)
		},
		RestartFresh: func(ctx context.Context, sessionID string) (bool, string) {
			// ⚠️ The only kill this package holds, and the only place
			// `--restart-allow-busy` is legal: a lapsed manager is very often still BUSY,
			// so the operator's answer is the judgement that separates a lapse from a slow
			// round.
			return restartSession(ctx, w.WrapperBin, sessionID,
				"--restart-prompt", FleetKeeperFreshPrompt,
				"--restart-reason", "lapse", "--restart-allow-busy")
		},
		Notify: w.Notify,
		Logf: func(ctx context.Context, line string) {
			if w.Logf != nil {
				w.Logf(ctx, line)
				return
			}
			appendFleetKeeperLog(w.StateDir, line, time.Time(w.Now.Now()))
		},
	}
}

// pollCardAnswer reads one card's answer.
//
// ⚠️ The answer epoch is the STORE's (`--answered-at`), not the poll's: the wait bound
// runs from it, so a keeper that was down for hours does not hand an hours-old answer
// a fresh window.
func pollCardAnswer(ctx context.Context, itemID string) (string, float64, bool) {
	if itemID == "" {
		return "", 0, false
	}
	out, _, _, err := runScript(ctx, PythonBin,
		expandedDir(SupervisorScriptsDir+"/attention-ask.py"), "poll", itemID, "--answered-at")
	if err != nil {
		return "", 0, false
	}
	option := ""
	answered := 0.0
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "ANSWERED: option:"):
			option = strings.TrimSpace(strings.TrimPrefix(line, "ANSWERED: option:"))
		case strings.HasPrefix(line, "ANSWERED_AT:"):
			stamp := strings.TrimSpace(strings.TrimPrefix(line, "ANSWERED_AT:"))
			if parsed, parseErr := time.Parse(time.RFC3339Nano, stamp); parseErr == nil {
				answered = float64(parsed.UnixNano()) / 1e9
			}
		}
	}
	if option == "" {
		return "", 0, false
	}
	return option, answered, true
}

// corroborateDeath reports whether every independent read agrees the session is gone.
//
// ⚠️ `session-liveness.py` ABSENT is the branch's own precondition and on its own is
// NOT enough: it published ABSENT for live sessions three times on 2026-11-06. The
// strong read is the registry — a live session's file exists — and the second is the
// transcript's silence.
//
// `retryable` says whether a miss may be waited out: an entry carrying the id means the
// session is ALIVE and an unmeasurable transcript never improves, both final; a
// half-written registry file and a too-fresh transcript are transient.
//
//nolint:gocognit // mirrors death_corroborated branch for branch; the specs pin each limb
func corroborateDeath(sessionsDir, projectsDir, sessionID string, nowEpoch float64) (bool, string, bool) {
	entries, err := os.ReadDir(sessionsDir)
	if err != nil {
		return false, "the registry could not be read", true
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		//nolint:gosec // G703: sessionsDir is the operator's registry, entry.Name() comes from ReadDir
		raw, readErr := os.ReadFile(filepath.Join(sessionsDir, entry.Name()))
		if readErr != nil {
			return false, "registry entry " + entry.Name() + " could not be parsed", true
		}
		var record map[string]any
		if jsonErr := json.Unmarshal(raw, &record); jsonErr != nil {
			// Half-written — possibly this very session mid-rewrite. Never proof of absence.
			return false, "registry entry " + entry.Name() + " could not be parsed", true
		}
		if id, ok := record["sessionId"].(string); ok && id == sessionID {
			return false, "registry entry " + entry.Name() +
				" still carries the session — it is alive", false
		}
	}

	newest := time.Time{}
	found := false
	projects, projErr := os.ReadDir(projectsDir)
	if projErr != nil {
		return false, "the transcripts could not be read", true
	}
	for _, project := range projects {
		if !project.IsDir() {
			continue
		}
		info, statErr := os.Stat(filepath.Join(projectsDir, project.Name(), sessionID+".jsonl"))
		if statErr != nil {
			continue
		}
		if !found || info.ModTime().After(newest) {
			newest = info.ModTime()
			found = true
		}
	}
	if !found {
		return false, "no transcript found for the session, so its silence cannot be measured", false
	}
	quiet := nowEpoch - float64(newest.UnixNano())/1e9
	if quiet < FleetKeeperResumeSettle {
		return false, fmt.Sprintf("the transcript was written %ds ago (< %ds)",
			int(quiet), int(FleetKeeperResumeSettle)), true
	}
	return true, fmt.Sprintf("no registry entry, transcript silent %ds", int(quiet)), false
}

// restartSession runs one `claude-wrapper --restart-session` argv and reports whether it
// succeeded.
func restartSession(
	ctx context.Context,
	wrapperBin, sessionID string,
	args ...string,
) (bool, string) {
	argv := append([]string{"--restart-session", sessionID}, args...)
	out, errText, code, err := runScript(ctx, expandedDir(wrapperBin), argv...)
	if err != nil {
		return false, err.Error()
	}
	detail := strings.TrimSpace(out)
	if detail == "" {
		detail = strings.TrimSpace(errText)
	}
	return code == 0, detail
}

// ResolveFleetDir applies an env override, then expands a `~/` default.
func ResolveFleetDir(getenv func(string) string, env, fallback, home string) string {
	return resolveLivenessDir(getenv, env, fallback, home)
}

// NewFleetKeepaliveProbe runs `fleet-keepalive.py` — the ONLY staleness input.
//
// ⚠️ The word and the exit code must AGREE. Any disagreement, an unrunnable keepalive
// or a hung one reads `unknown`: a probe that could not answer must not read as a
// healthy fleet.
func NewFleetKeepaliveProbe(now libtime.CurrentDateTimeGetter) func(context.Context) (string, string) {
	_ = now
	return func(ctx context.Context) (string, string) {
		out, _, code, err := runScript(ctx, PythonBin,
			expandedDir(SupervisorScriptsDir+"/fleet-keepalive.py"))
		if err != nil {
			return "unknown", "fleet-keepalive.py could not be run"
		}
		lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
		word := ""
		if len(lines) > 0 {
			word = strings.TrimSpace(lines[0])
		}
		expected, known := fleetKeepaliveExit[word]
		if !known || expected != code {
			return "unknown", fmt.Sprintf(
				"fleet-keepalive.py answered %q with exit %d", word, code)
		}
		detail := ""
		if len(lines) > 1 {
			detail = strings.TrimSpace(lines[1])
		}
		return word, detail
	}
}

// fleetKeepaliveExit is the INNER probe's contract — not the keeper's own exit.
var fleetKeepaliveExit = map[string]int{"ok": 0, "stale": 10, "unknown": 2}

// NewSessionLivenessProbe answers one session's liveness word from
// `session-liveness.py`'s EXIT CODE.
//
// ⚠️ The exit code, never the text: the script prints `ABSENT` to stderr and exits 1.
// This is a different script from the three this task ports, so it stays exec'd.
func NewSessionLivenessProbe() func(context.Context, string) string {
	return func(ctx context.Context, sessionID string) string {
		if sessionID == "" {
			return "UNKNOWN"
		}
		_, _, code, err := runScript(ctx, PythonBin,
			expandedDir(SupervisorScriptsDir+"/session-liveness.py"), "--check", sessionID)
		if err != nil {
			return "UNKNOWN"
		}
		switch code {
		case 0:
			return "LIVE"
		case 1:
			return "ABSENT"
		case 2:
			return "UNKNOWN"
		case 3:
			return "AMBIGUOUS"
		case 4:
			return "MALFORMED"
		default:
			return "UNKNOWN"
		}
	}
}

// NewAttentionAskPoster posts one card and returns its item id, empty on failure.
//
// ⚠️ `--producer-id` is mandatory here, not a nicety: `attention-ask.py` defaults the
// producer to `$CLAUDE_CODE_SESSION_ID` and REFUSES when it is unset, and a launchd job
// runs outside any Claude session. Without it the keeper could post no card at all and
// every lapse would be reported to nobody.
func NewAttentionAskPoster(script string) func(
	ctx context.Context, dedupKey, payload string, options []string,
) string {
	return func(ctx context.Context, dedupKey, payload string, options []string) string {
		argv := make([]string, 0, 9+2*len(options))
		argv = append(argv, "post",
			"--producer-id", FleetKeeperProducerID, "--producer-kind", "cron",
			"--dedup-key", dedupKey, "--payload", payload)
		for _, option := range options {
			argv = append(argv, "--option", option)
		}
		out, _, _, err := runScript(ctx, PythonBin,
			append([]string{expandedDir(script)}, argv...)...)
		if err != nil {
			return ""
		}
		for _, line := range strings.Split(out, "\n") {
			if strings.HasPrefix(line, "ITEM_ID:") {
				return strings.TrimSpace(strings.TrimPrefix(line, "ITEM_ID:"))
			}
		}
		return ""
	}
}
