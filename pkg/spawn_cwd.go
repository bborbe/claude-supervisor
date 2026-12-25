// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/bborbe/errors"
	"github.com/golang/glog"
)

// Vault is one entry of `vault-cli config list --output json`.
type Vault struct {
	Name            string `json:"name"`
	Path            string `json:"path"`
	TasksDir        string `json:"tasks_dir"`
	GoalsDir        string `json:"goals_dir"`
	TopicsDir       string `json:"topics_dir"`
	ClaudeScript    string `json:"claude_script"`
	WorkerLauncher  string `json:"worker_launcher"`
	ManagerLauncher string `json:"manager_launcher"`
	// SessionProjectDir is the directory this vault's sessions run in when it is
	// not the vault itself. Every `seibert-*` vault names the same shared
	// directory, because the cc-seibert* launchers cd there rather than into the
	// vault they serve.
	SessionProjectDir string `json:"session_project_dir"`
}

// VaultLister returns the configured vaults.
//
// An interface rather than a direct exec so a test can supply a fixed list: the
// launcher chain is the part worth testing, and shelling out to vault-cli in a
// unit test would make the test depend on the operator's own config.
type VaultLister interface {
	List(ctx context.Context) ([]Vault, error)
}

// ErrVaultListUnreadable reports that the vault list could not be read from
// vault-api — an outage, a non-200, or an undecodable body.
//
// It is a distinct sentinel so a caller can tell "the list could not be read"
// from "the list is empty": an empty list would make every vault name read as
// "not configured", which is a wrong answer with a plausible shape, and the
// caller would refuse a spawn the operator expected to work.
var ErrVaultListUnreadable = errors.New(
	context.Background(),
	"the vault list could not be read",
)

// ErrVaultListCanceled reports that the caller's own context ended before the
// vault list could be read.
//
// It is distinct from ErrVaultListUnreadable on purpose: a caller that gave up (a
// disconnected client, a cancelled tick) must not be reported as an unavailable
// service the call never reached.
var ErrVaultListCanceled = errors.New(
	context.Background(),
	"the vault list read was canceled before finishing",
)

// WorkerTarget is the directory, vault and launcher a spawn resolved to.
type WorkerTarget struct {
	Cwd      string
	Vault    string
	Launcher string
	// Source names the chain step that supplied the launcher, so a spawn's
	// response can say where it came from rather than only what it is.
	Source string
}

// safeLauncher bounds a launcher value to a plain script name or path.
//
// The value is executed by a shell and task frontmatter is writable by workers,
// so anything outside this alphabet is a command injection surface rather than a
// typo.
var safeLauncher = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)

// ResolveWorkerTarget resolves cwd/vault to a directory and a launcher.
//
// Every branch refuses rather than falling back. The failure this prevents is
// measured, not hypothetical: on 2026-10-03 a defaulted cwd started 27 workers
// in the supervisor repo on the wrong model in one batch, and nobody noticed
// until the ledger showed the launcher.
func ResolveWorkerTarget(
	ctx context.Context,
	vaults []Vault,
	cwd string,
	vault string,
	serverCwd string,
) (*WorkerTarget, error) {
	if strings.TrimSpace(cwd) == "" && strings.TrimSpace(vault) == "" {
		return nil, errors.Wrapf(
			ctx,
			ErrUnknownVault,
			"spawn_agent requires `cwd` or `vault`. Omitting both used to default the "+
				"worker to this server's own working directory (%s), with whatever "+
				"launcher happened to match — which is how 27 workers started in the "+
				"supervisor repo on the wrong model in one batch (2026-10-03). Pass "+
				"`vault` (the vault name, which resolves both the launcher and the "+
				"directory) or an explicit `cwd`",
			serverCwd,
		)
	}
	named, err := findVault(ctx, vaults, vault)
	if err != nil {
		return nil, err
	}
	if named != nil {
		return resolveNamedVault(ctx, named, cwd)
	}
	return resolveByCwd(ctx, vaults, cwd, vault)
}

