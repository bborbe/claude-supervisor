// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package livenessoracle

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/liveworkers"
	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
)

// Exit codes, from the Python script.
const (
	// ExitLive is a live session.
	ExitLive = 0
	// ExitAbsent is a proven-dead session.
	ExitAbsent = 1
	// ExitUnknown is a verdict the probe could not decide.
	ExitUnknown = 2
	// ExitAmbiguous is a prefix matching more than one session.
	ExitAmbiguous = 3
	// ExitMalformed is an argument that could not have named a session at all.
	ExitMalformed = 4
)

const (
	heartbeatPath    = "/api/1.0/session-heartbeat"
	ledgerPath       = "/api/1.0/session-ledger"
	endpointDefault  = "http://localhost:18080"
	oracleURLDefault = "http://127.0.0.1:18090/api/1.0/liveness/oracle"
	httpTimeout      = 15 * time.Second
	oracleTimeout    = 15 * time.Second
	readAttempts     = 2
	readRetryDelay   = 250 * time.Millisecond
	// The exit code for a `--check` argument that could not have named a session.
	// Deliberately not 2: argparse already exits 2 for a usage error and `_check`
	// returns UNKNOWN (2) for an empty argument — three facts, three codes.
	malformedCode = ExitMalformed
)

// progName is the script's argv[0] basename as argparse prints it in the usage
// block. It is only ever printed, never executed.
var progName = "liveness-oracle" + ".py"

// usageBlock is Python argparse's usage block for the script's parser, verbatim.
// The parity fixture asserts it byte for byte on a missing `--check` value.
var usageBlock = "usage: " + progName + " [-h] [--check SESSION_ID] [--list]\n" +
	"                          [--endpoint ENDPOINT] [--dir DIR]\n" +
	"                          [--heartbeat-dir HEARTBEAT_DIR] [--ttl TTL] [--json]\n" +
	"                          [--coverage]\n"

// oracleExitByState maps an oracle row's `state` to the script's exit code.
var oracleExitByState = map[string]int{
	"live":      ExitLive,
	"not-live":  ExitAbsent,
	"unknown":   ExitUnknown,
	"ambiguous": ExitAmbiguous,
	"malformed": ExitMalformed,
}

// exitByLivenessState maps the in-process oracle's state to the script's exit code.
var exitByLivenessState = map[pkg.LivenessState]int{
	pkg.LivenessLive:      ExitLive,
	pkg.LivenessNotLive:   ExitAbsent,
	pkg.LivenessUnknown:   ExitUnknown,
	pkg.LivenessAmbiguous: ExitAmbiguous,
	pkg.LivenessMalformed: ExitMalformed,
}

// args is the parsed command line, mirroring the script's argparse parser.
type args struct {
	checkSet     bool
	check        string
	list         bool
	endpoint     string
	dir          string
	heartbeatDir string
	heartbeatSet bool
	ttl          int
	ttlSet       bool
	json         bool
	coverage     bool
}

// Run executes the liveness-oracle CLI and returns its exit code.
func Run(ctx context.Context, argv []string, stdout, stderr io.Writer) int {
	parsed, code, handled := parseArgs(argv, stdout, stderr)
	if handled {
		return code
	}
	if parsed.heartbeatSet || parsed.ttlSet {
		fmt.Fprintln(stderr, "WARNING — --heartbeat-dir and --ttl are NOT honoured: the "+
			"session-heartbeat endpoint computes freshness itself, and the unreadable-endpoint "+
			"fallback reads the headless store at its own default location, not the one passed here")
	}
	if parsed.coverage {
		return runCoverage(ctx, parsed, stdout, stderr)
	}
	if parsed.checkSet {
		return runCheck(ctx, parsed, stdout, stderr)
	}
	return runList(ctx, parsed, stdout, stderr)
}

// parseArgs reads the script's flags with argparse's contract: `--flag value`
// and `--flag=value` both accepted, a missing value or unknown flag is exit 2
// with the argparse usage block on stderr.
func parseArgs(argv []string, stdout, stderr io.Writer) (args, int, bool) {
	var parsed args
	unrecognized := make([]string, 0)
	for index := 0; index < len(argv); index++ {
		token := argv[index]
		if token == "-h" || token == "--help" {
			printHelp(stdout)
			return parsed, 0, true
		}
		if !strings.HasPrefix(token, "--") {
			unrecognized = append(unrecognized, token)
			continue
		}
		name, value, hasValue := splitFlag(token)
		switch name {
		case "--list", "--json", "--coverage":
			if hasValue {
				return parsed, argparseError(
					stderr, "argument "+name+": ignored explicit argument "+pythonRepr(value),
				), true
			}
			applyBoolFlag(&parsed, name)
		case "--check", "--endpoint", "--dir", "--heartbeat-dir", "--ttl":
			next, ok := flagValue(value, hasValue, argv, &index)
			if !ok {
				return parsed, argparseError(stderr, "argument "+name+": expected one argument"), true
			}
			if !assignValue(&parsed, name, next, stderr) {
				return parsed, 2, true
			}
		default:
			unrecognized = append(unrecognized, token)
		}
	}
	if len(unrecognized) > 0 {
		return parsed, argparseError(stderr, "unrecognized arguments: "+strings.Join(unrecognized, " ")), true
	}
	return parsed, 0, false
}

