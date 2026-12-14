// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// LiveWindow is `who-needs-me.py`'s LIVE_WINDOW: a transcript written within it
// means the session is live. It is the same five minutes the root package's
// unexported liveWindow uses — this package cannot reach that one, and the two
// must not drift, so the value is stated once here with the source named.
const LiveWindow = 5 * time.Minute

// Refuse prints the reason token, then the sentence, and returns exit code 1.
//
// The token is the FIRST line of output — the contract a caller branches on.
// `commands/restart.md` reads Step 1's output this way and treats the first line
// as the verdict, so anything printed before it turns a refusal into a silent
// success.
func Refuse(w io.Writer, reason, detail string) int {
	fmt.Fprintln(w, reason)
	fmt.Fprintf(w, "❌ %s: %s\n", reason, detail)
	return 1
}

// PidForSession returns the `claude` process whose command line carries
// `--resume <sid>`.
//
// ⚠️ Three processes match a resumed session — the wrapper bash, the `cc-*`
// launcher, and the `claude` process itself. Only the last is the session;
// handing a caller a wrapper pid would point a restart at the wrong process.
// ⚠️ Never invent a pid: an unresolvable session returns false and the report
// prints `unknown`.
func PidForSession(sid string) (int, bool) {
	out, err := exec.Command("ps", "-axo", "pid=,command=").Output()
	if err != nil {
		return 0, false
	}
	return ParsePidForSession(string(out), sid)
}

// ParsePidForSession parses `ps -axo pid=,command=` output for sid.
//
// Split out from PidForSession so the scan is testable without a process table.
func ParsePidForSession(psOutput, sid string) (int, bool) {
	for _, line := range strings.Split(psOutput, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		pidTxt, command, _ := strings.Cut(line, " ")
		if !strings.Contains(command, "--resume") {
			continue
		}
		parts := strings.Fields(command)
		idx := indexOfString(parts, "--resume")
		if idx < 0 || idx+1 >= len(parts) || parts[idx+1] != sid {
			continue
		}
		if filepath.Base(parts[0]) != "claude" {
			continue
		}
		pid, err := strconv.Atoi(pidTxt)
		if err != nil {
			return 0, false
		}
		return pid, true
	}
	return 0, false
}

// CwdFromTranscript returns the cwd recorded in the session's first parseable
// transcript line, or "".
//
// ⚠️ Not from the project directory name: that name encodes `/` as `-` and is
// not reversible — `private-personal` itself contains a `-` — so the record is
// the only honest source.
func CwdFromTranscript(projectsRoot, sid string) string {
	dirs, err := os.ReadDir(projectsRoot)
	if err != nil {
		return ""
	}
	for _, dir := range dirs {
		path := filepath.Join(projectsRoot, dir.Name(), sid+".jsonl")
		if _, err := os.Stat(path); err != nil {
			continue
		}
		fh, err := os.Open(path)
		if err != nil {
			continue
		}
		cwd := firstCwdIn(fh)
		_ = fh.Close()
		if cwd != "" {
			return cwd
		}
	}
	return ""
}

// firstCwdIn returns the cwd of the FIRST parseable line, or "".
//
// The Python reads one line and stops whether or not it carried a cwd; scanning
// further would answer a different question than the one the report prints.
func firstCwdIn(r io.Reader) string {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		var rec map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &rec); err != nil {
			continue
		}
		cwd, ok := rec["cwd"].(string)
		if ok && cwd != "" {
			return cwd
		}
		return ""
	}
	return ""
}

// UnregisteredReport renders the report for a live session that carries no
// registry entry, and reports whether one was produced.
//
// ⚠️ Returns false unless the session is provably live, so an unresolvable
// session keeps the `unknown-session-id` refusal. This verb gates a restart: a
// false LIVE would authorise one onto a dead session, which is the direction the
// whole guard exists to keep shut.
func UnregisteredReport(
	sid string,
	age time.Duration,
	ageKnown bool,
	liveWindow time.Duration,
	pid int,
	pidKnown bool,
	cwd string,
) (string, bool) {
	if !ageKnown || age > liveWindow {
		return "", false
	}
	pidTxt := "unknown"
	if pidKnown {
		pidTxt = strconv.Itoa(pid)
	}
	if cwd == "" {
		cwd = "unknown"
	}
	lines := []string{
		fmt.Sprintf("🔄 restart-precheck · session %s · pid %s · (no registry entry)", shortSessionID(sid), pidTxt),
		"   registry: UNREGISTERED",
		fmt.Sprintf(
			"   liveness: LIVE (transcript written %ds ago, LIVE_WINDOW %ds)",
			int(age.Seconds()),
			int(liveWindow.Seconds()),
		),
		"   cwd: " + cwd,
		"   classification: unregistered-live",
	}
	return strings.Join(lines, "\n"), true
}