// resolveNamedVault resolves a spawn that named its vault.
//
// The cwd is still honoured when supplied, but only as a refinement of the
// vault's own directory: the launcher comes from the vault, so a worker in a
// directory its launcher does not belong to would run on the wrong model.
func resolveNamedVault(
	ctx context.Context,
	vault *Vault,
	cwd string,
) (*WorkerTarget, error) {
	if strings.TrimSpace(vault.Path) == "" {
		return nil, errors.Wrapf(
			ctx,
			ErrUnknownVault,
			"vault %q has no `path` in vault-cli config, so there is no directory to "+
				"run a worker in",
			vault.Name,
		)
	}
	trimmed := strings.TrimSpace(cwd)
	if trimmed != "" && !within(trimmed, vault.Path) {
		return nil, errors.Wrapf(
			ctx,
			ErrUnknownVault,
			"`cwd` %q is not inside vault %q (%s) — pass one or the other, not both, "+
				"since a worker cannot run in a directory its launcher does not belong to",
			trimmed,
			vault.Name,
			vault.Path,
		)
	}
	resolvedCwd := vault.Path
	if trimmed != "" {
		resolvedCwd = trimmed
	}
	launcher, source, err := launcherForVault(ctx, vault)
	if err != nil {
		return nil, err
	}
	return &WorkerTarget{
		Cwd: resolvedCwd, Vault: vault.Name, Launcher: launcher, Source: source,
	}, nil
}

// resolveByCwd resolves a spawn that named only a directory.
//
// The directory must still fall inside a configured vault, because the launcher
// comes from the vault and not from the directory.
func resolveByCwd(
	ctx context.Context,
	vaults []Vault,
	cwd string,
	vault string,
) (*WorkerTarget, error) {
	trimmed := strings.TrimSpace(cwd)
	if trimmed == "" {
		return nil, errors.Wrapf(ctx, ErrUnknownVault, "vault %q is not configured", vault)
	}
	// The MOST SPECIFIC vault wins, not the first one listed: configured paths can
	// nest (an Obsidian root and a vault inside it), and taking the first match
	// would run a worker under the parent's launcher.
	best := -1
	for i := range vaults {
		if vaults[i].Path == "" || !within(trimmed, vaults[i].Path) {
			continue
		}
		if best == -1 || len(vaults[i].Path) > len(vaults[best].Path) {
			best = i
		}
	}
	if best >= 0 {
		launcher, source, err := launcherForVault(ctx, &vaults[best])
		if err != nil {
			return nil, err
		}
		return &WorkerTarget{
			Cwd: trimmed, Vault: vaults[best].Name, Launcher: launcher, Source: source,
		}, nil
	}
	return nil, errors.Wrapf(
		ctx,
		ErrUnknownVault,
		"cwd %q is outside every configured vault, so no launcher could be resolved "+
			"for it — refusing to spawn rather than falling back to the bare `claude` "+
			"binary. Known vaults: %s. Pass `vault` instead when the worker belongs to "+
			"a vault rather than to a specific directory",
		trimmed,
		vaultNames(vaults),
	)
}

// findVault returns the named vault, or nil when the name is empty.
//
// An unknown NAME is an error; an empty name is not, because the cwd branch may
// still resolve.
func findVault(ctx context.Context, vaults []Vault, vault string) (*Vault, error) {
	name := strings.TrimSpace(vault)
	if name == "" {
		return nil, nil
	}
	for i := range vaults {
		if vaults[i].Name == name {
			return &vaults[i], nil
		}
	}
	return nil, errors.Wrapf(
		ctx,
		ErrUnknownVault,
		"vault %q is not configured — refusing to spawn rather than falling back to "+
			"another vault's launcher. Known vaults: %s",
		name,
		vaultNames(vaults),
	)
}

// launcherForVault picks the launcher and names the chain step that supplied it.
//
// worker_launcher before claude_script: the first is the operator's explicit
// choice of what workers run as, the second is the vault's general launcher.
func launcherForVault(ctx context.Context, vault *Vault) (string, string, error) {
	candidates := []struct{ value, source, key string }{
		{vault.WorkerLauncher, "worker-default", "worker_launcher"},
		{vault.ClaudeScript, "vault", "claude_script"},
	}
	for _, candidate := range candidates {
		value := strings.TrimSpace(candidate.value)
		if value == "" {
			continue
		}
		if err := validateLauncher(ctx, value, candidate.key, vault.Name); err != nil {
			return "", "", err
		}
		return value, candidate.source, nil
	}
	return "", "", errors.Wrapf(
		ctx,
		ErrNoLauncher,
		"vault %q has no `claude_script` in vault-cli config, so there is no launcher "+
			"to start a worker with — refusing rather than falling back to the bare "+
			"`claude` binary, which routes around the router env, the MCP config and "+
			"the model selection that every cc-* script carries",
		vault.Name,
	)
}