// splitFlag splits `--name=value` into its name and value; a bare flag returns
// hasValue=false.
func splitFlag(token string) (name, value string, hasValue bool) {
	return strings.Cut(token, "=")
}

// flagValue returns a value-taking flag's argument, consuming the next argv
// element when the value was not given inline. A next token that looks like an
// option is not consumed, so `--check --list` is a missing value.
func flagValue(value string, hasValue bool, argv []string, index *int) (string, bool) {
	if hasValue {
		return value, true
	}
	if *index+1 >= len(argv) {
		return "", false
	}
	next := argv[*index+1]
	if strings.HasPrefix(next, "-") && next != "-" && !isNegativeNumber(next) {
		return "", false
	}
	*index++
	return argv[*index], true
}

// isNegativeNumber reports whether value is a negative numeric literal, which
// argparse accepts as a flag value.
func isNegativeNumber(value string) bool {
	if len(value) < 2 || value[0] != '-' {
		return false
	}
	for _, ch := range value[1:] {
		if (ch < '0' || ch > '9') && ch != '.' {
			return false
		}
	}
	return true
}

// applyBoolFlag sets one boolean flag on the parsed args.
func applyBoolFlag(parsed *args, name string) {
	switch name {
	case "--list":
		parsed.list = true
	case "--json":
		parsed.json = true
	case "--coverage":
		parsed.coverage = true
	}
}

// assignValue stores one parsed flag value; a non-integer `--ttl` is an argparse
// error and returns false.
func assignValue(parsed *args, name, value string, stderr io.Writer) bool {
	switch name {
	case "--check":
		parsed.checkSet = true
		parsed.check = value
	case "--endpoint":
		parsed.endpoint = value
	case "--dir":
		parsed.dir = value
	case "--heartbeat-dir":
		parsed.heartbeatSet = true
		parsed.heartbeatDir = value
	case "--ttl":
		parsed.ttlSet = true
		number, err := strconv.Atoi(value)
		if err != nil {
			argparseError(stderr, fmt.Sprintf("argument --ttl: invalid int value: '%s'", value))
			return false
		}
		parsed.ttl = number
	}
	return true
}

// argparseError writes the usage block and the error line to stderr and returns
// the argparse exit code 2.
func argparseError(stderr io.Writer, message string) int {
	fmt.Fprintf(stderr, "%s%s: error: %s\n", usageBlock, progName, message)
	return 2
}

// helpBody is argparse's help text after the usage block, verbatim.
var helpBody = "\nIs this session id live? (session-heartbeat endpoint)\n" +
	"\noptions:\n" +
	"  -h, --help            show this help message and exit\n" +
	"  --check SESSION_ID    full id or an 8-char prefix\n" +
	"  --list                print every live session\n" +
	"  --endpoint ENDPOINT   override the attention store base URL (default\n" +
	"                        $ATTENTION_STORE_URL, else http://localhost:18080) — a\n" +
	"                        test points this at a fixture server\n" +
	"  --dir DIR             override the identity registry path — the source of\n" +
	"                        the `--list` name, formerNames and cwd fields\n" +
	"  --heartbeat-dir HEARTBEAT_DIR\n" +
	"                        accepted for backward compatibility and NOT honoured.\n" +
	"                        The session-heartbeat endpoint computes freshness\n" +
	"                        itself, and when that endpoint is unreadable the\n" +
	"                        fallback reads the headless store at ITS default\n" +
	"                        location — never the directory passed here. A caller\n" +
	"                        relying on this flag is reading a store it did not\n" +
	"                        choose.\n" +
	"  --ttl TTL             accepted for backward compatibility; the endpoint\n" +
	"                        computes freshness itself\n" +
	"  --json                with --list, emit the records as JSON — the shape\n" +
	"                        `/supervisor:open` reads to resolve a topic's manager,\n" +
	"                        so it stops opening the registry itself\n" +
	"  --coverage            print the countable stamp-coverage state — how many\n" +
	"                        live sessions the endpoint reports, how many the\n" +
	"                        identity registry holds, and the difference — and exit\n" +
	"                        non-zero while a registry-live session has no live\n" +
	"                        endpoint row (the state in which ABSENT is unsafe)\n"

// printHelp writes argparse's help to stdout.
func printHelp(stdout io.Writer) {
	fmt.Fprint(stdout, usageBlock)
	fmt.Fprint(stdout, helpBody)
}

// endpointBase resolves the attention store base URL: `--endpoint`, then
// `$ATTENTION_STORE_URL`, then localhost:18080; a trailing slash is stripped.
func endpointBase(override string) string {
	base := override
	if base == "" {
		base = os.Getenv("ATTENTION_STORE_URL")
	}
	if base == "" {
		base = endpointDefault
	}
	return strings.TrimRight(base, "/")
}

// oracleURL resolves the wrapper's oracle endpoint from the environment.
func oracleURL() string {
	if value := os.Getenv("WRAPPER_LIVENESS_ORACLE_URL"); value != "" {
		return value
	}
	return oracleURLDefault
}