// ReportInput is everything RenderReport prints. It is a struct rather than a
// long parameter list because the caller already holds every field and the
// report is the only consumer.
type ReportInput struct {
	SessionID  string
	PID        int
	Name       string
	Status     string
	Kind       string
	CWD        string
	Verdict    WorktreeVerdict
	Tracked    []string
	Untracked  int
	Occupants  int
	Age        time.Duration
	AgeKnown   bool
	LiveWindow time.Duration
	Closer     string
	Branch     CloseClassification
}

// RenderReport builds `main`'s report and, when the target is the sole live
// session in a dirty worktree, the refusal token to emit before it.
//
// ⚠️ The report is returned rather than printed, and the refusal token with it,
// because the token must be the FIRST line of stdout: printing the report
// eagerly put it on line 8, which a first-line reader reads as success.
// `commands/restart.md` Step 1 branches on that first line.
func RenderReport(in ReportInput) (report, refusalToken string) {
	lines := []string{
		fmt.Sprintf(
			"🔄 restart-precheck · session %s · pid %d · %s",
			shortSessionID(in.SessionID),
			in.PID,
			pythonRepr(in.Name),
		),
		fmt.Sprintf("   status: %s · kind: %s", in.Status, in.Kind),
		"   cwd: " + orNone(in.CWD),
	}
	worktreeLine := "   worktree: " + string(in.Verdict)
	if len(in.Tracked) > 0 {
		worktreeLine += fmt.Sprintf(" (%d tracked)", len(in.Tracked))
	}
	lines = append(lines, worktreeLine)
	for _, line := range in.Tracked {
		lines = append(lines, "      "+line)
	}
	if in.Untracked > 0 {
		lines = append(lines, fmt.Sprintf("   untracked: %d (noted, does not refuse)", in.Untracked))
	}
	if in.Verdict == WorktreeDirty {
		lines = append(
			lines,
			fmt.Sprintf("   occupants: %d other live session(s) share this worktree", in.Occupants),
		)
	}
	// `int(inf)` raises in Python and crashed the report before the classifier
	// could return `undetermined`. The absent case is a real answer, so it gets
	// its own rendering rather than a cast.
	ageTxt, fresh := "absent", "absent"
	if in.AgeKnown {
		ageTxt = fmt.Sprintf("%ds ago", int(in.Age.Seconds()))
		fresh = "stale"
		if in.Age < in.LiveWindow {
			fresh = "fresh"
		}
	}
	lines = append(
		lines,
		fmt.Sprintf("   transcript: %s (%s, LIVE_WINDOW %ds)", ageTxt, fresh, int(in.LiveWindow.Seconds())),
	)
	lines = append(lines, "   closer: "+in.Closer)
	lines = append(lines, "   classification: "+string(in.Branch))

	if in.Verdict == WorktreeDirty && in.Occupants == 0 {
		return strings.Join(lines, "\n"), "dirty-worktree"
	}
	return strings.Join(lines, "\n"), ""
}

// DirtyWorktreeDetail is the refusal sentence for a solo dirty worktree.
func DirtyWorktreeDetail(sessionID, cwd string, tracked int) string {
	return fmt.Sprintf(
		"session %s is the only live session in %s and that worktree has %d tracked change(s); "+
			"commit or stash them, or the restart strands that work",
		sessionID,
		cwd,
		tracked,
	)
}

// pythonRepr renders a string the way the Python report does (`{name!r}`).
//
// ⚠️ `%q` is NOT the equivalent — Go always quotes with `"`. Python prefers `'`,
// and switches to `"` only when the string holds a `'` and no `"`. A session
// named `The Fleet's …` renders `"The Fleet's …"` there and `'The Fleet\'s …'`
// under a single-quote-only rule, so a byte comparison of the first line fails on
// a cosmetic difference.
func pythonRepr(v string) string {
	quote := "'"
	if strings.Contains(v, "'") && !strings.Contains(v, `"`) {
		quote = `"`
	}
	escaped := strings.ReplaceAll(v, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, quote, `\`+quote)
	return quote + escaped + quote
}

// shortSessionID is the 8-character prefix every report line uses.
func shortSessionID(sid string) string {
	if len(sid) > 8 {
		return sid[:8]
	}
	return sid
}

// orNone renders an empty string as the report's "(none)".
func orNone(v string) string {
	if v == "" {
		return "(none)"
	}
	return v
}

// indexOfString returns the index of want in parts, or -1.
func indexOfString(parts []string, want string) int {
	for i, part := range parts {
		if part == want {
			return i
		}
	}
	return -1
}