// validateLauncher refuses a launcher value that is not a plain script name/path.
func validateLauncher(ctx context.Context, value, key, vaultName string) error {
	if !safeLauncher.MatchString(value) || hasDotDotSegment(value) {
		return errors.Wrapf(
			ctx,
			ErrNoLauncher,
			"launcher %q in vault %q `%s` is not a plain script name or path — refusing "+
				"to spawn, since the value is executed by a shell and frontmatter is "+
				"writable by workers. Use letters, digits, `.`, `_`, `-` and `/` only",
			value,
			vaultName,
			key,
		)
	}
	return nil
}

// hasDotDotSegment reports whether a path climbs out of its directory.
func hasDotDotSegment(value string) bool {
	for segment := range strings.SplitSeq(value, "/") {
		if segment == ".." {
			return true
		}
	}
	return false
}

// within reports whether path is inside root.
//
// Both sides are resolved through symlinks first, because a string comparison
// refuses a path that reaches the same directory by another name: the Obsidian
// vaults are routinely opened through a symlink to the vault's real directory,
// and `/tmp` is `/private/tmp` on macOS. A path that cannot be resolved (it does
// not exist yet) falls back to its absolute form.
func within(path, root string) bool {
	cleanPath, err := resolvePath(path)
	if err != nil {
		return false
	}
	cleanRoot, err := resolvePath(root)
	if err != nil {
		return false
	}
	if cleanPath == cleanRoot {
		return true
	}
	return strings.HasPrefix(cleanPath, cleanRoot+string(os.PathSeparator))
}

// resolvePath returns path with symlinks resolved, falling back to its absolute
// form when it cannot be resolved.
func resolvePath(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err == nil {
		return filepath.Abs(resolved)
	}
	return filepath.Abs(path)
}

// vaultNames renders the configured vault names for a refusal message.
func vaultNames(vaults []Vault) string {
	names := make([]string, 0, len(vaults))
	for _, vault := range vaults {
		names = append(names, vault.Name)
	}
	if len(names) == 0 {
		return "(none configured)"
	}
	return strings.Join(names, ", ")
}

// ParseLauncherModel returns the model a launcher script starts its session with,
// or "" when it cannot be read.
//
// Read from the script rather than from vault-cli config, because the model is
// not in that config at all: a cc-* launcher passes it as an argument
// (`--model "${ANTHROPIC_DEFAULT_OPUS_MODEL}"`) with the value in an `export`
// above. A caller asking "did my worker come up on the right model" cannot answer
// that from the vault name, and the vault name is all the config holds.
//
// Empty rather than a guess when either half is missing: a model reported from a
// failed parse would be worse than no model at all, since the field exists
// precisely so a wrong spawn is visible and a plausible wrong value defeats that.
func ParseLauncherModel(scriptText string) string {
	if strings.TrimSpace(scriptText) == "" {
		return ""
	}
	// A comment can mention `--model` in prose — the real cc-private-deepseek
	// carries "# … a launch that passes no --model inherits the ambient", which a
	// naive scan reads as the model "inherits". Strip whole comment lines before
	// matching so only an executable `--model` can be the answer.
	scriptText = launcherCommentLine.ReplaceAllString(scriptText, "")
	flag := launcherModelFlag.FindStringSubmatch(scriptText)
	if flag == nil {
		return ""
	}
	raw := ""
	for _, group := range flag[1:] {
		if group != "" {
			raw = strings.TrimSpace(group)
			break
		}
	}
	if raw == "" {
		return ""
	}
	reference := launcherModelReference.FindStringSubmatch(raw)
	if reference == nil {
		return raw
	}
	// Two alternatives, so the name sits in whichever group matched: `${VAR}` is
	// group 1, `$VAR` is group 2. Reading only the first silently turns an
	// unbraced reference into the empty name and loses the model.
	name := reference[1]
	if name == "" {
		name = reference[2]
	}
	if name == "" {
		return raw
	}
	assignment := regexp.MustCompile(
		`(?m)^[ \t]*export[ \t]+` + name + `=(?:"([^"]*)"|'([^']*)'|(\S+))`,
	).FindStringSubmatch(scriptText)
	if assignment == nil {
		return ""
	}
	for _, group := range assignment[1:] {
		if group != "" {
			return strings.TrimSpace(group)
		}
	}
	return ""
}

// launcherModelFlag matches `--model` at a whitespace boundary, so a hypothetical
// `--model-name` flag cannot match, in all three quoting shapes.
var launcherModelFlag = regexp.MustCompile(`(?:^|\s)--model[ \t]+(?:"([^"]*)"|'([^']*)'|(\S+))`)

// launcherCommentLine matches a whole shell comment line, so `--model` mentioned
// in prose cannot be mistaken for the flag.
var launcherCommentLine = regexp.MustCompile(`(?m)^[ \t]*#.*$`)