// dirOrDefault renders the identity registry path for a message.
func dirOrDefault(dir string) string {
	if dir == "" {
		return "default path"
	}
	return dir
}

// runCheck is the `--check <id>` path: one verdict on stdout or stderr and the
// verdict's exit code.
func runCheck(ctx context.Context, parsed args, stdout, stderr io.Writer) int {
	if parsed.check != "" && !pkg.IsSessionID(parsed.check) {
		fmt.Fprintf(stderr, "MALFORMED — %s is not a single session id: the argument is "+
			"malformed (expected one id, or a prefix of one — 8+ lowercase alphanumerics, "+
			"hyphens only at UUID separator positions)\n", pythonRepr(parsed.check))
		return malformedCode
	}
	code, message := oracleCheck(ctx, parsed)
	switch code {
	case ExitLive:
		fmt.Fprintf(stdout, "LIVE — %s\n", message)
	case ExitAbsent:
		fmt.Fprintf(stderr, "ABSENT — %s\n", message)
	case ExitAmbiguous:
		fmt.Fprintf(stderr, "AMBIGUOUS — %s\n", message)
	default:
		fmt.Fprintf(stderr, "UNKNOWN — %s\n", message)
	}
	return code
}

// oracleCheck asks the wrapper's oracle endpoint for the id and falls back to
// the in-process oracle when the endpoint is unreachable or answers `unknown`.
func oracleCheck(ctx context.Context, parsed args) (int, string) {
	sid := strings.ToLower(strings.TrimSpace(parsed.check))
	if sid == "" {
		return ExitUnknown, "no session id given"
	}
	rows, ok := oracleRows(ctx, sid)
	if !ok {
		return localCheck(ctx, parsed)
	}
	if row, found := rows[sid]; found {
		return oracleRowVerdict(ctx, parsed, row, sid)
	}
	matches := make([]string, 0)
	for key := range rows {
		if strings.HasPrefix(strings.ToLower(key), sid) {
			matches = append(matches, key)
		}
	}
	if len(matches) > 1 {
		short := make([]string, 0, len(matches))
		for _, match := range matches {
			if len(match) > 12 {
				match = match[:12]
			}
			short = append(short, match)
		}
		sort.Strings(short)
		return ExitAmbiguous, fmt.Sprintf("%d session ids match %s — pass a longer id: %s",
			len(matches), sid, strings.Join(short, ", "))
	}
	if len(matches) == 0 {
		return localCheck(ctx, parsed)
	}
	return oracleRowVerdict(ctx, parsed, rows[matches[0]], sid)
}

// oracleRowVerdict maps one oracle row to the exit code and message; an unknown
// state falls back to the in-process oracle, as the Python's `_oracle_check` does.
func oracleRowVerdict(
	ctx context.Context,
	parsed args,
	row map[string]any,
	sid string,
) (int, string) {
	state, _ := row["state"].(string)
	code, ok := oracleExitByState[state]
	if !ok {
		return ExitUnknown, fmt.Sprintf("the liveness oracle answered an unusable state %s for %s",
			pythonReprAny(row["state"]), sid)
	}
	if code == ExitUnknown {
		return localCheck(ctx, parsed)
	}
	message, _ := row["message"].(string)
	if message == "" {
		message, _ = row["session_id"].(string)
	}
	if message == "" {
		message = sid
	}
	return code, message
}

// oracleRows asks the oracle endpoint for the rows. A full id (>= 32 chars) is
// requested filtered; a failed filtered read falls back to the whole list.
func oracleRows(ctx context.Context, sid string) (map[string]map[string]any, bool) {
	client := &http.Client{Timeout: oracleTimeout}
	base := oracleURL()
	if len(sid) >= 32 {
		query := url.Values{}
		query.Set("session", sid)
		if rows, ok := fetchOracle(ctx, client, base+"?"+query.Encode()); ok {
			return rows, true
		}
	}
	return fetchOracle(ctx, client, base)
}

// fetchOracle GETs the oracle URL and maps rows by session id. Any transport
// error, non-200 or non-list body answers false — never a fabricated empty map.
func fetchOracle(
	ctx context.Context,
	client *http.Client,
	url string,
) (map[string]map[string]any, bool) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, false
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, false
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, false
	}
	var payload any
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		return nil, false
	}
	list, ok := payload.([]any)
	if !ok {
		return nil, false
	}
	rows := make(map[string]map[string]any, len(list))
	for _, item := range list {
		row, ok := item.(map[string]any)
		if !ok {
			continue
		}
		sessionID, ok := row["session_id"].(string)
		if !ok {
			continue
		}
		rows[sessionID] = row
	}
	return rows, true
}

// localCheck answers from the in-process oracle when the oracle endpoint is
// unreachable or answers `unknown`.
func localCheck(ctx context.Context, parsed args) (int, string) {
	now := libtime.NewCurrentDateTime()
	base := endpointBase(parsed.endpoint)
	sources := pkg.OracleProbeSources{
		Registry:    pkg.NewSessionIdentityRegistry(parsed.dir),
		RegistryDir: parsed.dir,
		Heartbeats:  pkg.NewHeartbeatClient(base, nil),
		Records:     pkg.NewSessionRecordReader(base, nil),
		PS:          pkg.NewPsReader(pkg.OraclePsTimeout),
		Cluster: pkg.NewClusterSource(
			pkg.ClusterHeartbeatDir(), pkg.ClusterReachabilityTTL, now,
		),
		Transcript: pkg.NewTranscriptSource(pkg.DefaultProjectsDir(), now),
	}
	result := pkg.InProcessOracleVerdict(ctx, sources, parsed.check)
	code, ok := exitByLivenessState[result.State]
	if !ok {
		return ExitUnknown, result.Message
	}
	return code, result.Message
}

// listRecord is one row of the `--list --json` payload; field order matches the
// Python dict's insertion order so the JSON is byte-identical.
type listRecord struct {
	SessionID   string   `json:"sessionId"`
	PID         *int     `json:"pid"`
	Status      string   `json:"status"`
	Name        string   `json:"name"`
	FormerNames []string `json:"formerNames"`
	Cwd         string   `json:"cwd"`
	NameSource  string   `json:"nameSource"`
	Alive       bool     `json:"alive"`
	Source      string   `json:"source"`
	State       string   `json:"state"`
	AgeSeconds  any      `json:"age_seconds"`
	Degraded    bool     `json:"degraded"`
}

// runList is the `--list` / `--list --json` path.
func runList(ctx context.Context, parsed args, stdout, stderr io.Writer) int {
	client := &http.Client{Timeout: httpTimeout}
	rows, ok := readEndpoint(ctx, client, parsed.endpoint, stderr)
	if !ok {
		return runListDegraded(parsed, stdout, stderr)
	}
	liveRows := liveHeartbeatRows(rows)
	verdict, line := safeUnstamped(ctx, client, parsed, stderr)
	if verdict == ExitUnknown {
		fmt.Fprintf(stderr, "UNKNOWN — the stamp-coverage measurement could not be taken (%s), "+
			"so this list cannot be presented as the whole live fleet\n", line)
		return ExitUnknown
	}
	identity, ok := sessionidentity.NewRegistry(parsed.dir).Read()
	if !ok {
		fmt.Fprintf(stderr, "UNKNOWN — cannot read the identity registry (%s)\n", dirOrDefault(parsed.dir))
		return ExitUnknown
	}
	payload, registryLive, degraded := listPayload(identity, liveRows)
	return renderList(parsed, payload, registryLive, degraded, stdout, stderr)
}

// runListDegraded is the `--list` fallback when the heartbeat endpoint could
// not be read: the registry and the headless store answer, every row degraded.
func runListDegraded(
	parsed args,
	stdout, stderr io.Writer,
) int {
	identity, ok := sessionidentity.NewRegistry(parsed.dir).Read()
	if !ok {
		fmt.Fprintf(stderr, "UNKNOWN — the session-heartbeat endpoint at %s is unreadable and "+
			"the identity registry (%s) could not be read either, so no channel answers\n",
			endpointBase(parsed.endpoint), dirOrDefault(parsed.dir))
		return ExitUnknown
	}
	fmt.Fprintf(stderr, "WARNING — the session-heartbeat endpoint at %s is unreadable; this list "+
		"is built from the identity registry and the headless heartbeat store. Every row is "+
		"degraded, and cluster/a2a sessions are absent from it.\n", endpointBase(parsed.endpoint))
	payload, registryLive, _ := listPayload(identity, nil)
	known := make(map[string]bool, len(payload))
	for _, record := range payload {
		known[record.SessionID] = true
	}
	for _, sid := range headlessLiveIDs() {
		if known[sid] {
			continue
		}
		payload = append(payload, listRecord{
			SessionID: sid, FormerNames: []string{}, Alive: true,
			Source: "headless", State: "live", Degraded: true,
		})
	}
	if len(payload) == 0 {
		fmt.Fprintf(stderr, "UNKNOWN — the session-heartbeat endpoint at %s is unreadable and the "+
			"on-disk channels hold no live session, so an empty list here is a measurement this "+
			"probe could not take, not an empty fleet\n", endpointBase(parsed.endpoint))
		return ExitUnknown
	}
	return renderList(parsed, payload, registryLive, len(payload), stdout, stderr)
}

// renderList prints the counts line and the payload in the requested shape.
func renderList(
	parsed args,
	payload []listRecord,
	registryLive, degraded int,
	stdout, stderr io.Writer,
) int {
	fmt.Fprintf(stderr, "rows=%d registry_live=%d degraded=%d\n", len(payload), registryLive, degraded)
	if len(payload) == 0 {
		if parsed.json {
			fmt.Fprintln(stdout, "[]")
			return ExitLive
		}
		fmt.Fprintln(stdout, "no live sessions on the session-heartbeat endpoint")
		return ExitLive
	}
	if parsed.json {
		_ = writePythonJSON(stdout, payload)
		return ExitLive
	}
	records := append([]listRecord(nil), payload...)
	sort.Slice(records, func(i, j int) bool { return records[i].SessionID < records[j].SessionID })
	for _, record := range records {
		where := "age " + pythonValue(record.AgeSeconds) + "s"
		if record.PID != nil {
			where = fmt.Sprintf("pid %d", *record.PID)
		}
		name := record.Name
		if name == "" {
			name = "(no name)"
		}
		mark := ""
		if record.Degraded {
			mark = "  DEGRADED (no live heartbeat row)"
		}
		fmt.Fprintf(stdout, "%s  %s  %s  [%s]%s\n",
			record.SessionID, where, name, record.Source, mark)
	}
	return ExitLive
}