// launcherModelReference matches a whole-value `${VAR}` or `$VAR` expansion.
//
// Anchored on both ends so a literal like `deepseek-v4-flash[1m]` is returned as
// itself rather than being mistaken for a reference.
var launcherModelReference = regexp.MustCompile(`^\$\{([A-Za-z_][A-Za-z0-9_]*)\}$|^\$([A-Za-z_][A-Za-z0-9_]*)$`)

// ResolveLauncherPath returns the absolute path of the executable a launcher
// names, or "" when it cannot be resolved.
//
// A bare name is looked up through PATH, the same rule LauncherModel follows, so
// the script a headless child is exec'd through is the one its model was read
// from. A path is checked for being an executable file. "" rather than an error:
// a headless spawn whose launcher cannot be resolved keeps the bare-`claude`
// path it always had, which is a degraded child, not a refused one.
func ResolveLauncherPath(launcher string) string {
	launcher = strings.TrimSpace(launcher)
	if launcher == "" {
		return ""
	}
	resolved, err := exec.LookPath(launcher)
	if err != nil {
		return ""
	}
	absolute, err := filepath.Abs(resolved)
	if err != nil {
		return ""
	}
	return absolute
}

// launcherPermissionModeCarrier is the variable a cc-* launcher reads as its
// --permission-mode override (bborbe/scripts v0.23.0 and later).
const launcherPermissionModeCarrier = "CC_PERMISSION_MODE"

// launcherPermissionModeReference matches a shell expansion of the carrier
// (`$CC_PERMISSION_MODE` or `${CC_PERMISSION_MODE…}`), so the bare name in prose
// does not count as reading it.
var launcherPermissionModeReference = regexp.MustCompile(`\$\{?` + launcherPermissionModeCarrier + `\b`)

// ExecLauncherPath returns the launcher a headless child may be exec'd through,
// or "" when the child must keep the bare-`claude` path.
//
// On top of ResolveLauncherPath, the script must expand CC_PERMISSION_MODE
// outside a comment line — the same comment strip ParseLauncherModel applies,
// so `# CC_PERMISSION_MODE not supported yet` does not pass. A launcher that ignores it starts its worker in its own
// default (`auto`) while the wrapper reports the mode it resolved — the
// accepted-and-quietly-ignored class this repo refuses — so such a launcher is
// not exec'd. Each fallback is logged as a warning: it is a degraded worker the
// operator should see, not routine noise.
func ExecLauncherPath(launcher string) string {
	resolved := ResolveLauncherPath(launcher)
	if resolved == "" {
		if strings.TrimSpace(launcher) != "" {
			glog.Warningf("launcher %q is not an executable on PATH; headless child falls back to bare claude", launcher)
		}
		return ""
	}
	// #nosec G304 -- the path is the operator's own launcher, resolved from vault-cli config.
	raw, err := os.ReadFile(resolved)
	if err != nil {
		glog.Warningf("launcher %q cannot be read (%v); headless child falls back to bare claude", resolved, err)
		return ""
	}
	code := launcherCommentLine.ReplaceAllString(string(raw), "")
	if !launcherPermissionModeReference.MatchString(code) {
		glog.Warningf(
			"launcher %q does not read %s, so it would ignore the wrapper's permission mode; headless child falls back to bare claude",
			resolved, launcherPermissionModeCarrier,
		)
		return ""
	}
	return resolved
}