// writePythonJSON writes v as Python's `json.dump(v, sys.stdout, indent=2)` does:
// two-space indent, HTML characters raw, every non-ASCII rune escaped as
// `\uXXXX` (ensure_ascii=True).
func writePythonJSON(w io.Writer, v any) error {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(v); err != nil {
		return err
	}
	_, err := w.Write(escapeJSONNonASCII(buffer.Bytes()))
	return err
}

// escapeJSONNonASCII rewrites every non-ASCII rune as Python's
// ensure_ascii=True does, using a surrogate pair above U+FFFF.
func escapeJSONNonASCII(raw []byte) []byte {
	var out bytes.Buffer
	out.Grow(len(raw))
	for index := 0; index < len(raw); {
		if raw[index] < utf8.RuneSelf {
			out.WriteByte(raw[index])
			index++
			continue
		}
		r, size := utf8.DecodeRune(raw[index:])
		if r > 0xFFFF {
			hi, lo := utf16.EncodeRune(r)
			fmt.Fprintf(&out, `\u%04x\u%04x`, hi, lo)
		} else {
			fmt.Fprintf(&out, `\u%04x`, r)
		}
		index += size
	}
	return out.Bytes()
}

// liveHeartbeatRows keeps the endpoint rows that are live session records.
func liveHeartbeatRows(rows []any) []map[string]any {
	live := make([]map[string]any, 0, len(rows))
	for _, item := range rows {
		row, ok := item.(map[string]any)
		if !ok {
			continue
		}
		sid, _ := row["session_id"].(string)
		if sid == "" {
			continue
		}
		if flag, ok := row["live"].(bool); ok && flag {
			live = append(live, row)
		}
	}
	return live
}

// listPayload builds the roster records, mirroring `_list_payload`: every
// registry-live session (degraded when no live heartbeat row backs it) plus
// endpoint-only live rows.
func listPayload(
	identity map[string]sessionidentity.Entry,
	liveRows []map[string]any,
) ([]listRecord, int, int) {
	liveByID := make(map[string]map[string]any, len(liveRows))
	for _, row := range liveRows {
		sid, _ := row["session_id"].(string)
		if sid != "" {
			liveByID[sid] = row
		}
	}
	sessionIDs := make([]string, 0, len(identity))
	for sid := range identity {
		sessionIDs = append(sessionIDs, sid)
	}
	sort.Strings(sessionIDs)
	payload := make([]listRecord, 0, len(identity)+len(liveRows))
	registryLive := 0
	for _, sid := range sessionIDs {
		entry := identity[sid]
		if entry.Alive != nil && !*entry.Alive {
			continue
		}
		registryLive++
		row, found := liveByID[sid]
		delete(liveByID, sid)
		payload = append(payload, registryRecord(sid, entry, row, found))
	}
	endpointIDs := make([]string, 0, len(liveByID))
	for sid := range liveByID {
		endpointIDs = append(endpointIDs, sid)
	}
	sort.Strings(endpointIDs)
	for _, sid := range endpointIDs {
		row := liveByID[sid]
		payload = append(payload, listRecord{
			SessionID:   sid,
			FormerNames: []string{},
			Alive:       true,
			Source:      stringOr(row["source"], "heartbeat"),
			State:       stringOr(row["state"], "live"),
			AgeSeconds:  row["age_seconds"],
		})
	}
	degraded := 0
	for _, record := range payload {
		if record.Degraded {
			degraded++
		}
	}
	return payload, registryLive, degraded
}

// registryRecord builds the payload record for one registry-live session.
func registryRecord(
	sid string,
	entry sessionidentity.Entry,
	row map[string]any,
	found bool,
) listRecord {
	var pid *int
	if entry.PID != 0 {
		value := entry.PID
		pid = &value
	}
	formerNames := entry.FormerNames
	if formerNames == nil {
		formerNames = []string{}
	}
	record := listRecord{
		SessionID:   sid,
		PID:         pid,
		Status:      entry.Status,
		Name:        entry.Name,
		FormerNames: formerNames,
		Cwd:         entry.CWD,
		NameSource:  entry.NameSource,
		Alive:       true,
		Source:      "none",
		State:       "unstamped",
		Degraded:    true,
	}
	if found {
		record.Source = stringOr(row["source"], "none")
		record.State = stringOr(row["state"], "unstamped")
		record.AgeSeconds = row["age_seconds"]
		record.Degraded = false
	}
	return record
}

// stringOr returns value when it is a non-empty string, else fallback.
func stringOr(value any, fallback string) string {
	if text, ok := value.(string); ok && text != "" {
		return text
	}
	return fallback
}

// headlessLiveIDs returns the live session ids the headless heartbeat store
// holds, sorted; an unreadable store answers no ids.
func headlessLiveIDs() []string {
	now := libtime.NewCurrentDateTime().Now().Time()
	workers, ok := liveworkers.ReadLive(
		liveworkers.HeartbeatDir(), time.Duration(liveworkers.TTLSeconds)*time.Second, now,
	)
	if !ok {
		return nil
	}
	ids := make([]string, 0, len(workers))
	for _, worker := range workers {
		if worker.State == liveworkers.StateLive && worker.SessionID != "" {
			ids = append(ids, worker.SessionID)
		}
	}
	sort.Strings(ids)
	return ids
}

// safeUnstamped is `unstamped()` guarded: an unreadable endpoint, ledger or
// registry answers UNKNOWN rather than a fabricated pass.
func safeUnstamped(
	ctx context.Context,
	client *http.Client,
	parsed args,
	stderr io.Writer,
) (int, string) {
	rows, ok := readEndpoint(ctx, client, parsed.endpoint, stderr)
	if !ok {
		return ExitUnknown, "UNKNOWN — cannot read the session-heartbeat endpoint at " +
			endpointBase(parsed.endpoint)
	}
	identity, ok := sessionidentity.NewRegistry(parsed.dir).Read()
	if !ok {
		return ExitUnknown, "UNKNOWN — cannot read the identity registry (" +
			dirOrDefault(parsed.dir) + ")"
	}
	ledger, ok := readLedger(ctx, client, parsed.endpoint, stderr)
	if !ok {
		return ExitUnknown, "UNKNOWN — cannot read the session-ledger endpoint at " +
			endpointBase(parsed.endpoint)
	}
	stamped := make(map[string]bool)
	for _, item := range rows {
		row, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if sid, ok := row["session_id"].(string); ok && sid != "" {
			stamped[sid] = true
		}
	}
	registryLive := make(map[string]bool, len(identity))
	for sid, entry := range identity {
		if entry.Alive == nil || *entry.Alive {
			registryLive[sid] = true
		}
	}
	expected, missing := 0, 0
	for sid := range registryLive {
		if !ledger[sid] {
			continue
		}
		expected++
		if !stamped[sid] {
			missing++
		}
	}
	verdict := ExitLive
	if missing > 0 {
		verdict = ExitAbsent
	}
	line := fmt.Sprintf("unstamped=%d ledger_workers=%d registry_live=%d",
		missing, expected, len(registryLive))
	return verdict, line
}

// readLedger fetches the session-ledger endpoint and returns its session ids.
func readLedger(
	ctx context.Context,
	client *http.Client,
	endpoint string,
	stderr io.Writer,
) (map[string]bool, bool) {
	payload, ok := readListWithRetry(
		ctx, client, endpointBase(endpoint)+ledgerPath, "session-ledger", stderr,
	)
	if !ok {
		return nil, false
	}
	ledger := make(map[string]bool, len(payload))
	for _, item := range payload {
		row, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if sid, ok := row["session_id"].(string); ok && sid != "" {
			ledger[sid] = true
		}
	}
	return ledger, true
}

// readEndpoint reads the session-heartbeat list route with the script's retry.
func readEndpoint(
	ctx context.Context,
	client *http.Client,
	endpoint string,
	stderr io.Writer,
) ([]any, bool) {
	return readListWithRetry(
		ctx, client, endpointBase(endpoint)+heartbeatPath, "session-heartbeat", stderr,
	)
}

// readListWithRetry GETs a JSON array endpoint with the script's retry, logging
// each failed attempt and the final cause with elapsed milliseconds.
func readListWithRetry(
	ctx context.Context,
	client *http.Client,
	target, what string,
	stderr io.Writer,
) ([]any, bool) {
	started := time.Now()
	cause := "the read was never attempted"
	for attempt := 1; attempt <= readAttempts; attempt++ {
		if attempt > 1 {
			select {
			case <-ctx.Done():
				return nil, false
			case <-time.After(readRetryDelay):
			}
		}
		payload, failure := readOnce(ctx, client, target)
		if payload != nil {
			return payload, true
		}
		cause = failure
		if attempt < readAttempts {
			logReadFailure(stderr, what,
				fmt.Sprintf("%s (attempt %d of %d, retrying)", cause, attempt, readAttempts),
				started)
		}
	}
	logReadFailure(stderr, what, cause, started)
	return nil, false
}

// readOnce performs one list read and returns the payload or its cause.
func readOnce(ctx context.Context, client *http.Client, target string) ([]any, string) {
	status, payload, err := getJSON(ctx, client, target)
	if err != nil {
		return nil, describeReadFailure(err)
	}
	if status != http.StatusOK {
		return nil, fmt.Sprintf("HTTP %d", status)
	}
	list, ok := payload.([]any)
	if !ok {
		return nil, fmt.Sprintf("unparseable body: expected a JSON array, got %s",
			pythonTypeName(payload))
	}
	return list, ""
}

// pythonTypeName renders a decoded JSON value's Python type name.
func pythonTypeName(value any) string {
	switch value.(type) {
	case nil:
		return "NoneType"
	case map[string]any:
		return "dict"
	case []any:
		return "list"
	case string:
		return "str"
	case bool:
		return "bool"
	case float64:
		return "float"
	default:
		return fmt.Sprintf("%T", value)
	}
}