// LauncherModel reads a launcher script and returns its model, or "".
//
// No error return: a missing or unreadable launcher is a MISSING MODEL, not a
// failed spawn — the launcher itself may still run, and the model is only a
// diagnostic for "did this worker come up on what I asked for".
func LauncherModel(launcher string) string {
	path := launcher
	if !strings.Contains(path, "/") {
		resolved, err := exec.LookPath(path)
		if err != nil {
			return ""
		}
		path = resolved
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return ParseLauncherModel(string(raw))
}

// taskFolders are the vault folders a task file may live in, in lookup order.
//
// Derived from the row lister's own list rather than restated here. These two
// lists are the same fact — which folders hold a task page — and a second
// hand-kept copy drifts: it did, and `tasks` (what the older vaults such as
// seibert-agent use) reached the lister but not this lookup, so every flagged
// row from those vaults was refused `missing-row` even though the page existed.
var taskFolders = taskDirsFromKindDirs()

// VaultTaskRows is the part of the vault-api client these readers need: one
// vault's task rows, with each row's typed fields already decoded.
//
// A narrow interface declared where it is used rather than a fourth method on
// VaultAPIClient: every existing consumer takes the whole interface, so widening
// it would force a new method onto every test fake in the tree for a call only
// these readers make. It is also what lets a test supply rows without a server.
type VaultTaskRows interface {
	ListVault(ctx context.Context, kind string, vault string) ([]VaultAPIRow, error)
}

// VaultTaskRowsProjected is the optional narrow half of VaultTaskRows: a
// vault-scoped list narrowed to the named JSON fields.
//
// It is an optional interface rather than a second method on VaultTaskRows
// because every test fake in the tree implements VaultTaskRows, and a fake that
// cannot project simply does not satisfy this one — taskRowByTitle then falls
// back to ListVault. HTTPVaultAPIClient satisfies it.
type VaultTaskRowsProjected interface {
	ListVaultFields(
		ctx context.Context,
		kind string,
		vault string,
		fields []string,
	) ([]VaultAPIRow, error)
}

// VaultTaskRecord is one task's fresh record reading: the status and the
// recorded session id the resume guard needs.
type VaultTaskRecord struct {
	Status    string
	SessionID string
}

// VaultTaskRecordReader is the optional single-record half of VaultTaskRows:
// one task's record read instead of the whole vault's task list.
//
// The terminal-resume guard re-reads ONE task's status on every resume, and
// the vault-scoped list it used to read was 3.55 MB projected (measured
// 2026-12-14) — 0.35 s of a 1.14 s FlaggedTick.Run on the 2026-12-21 v0.571.3
// profile. HTTPVaultAPIClient satisfies it via its task record route; a fake
// that cannot read one record falls back to taskRowByTitle.
type VaultTaskRecordReader interface {
	// TaskRecord reads the task whose opaque index id is id (VaultAPIRow.ID), in
	// vault. The record route is keyed by that id, never by the task title.
	TaskRecord(ctx context.Context, vault, id string) (VaultTaskRecord, bool, error)
}

// taskRowLookupFields are the row fields every taskRowByTitle caller reads: the
// title the lookup matches, the status the resume guard checks, the session id
// it compares, and the launcher the headless spawn resolves. Measured
// 2026-12-14: private-personal's task list is 13.98 MB full and 3.55 MB
// projected to these six fields.
var taskRowLookupFields = []string{
	"id",
	"title",
	"status",
	"vault",
	"claude_session_id",
	"launcher",
}

// taskRowByTitle returns the row whose title matches task.
//
// The spawn body carries the task TITLE, never a path, so the title is the only
// join available. An empty title or vault name is refused rather than looked up:
// a caller-supplied name must not be able to match an arbitrary row, and a
// blank vault would list the default vault instead of the one meant.
func taskRowByTitle(
	ctx context.Context,
	rows VaultTaskRows,
	vaultName, task string,
) (VaultAPIRow, bool, error) {
	title := strings.TrimSpace(task)
	vault := strings.TrimSpace(vaultName)
	if title == "" || vault == "" {
		return VaultAPIRow{}, false, nil
	}
	// A nil client is an unreadable index, not "no rows": a daemon started without
	// one must fail closed rather than report that no task claims a session.
	if rows == nil {
		return VaultAPIRow{}, false, ErrVaultAPIUnavailable
	}
	var list []VaultAPIRow
	var err error
	if projected, ok := rows.(VaultTaskRowsProjected); ok {
		list, err = projected.ListVaultFields(ctx, "task", vault, taskRowLookupFields)
	} else {
		list, err = rows.ListVault(ctx, "task", vault)
	}
	if err != nil {
		return VaultAPIRow{}, false, err
	}
	for _, row := range list {
		if strings.TrimSpace(row.Title) == title {
			return row, true, nil
		}
	}
	return VaultAPIRow{}, false, nil
}

// TaskLauncher returns the launcher a task names in its own `launcher:`
// frontmatter, or "" when it names none.
//
// A headless worker never executes a launcher script — the child is a bare
// `claude --print` — so this field is the ONLY per-task model choice the headless
// arm can honour. The value now arrives on the row rather than from a page read,
// which is what removes the task-folder scan from the spawn path.
//
// An outage is returned as an error and "" is a considered "names none": the two
// must not fold together, or an unreadable vault would silently downgrade every
// row to the vault's default launcher.
func TaskLauncher(
	ctx context.Context,
	rows VaultTaskRows,
	vaultName, task string,
) (string, error) {
	row, found, err := taskRowByTitle(ctx, rows, vaultName, task)
	if err != nil {
		return "", err
	}
	if !found {
		return "", nil
	}
	return strings.TrimSpace(row.Launcher), nil
}

// TaskStatus returns the `status:` a task declares, or "" when the task carries
// none.
//
// Empty is deliberately not folded into a verdict here: the caller decides what
// an absent status means, and hiding that decision would make an unreadable task
// look like a considered answer.
func TaskStatus(
	ctx context.Context,
	rows VaultTaskRows,
	vaultName, task string,
) (string, error) {
	row, found, err := taskRowByTitle(ctx, rows, vaultName, task)
	if err != nil {
		return "", err
	}
	if !found {
		return "", nil
	}
	return row.Status, nil
}

// TaskRef is a task file a lookup resolved: its title, its `status:`, its
// opaque index id and the vault it was found in.
type TaskRef struct {
	Title  string
	Status string
	Vault  string
	// ID is the vault-api row's opaque index id — the key the task record route
	// addresses (`/tasks/<id>`), never the title.
	ID string
}

// TaskBySessionID returns the task whose `claude_session_id:` names sessionID,
// or nil when no configured vault holds one.
//
// The session id is the only identity a resume carries in production: the
// keepalive actor calls `spawn_agent(resume=…)` with no `task` and no `vault`, so
// a guard that read only a named task would never fire on the path that matters.
//
// The answer comes from vault-api's rows rather than from opening every task
// page: the id is a typed field on the projection, so the scan that cost ~1.2 s
// cold over 11 281 files is replaced by one vault-scoped list per vault.
//
// An outage is an ERROR, never a nil ref. A nil ref means "no task claims this
// session", which the resume guard allows — so reading an outage as nil would
// let a dead index authorise every resume, which is the opposite of the truth.
func TaskBySessionID(
	ctx context.Context,
	rows VaultTaskRows,
	vaults []Vault,
	sessionID string,
) (*TaskRef, error) {
	id := strings.TrimSpace(sessionID)
	if id == "" {
		return nil, nil
	}
	// No vaults is no place a task page could live, so "no task claims this
	// session" is the honest answer and the scan below is empty. Only a daemon
	// that DOES serve vaults can be blinded by an unreadable index.
	if len(vaults) == 0 {
		return nil, nil
	}
	if rows == nil {
		return nil, ErrVaultAPIUnavailable
	}
	for _, vault := range vaults {
		list, err := rows.ListVault(ctx, "task", vault.Name)
		if err != nil {
			return nil, err
		}
		for _, row := range list {
			if strings.TrimSpace(row.SessionID) != id || strings.TrimSpace(row.Title) == "" {
				continue
			}
			return &TaskRef{Title: row.Title, Status: row.Status, Vault: vault.Name, ID: row.ID}, nil
		}
	}
	return nil, nil
}

// TaskIndex answers "which task does this session hold" from rows already read,
// so a resume does not open every task file in every vault to learn one field.
//
// It is an interface rather than the map itself because the caller that fills it
// (the flagged tick, from the rows it has just fetched) and the caller that reads
// it (the resume guard) are wired separately: a test supplies a fixed index, and
// a daemon that has not read rows yet passes nil, which is a legal no-op.
type TaskIndex interface {
	// Lookup returns the task a session id names, and whether the index answered.
	// A duplicated id is not answered — see NewTaskIndexFromRows.
	Lookup(sessionID string) (TaskRef, bool)
}

// taskIndexFromRows is the TaskIndex built from vault-api rows.
type taskIndexFromRows struct {
	bySession map[string]TaskRef
	// duplicated holds every session id more than one row carries. Such an id is
	// never answered: see NewTaskIndexFromRows for why a map cannot decide it.
	duplicated map[string]struct{}
}

// NewTaskIndexFromRows builds the session-id index from rows the tick has
// already read, so building it costs no extra request.
//
// A row with no `claude_session_id` is skipped — a never-opened page names no
// session, which is the state the tick opens fresh.
//
// ⚠️ An id carried by TWO rows is recorded as duplicated and never answered.
// `taskRefScan` resolves that case by first hit in vault-then-`taskFolders`
// order, and a map cannot reproduce that order, so answering here would be a
// silent behaviour change on the one path this guard exists for. A duplicated id
// is therefore an index MISS and the scan decides, exactly as it does today.
func NewTaskIndexFromRows(rows []VaultAPIRow) TaskIndex {
	// Size the map by the rows that actually carry a session id. Most task rows
	// are never opened, so a capacity of len(rows) allocates buckets for entries
	// the loop then skips: measured 9.11 MiB retained by this index on the
	// 2026-12-17 01:03:01 profile of pid 53635 (v0.514.0, inuse_space 97.83 MiB).
	withSession := 0
	for _, row := range rows {
		if strings.TrimSpace(row.SessionID) != "" {
			withSession++
		}
	}
	index := &taskIndexFromRows{
		bySession: make(map[string]TaskRef, withSession),
	}
	for _, row := range rows {
		id := strings.TrimSpace(row.SessionID)
		if id == "" {
			continue
		}
		if _, seen := index.bySession[id]; seen {
			if index.duplicated == nil {
				index.duplicated = map[string]struct{}{}
			}
			index.duplicated[id] = struct{}{}
			continue
		}
		index.bySession[id] = TaskRef{
			Title:  strings.TrimSpace(row.Title),
			Status: row.Status,
			Vault:  row.Vault,
			ID:     row.ID,
		}
	}
	return index
}

// NewTaskIndexFromIndexRows is NewTaskIndexFromRows over the compact IndexRow
// shape the unfiltered index read decodes into.
func NewTaskIndexFromIndexRows(rows []IndexRow) TaskIndex {
	withSession := 0
	for _, row := range rows {
		if strings.TrimSpace(row.SessionID) != "" {
			withSession++
		}
	}
	index := &taskIndexFromRows{
		bySession: make(map[string]TaskRef, withSession),
	}
	for _, row := range rows {
		id := strings.TrimSpace(row.SessionID)
		if id == "" {
			continue
		}
		if _, seen := index.bySession[id]; seen {
			if index.duplicated == nil {
				index.duplicated = map[string]struct{}{}
			}
			index.duplicated[id] = struct{}{}
			continue
		}
		index.bySession[id] = TaskRef{
			Title:  strings.TrimSpace(row.Title),
			Status: row.Status,
			Vault:  row.Vault,
			ID:     row.ID,
		}
	}
	return index
}

// Lookup implements TaskIndex. A nil receiver answers nothing, so a daemon that
// has never read rows falls through to the scan rather than refusing the resume.
func (i *taskIndexFromRows) Lookup(sessionID string) (TaskRef, bool) {
	if i == nil {
		return TaskRef{}, false
	}
	id := strings.TrimSpace(sessionID)
	if id == "" {
		return TaskRef{}, false
	}
	if _, dup := i.duplicated[id]; dup {
		return TaskRef{}, false
	}
	ref, ok := i.bySession[id]
	if !ok || strings.TrimSpace(ref.Title) == "" {
		return TaskRef{}, false
	}
	return ref, true
}

// TaskRefFromPage re-reads ONE task's row and returns its ref, or nil when the
// row does not carry sessionID.
//
// The index answers identity; this read answers the two things a snapshot cannot.
// The first is the `status:` as it stands now — a page completed after the
// snapshot must not be handed a live worker. The second is whether the id still
// names this page: an index is a snapshot, and this check is what keeps a session
// id that has since moved from being answered by it.
//
// The cost is one record read (VaultTaskRecordReader) rather than the vault's
// whole task list: measured 2026-12-21 on the 240 s profile of v0.571.3, the
// projected list this used to read was 0.35 s of a 1.14 s FlaggedTick.Run.
// The record route is keyed by the row's opaque index id (rowID), never the
// title; an empty id, vault or title refuses rather than reading unscoped.
func TaskRefFromPage(
	ctx context.Context,
	rows VaultTaskRows,
	vaultName, task, rowID, sessionID string,
) (*TaskRef, error) {
	id := strings.TrimSpace(sessionID)
	title := strings.TrimSpace(task)
	if id == "" || title == "" {
		return nil, nil
	}
	if ref, handled, err := taskRefFromRecord(ctx, rows, vaultName, title, rowID, id); handled || err != nil {
		return ref, err
	}
	row, found, err := taskRowByTitle(ctx, rows, vaultName, task)
	if err != nil {
		return nil, err
	}
	if !found || strings.TrimSpace(row.SessionID) != id {
		return nil, nil
	}
	return &TaskRef{Title: row.Title, Status: row.Status, Vault: vaultName, ID: row.ID}, nil
}

// taskRefFromRecord is TaskRefFromPage's single-record fast path. handled is
// true when the record reader answered (or refused); false falls back to the
// title list path.
func taskRefFromRecord(
	ctx context.Context,
	rows VaultTaskRows,
	vaultName, title, rowID, sessionID string,
) (*TaskRef, bool, error) {
	reader, ok := rows.(VaultTaskRecordReader)
	if !ok {
		return nil, false, nil
	}
	vault := strings.TrimSpace(vaultName)
	opaqueID := strings.TrimSpace(rowID)
	// A blank vault is refused rather than read unscoped: the record route would
	// otherwise answer for the default vault, as the list path refuses.
	if vault == "" {
		return nil, true, nil
	}
	// Without the row's opaque id the record route cannot be addressed; the list
	// path still resolves the task by title.
	if opaqueID == "" {
		return nil, false, nil
	}
	record, found, err := reader.TaskRecord(ctx, vault, opaqueID)
	if err != nil {
		return nil, true, err
	}
	if !found || strings.TrimSpace(record.SessionID) != sessionID {
		return nil, true, nil
	}
	return &TaskRef{Title: title, Status: record.Status, Vault: vault, ID: opaqueID}, true, nil
}

// TaskBySessionIDWithIndex answers from index when it holds the session id, and
// falls back to the list when it does not.
//
// Three cases reach the fallback, and all three are deliberate:
//   - the index has no entry (a page written after the rows were read);
//   - the id is duplicated (see NewTaskIndexFromRows);
//   - the one-row read shows the id has moved, or the row is gone.
//
// The answer is the same TaskRef the list returns, with the `status:` taken from
// the current rows rather than from the snapshot. An outage is an error for the
// same reason it is in TaskBySessionID: a nil ref is a verdict, and an outage is
// not one.
func TaskBySessionIDWithIndex(
	ctx context.Context,
	rows VaultTaskRows,
	vaults []Vault,
	holder *TaskIndexHolder,
	sessionID string,
) (*TaskRef, error) {
	id := strings.TrimSpace(sessionID)
	if id == "" {
		return nil, nil
	}
	if ref, ok := lookupTaskRef(holder.Get(), id); ok {
		for _, vault := range vaults {
			if vault.Name != ref.Vault {
				continue
			}
			fresh, err := TaskRefFromPage(ctx, rows, vault.Name, ref.Title, ref.ID, id)
			if err != nil {
				return nil, err
			}
			if fresh != nil {
				holder.RecordHit()
				return fresh, nil
			}
			break
		}
	}
	holder.RecordFallback()
	return TaskBySessionID(ctx, rows, vaults, id)
}

// lookupTaskRef asks the index, tolerating a nil one.
func lookupTaskRef(index TaskIndex, sessionID string) (TaskRef, bool) {
	if index == nil {
		return TaskRef{}, false
	}
	return index.Lookup(sessionID)
}

// TaskHandedOffBySessionID reports whether a task records sessionID as one of its
// past workers while its `claude_session_id:` names a DIFFERENT session — the
// handed-off case, where the row now belongs to a successor.
//
// The membership is read from `metrics_sessions`, never from the task body: an id
// appearing anywhere else in a page is not a claim of ownership. An id that IS the
// task's `claude_session_id:` is an owner, not a handoff — TaskBySessionID answers
// that case, and this returns false for it.
//
// It is a second list, and deliberately so: it runs only when TaskBySessionID
// found no owner, which is already a refusal path, and sharing one list would put
// the ownership answer behind a snapshot the caller could forget to refresh.
//
// An outage is an error, never false: "no successor owns it" is a verdict, and an
// unreadable index cannot support one.
func TaskHandedOffBySessionID(
	ctx context.Context,
	rows VaultTaskRows,
	vaults []Vault,
	sessionID string,
) (bool, error) {
	id := strings.TrimSpace(sessionID)
	if id == "" {
		return false, nil
	}
	if len(vaults) == 0 {
		return false, nil
	}
	if rows == nil {
		return false, ErrVaultAPIUnavailable
	}
	for _, vault := range vaults {
		list, err := rows.ListVault(ctx, "task", vault.Name)
		if err != nil {
			return false, err
		}
		for _, row := range list {
			if strings.TrimSpace(row.SessionID) == id {
				continue
			}
			for _, worked := range row.MetricsSessions {
				if strings.TrimSpace(worked) == id {
					return true, nil
				}
			}
		}
	}
	return false, nil
}

// TaskLauncherModel returns the model the task's own launcher names, or "".
//
// A launcher that cannot be resolved is "" rather than an error, for the same
// reason LauncherModel has no error return: the model is a diagnostic, and the
// launcher itself may still run.
func TaskLauncherModel(
	ctx context.Context,
	rows VaultTaskRows,
	vaultName, task string,
) string {
	launcher, err := TaskLauncher(ctx, rows, vaultName, task)
	if err != nil || launcher == "" {
		return ""
	}
	return LauncherModel(launcher)
}