// getJSON performs one GET and returns the status and decoded body.
func getJSON(ctx context.Context, client *http.Client, target string) (int, any, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, nil, err
	}
	request.Header.Set("Accept", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return response.StatusCode, nil, err
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return response.StatusCode, nil, nil
	}
	var payload any
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		if response.StatusCode >= http.StatusBadRequest {
			return response.StatusCode, nil, nil
		}
		return response.StatusCode, nil, err
	}
	return response.StatusCode, payload, nil
}

// describeReadFailure renders a transport failure in the script's vocabulary:
// timeout, an errno name, or an unparseable-body cause.
func describeReadFailure(err error) string {
	if os.IsTimeout(err) {
		return "timeout"
	}
	var netErr net.Error
	if stderrors.As(err, &netErr) && netErr.Timeout() {
		return "timeout"
	}
	switch {
	case stderrors.Is(err, syscall.ECONNREFUSED):
		return "ECONNREFUSED (connection refused)"
	case stderrors.Is(err, syscall.ECONNRESET):
		return "ECONNRESET (connection reset by peer)"
	case stderrors.Is(err, syscall.EHOSTUNREACH):
		return "EHOSTUNREACH (no route to host)"
	case stderrors.Is(err, syscall.ENETUNREACH):
		return "ENETUNREACH (network is unreachable)"
	}
	var syntaxErr *json.SyntaxError
	if stderrors.As(err, &syntaxErr) {
		return "unparseable body: " + err.Error()
	}
	return err.Error()
}

// logReadFailure writes the script's read-failure line to stderr.
func logReadFailure(stderr io.Writer, what, cause string, started time.Time) {
	elapsed := time.Since(started).Milliseconds()
	fmt.Fprintf(stderr, "%s read failed after %d ms: %s\n", what, elapsed, cause)
}

// coverageMiss is one classified missing session in the `--coverage` report.
type coverageMiss struct {
	SessionID  string
	Cause      string
	AgeSeconds any
	FoundAs    string
}

// MarshalJSON keeps the Python entry shape: `age_seconds` appears on expired
// misses (even when null), `found_as` on key-mismatch misses.
func (m coverageMiss) MarshalJSON() ([]byte, error) {
	switch m.Cause {
	case "expired":
		return json.Marshal(struct {
			SessionID  string `json:"session_id"`
			Cause      string `json:"cause"`
			AgeSeconds any    `json:"age_seconds"`
		}{SessionID: m.SessionID, Cause: m.Cause, AgeSeconds: m.AgeSeconds})
	case "key-mismatch":
		return json.Marshal(struct {
			SessionID string `json:"session_id"`
			Cause     string `json:"cause"`
			FoundAs   string `json:"found_as"`
		}{SessionID: m.SessionID, Cause: m.Cause, FoundAs: m.FoundAs})
	default:
		return json.Marshal(struct {
			SessionID string `json:"session_id"`
			Cause     string `json:"cause"`
		}{SessionID: m.SessionID, Cause: m.Cause})
	}
}

// coveragePayload is the `--coverage --json` document.
type coveragePayload struct {
	Verdict string         `json:"verdict"`
	Line    string         `json:"line"`
	Misses  []coverageMiss `json:"misses"`
}

// runCoverage is the `--coverage` path: endpoint-live vs registry-live counts.
func runCoverage(ctx context.Context, parsed args, stdout, stderr io.Writer) int {
	client := &http.Client{Timeout: httpTimeout}
	verdict, line, misses := coverageReport(ctx, client, parsed, stderr)
	if verdict == ExitUnknown {
		fmt.Fprintln(stderr, line)
		return verdict
	}
	if parsed.json {
		name := "complete"
		if verdict != ExitLive {
			name = "incomplete"
		}
		if misses == nil {
			misses = []coverageMiss{}
		}
		_ = writePythonJSON(stdout, coveragePayload{Verdict: name, Line: line, Misses: misses})
		return verdict
	}
	fmt.Fprintln(stdout, line)
	return verdict
}

// coverageReport compares the endpoint's live rows against the identity
// registry's non-dead sessions and classifies every miss.
func coverageReport(
	ctx context.Context,
	client *http.Client,
	parsed args,
	stderr io.Writer,
) (int, string, []coverageMiss) {
	rows, ok := readEndpoint(ctx, client, parsed.endpoint, stderr)
	if !ok {
		return ExitUnknown, "UNKNOWN — cannot read the session-heartbeat endpoint at " +
			endpointBase(parsed.endpoint), nil
	}
	identity, ok := sessionidentity.NewRegistry(parsed.dir).Read()
	if !ok {
		return ExitUnknown, "UNKNOWN — cannot read the identity registry (" +
			dirOrDefault(parsed.dir) + ")", nil
	}
	byID := indexCoverageRows(rows)
	endpointLive := liveIDsFromRows(byID)
	registryLive := registryLiveIDs(identity)
	missing := missingIDs(registryLive, endpointLive)
	misses := make([]coverageMiss, 0, len(missing))
	for _, sid := range missing {
		misses = append(misses, missCause(sid, byID))
	}
	line := coverageLine(len(endpointLive), len(registryLive), misses)
	verdict := ExitLive
	if len(missing) > 0 {
		verdict = ExitAbsent
	}
	return verdict, line, misses
}

// indexCoverageRows keys the heartbeat rows by session id; a live row wins over
// a stale one for the same id so the classification never depends on row order.
func indexCoverageRows(rows []any) map[string]map[string]any {
	byID := make(map[string]map[string]any)
	for _, item := range rows {
		row, ok := item.(map[string]any)
		if !ok {
			continue
		}
		sid, ok := row["session_id"].(string)
		if !ok || sid == "" {
			continue
		}
		if live, _ := row["live"].(bool); live || byID[sid] == nil {
			byID[sid] = row
		}
	}
	return byID
}

// liveIDsFromRows returns the ids whose endpoint row is live.
func liveIDsFromRows(byID map[string]map[string]any) map[string]bool {
	endpointLive := make(map[string]bool)
	for sid, row := range byID {
		if live, _ := row["live"].(bool); live {
			endpointLive[sid] = true
		}
	}
	return endpointLive
}

// registryLiveIDs returns the sorted non-dead registry session ids.
func registryLiveIDs(identity map[string]sessionidentity.Entry) []string {
	registryLive := make([]string, 0, len(identity))
	for sid, entry := range identity {
		if entry.Alive == nil || *entry.Alive {
			registryLive = append(registryLive, sid)
		}
	}
	sort.Strings(registryLive)
	return registryLive
}

// missingIDs returns the registry-live ids the endpoint holds no live row for.
func missingIDs(registryLive []string, endpointLive map[string]bool) []string {
	missing := make([]string, 0)
	for _, sid := range registryLive {
		if !endpointLive[sid] {
			missing = append(missing, sid)
		}
	}
	return missing
}

// coverageLine renders the `--coverage` counts line with per-cause counts.
func coverageLine(endpointLive, registryLive int, misses []coverageMiss) string {
	counts := map[string]int{"not-registered": 0, "expired": 0, "key-mismatch": 0}
	for _, miss := range misses {
		counts[miss.Cause]++
	}
	return fmt.Sprintf("endpoint_live=%d registry_live=%d missing=%d not-registered=%d "+
		"expired=%d key-mismatch=%d", endpointLive, registryLive, len(misses),
		counts["not-registered"], counts["expired"], counts["key-mismatch"])
}

// missCause classifies why a registry-live session has no live endpoint row.
func missCause(sid string, byID map[string]map[string]any) coverageMiss {
	if row, ok := byID[sid]; ok {
		return coverageMiss{SessionID: sid, Cause: "expired", AgeSeconds: row["age_seconds"]}
	}
	flat := strings.ToLower(strings.ReplaceAll(sid, "-", ""))
	keys := make([]string, 0, len(byID))
	for key := range byID {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if strings.ToLower(strings.ReplaceAll(key, "-", "")) == flat {
			return coverageMiss{SessionID: sid, Cause: "key-mismatch", FoundAs: key}
		}
	}
	return coverageMiss{SessionID: sid, Cause: "not-registered"}
}

// pythonRepr renders a Python `repr()` of a string for the MALFORMED message.
func pythonRepr(value string) string {
	quote := byte('\'')
	if strings.Contains(value, "'") && !strings.Contains(value, "\"") {
		quote = '"'
	}
	var out strings.Builder
	out.WriteByte(quote)
	for _, ch := range value {
		switch ch {
		case '\\':
			out.WriteString(`\\`)
		case '\n':
			out.WriteString(`\n`)
		case '\r':
			out.WriteString(`\r`)
		case '\t':
			out.WriteString(`\t`)
		default:
			switch {
			case ch < 0x80 && ch == rune(quote):
				out.WriteByte('\\')
				out.WriteByte(quote)
			case ch < 0x20 || ch == 0x7f || !unicode.IsPrint(ch):
				if ch <= 0xff {
					fmt.Fprintf(&out, `\x%02x`, ch)
				} else if ch <= 0xffff {
					fmt.Fprintf(&out, `\u%04x`, ch)
				} else {
					fmt.Fprintf(&out, `\U%08x`, ch)
				}
			default:
				out.WriteRune(ch)
			}
		}
	}
	out.WriteByte(quote)
	return out.String()
}

// pythonReprAny renders a Python `%r` of a decoded JSON value.
func pythonReprAny(value any) string {
	switch typed := value.(type) {
	case nil:
		return "None"
	case string:
		return pythonRepr(typed)
	case bool:
		if typed {
			return "True"
		}
		return "False"
	default:
		return fmt.Sprintf("%v", value)
	}
}

// pythonValue renders a decoded JSON scalar the way Python's `%s` does.
func pythonValue(value any) string {
	switch typed := value.(type) {
	case nil:
		return "None"
	case float64:
		if typed == math.Trunc(typed) && !math.IsInf(typed, 0) {
			return strconv.FormatInt(int64(typed), 10)
		}
		return strconv.FormatFloat(typed, 'g', -1, 64)
	default:
		return fmt.Sprintf("%v", value)
	}
}
