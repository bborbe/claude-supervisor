// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/bborbe/errors"
)

// armedBranches are the tiers whose subject is a vault page the gate can tick.
//
// `fleet` has no subject page and `task` is not a manager tier, so neither can be
// resolved by ResolveSubject and neither is enumerated.
var armedBranches = map[string]bool{"goal": true, "topic": true}

// retiredVaults maps a vault name a registration may still carry to the vault
// that replaced it. Stated, never inferred: `personal` is a suffix of two live
// vaults, so a suffix match would guess.
var retiredVaults = map[string]string{
	"personal":    "private-personal",
	"brogrammers": "seibert-brogrammers",
}

// ArmedSubjects returns the subjects a LIVE manager has armed a loop for.
//
// The tick used to cover only the operator-set `--sweep-gate-topics` list. A
// manager that armed its loop for any other subject was registered, resolvable
// by the wake command and never ticked — and because the tick is the loop's only
// wake source, that loop never ran while its liveness record kept reading
// healthy. Measured 2026-11-28: six configured subjects, while a goal manager
// armed outside them (its `.session` marker naming a live session) got no tick.
//
// The walk starts from the arm markers `manager-liveness --arm` writes
// (claude-supervisor) and a subject is armed when ALL of these hold:
//
//   - `<StateDir>/<branch>--<slug>.session` exists for branch `goal` or `topic`
//     and names a session the registry lists with a running pid;
//   - THAT session's own registration, `<WorkerManagerDir>/<session>.json`,
//     names a subject with the same branch and the same slug — the marker
//     carries a slug, which cannot be turned back into a name, and a session
//     that has since registered another subject no longer manages this one.
//     A session with no registration at all is named from the vault instead —
//     see unregisteredSubject;
//   - the registration's `vault` is this gate's vault. Both stores are global to
//     the machine, so without this a manager armed in another vault would get a
//     same-named page here ticked, and woken, as its own;
//   - the subject's page does not say `running: false` (stoodDown) — a
//     stand-down is a decision, never a lapse, and the page's `running` field
//     is the only stand-down signal;
//   - the subject resolves to a page of that same branch in cfg.Vault.
//
// ⚠️ A `.sleeping` marker is deliberately NOT a filter. The wake command's guard
// already refuses a sleeper (`skip:sleeping`), and it reads the instant; a filter
// on the file's existence here would also drop a sleeper whose instant has passed,
// which is exactly the subject that is due.
//
// ⚠️ Every unreadable input reads as "not armed", never as armed. The second
// return names each live-armed marker that was withheld and why — and an
// unreadable session registry — so a quiet pass is distinguishable from a pass
// that could not read. A marker whose session is
// gone is silent: that is the ordinary end of a manager, not a finding. The
// configured list is unaffected either way.
func ArmedSubjects(ctx context.Context, cfg Config) (subjects []string, withheld []string) {
	type markerEntry struct {
		name  string
		path  string
		isDir bool
	}
	seen := map[string]bool{}
	entries := []markerEntry{}
	readable := false
	for _, dir := range stateReadDirs(cfg) {
		dirEntries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		readable = true
		for _, entry := range dirEntries {
			if seen[entry.Name()] {
				continue
			}
			seen[entry.Name()] = true
			entries = append(entries, markerEntry{
				name:  entry.Name(),
				path:  filepath.Join(dir, entry.Name()),
				isDir: entry.IsDir(),
			})
		}
	}
	if !readable {
		return nil, nil
	}
	if _, err := os.ReadDir(cfg.RegistryDir); err != nil {
		// ReadRegistry answers an unreadable directory with an empty map, which
		// would read below as "every arming session is gone" and log `armed=0` —
		// the same line as a machine with no managers. It is a failed read, so it
		// is named: nothing is armed and the pass says why.
		return nil, []string{"session registry unreadable (" + cfg.RegistryDir + ")"}
	}
	registry, _ := ReadRegistry(ctx, cfg.RegistryDir)
	for _, entry := range entries {
		if ctx.Err() != nil {
			// A cancelled pass ticks nothing; a partial list would read as complete.
			return nil, nil
		}
		key, isMarker := strings.CutSuffix(entry.name, ".session")
		branch, slug, hasBranch := strings.Cut(key, "--")
		if entry.isDir || !isMarker || !hasBranch || !armedBranches[branch] {
			continue
		}
		sessionID, ok := readMarker(entry.path)
		if !ok || !registry[sessionID].Alive {
			continue // never armed, or the arming session is gone
		}
		subject, reason := armedSubject(ctx, cfg, sessionID, registry[sessionID].Cwd, branch, slug)
		if reason != "" {
			withheld = append(withheld, key+" ("+reason+")")
			continue
		}
		if subject != "" {
			subjects = append(subjects, subject)
		}
	}
	return subjects, withheld
}

// armedSubject names the subject one live arm marker stands for, or the reason
// it is withheld. Both empty means "stood down": a decision, not a finding.
func armedSubject(
	ctx context.Context,
	cfg Config,
	sessionID, sessionCwd, branch, slug string,
) (subject string, reason string) {
	subject, reason = registeredSubject(ctx, cfg, sessionID, sessionCwd, branch, slug)
	if reason != "" {
		return "", reason
	}
	stopped, err := stoodDown(ctx, cfg, branch, subject)
	if err != nil {
		return "", "stand-down unreadable"
	}
	if stopped {
		return "", ""
	}
	resolved, _, err := ResolveSubject(ctx, cfg.SubjectPages, cfg.Vault, subject)
	if err != nil || resolved != branch {
		return "", "no " + branch + " page in this vault"
	}
	return subject, ""
}

// registeredSubject names the subject the arming session manages, bound to this
// gate's vault, or the reason it cannot be named.
//
// The session's own registration is the source when it exists. When it does not,
// the name comes from the vault itself — see unregisteredSubject.
func registeredSubject(
	ctx context.Context,
	cfg Config,
	sessionID, sessionCwd, branch, slug string,
) (subject string, reason string) {
	record, found, err := ReadRegistration(ctx, cfg.WorkerManagerDir, sessionID)
	if err != nil {
		return "", "arming session's registration is unreadable"
	}
	if !found {
		return unregisteredSubject(ctx, cfg, sessionCwd, branch, slug)
	}
	subject = record.Subject
	recordSlug, err := Slug(ctx, subject)
	if err != nil || recordSlug != slug || record.Branch != branch {
		return "", "arming session now registers another subject"
	}
	if vaultName(record.Vault) != vaultName(cfg.Vault) {
		return "", "armed in vault " + vaultName(record.Vault)
	}
	return subject, ""
}

// Registration is one manager registration, `<WorkerManagerDir>/<session>.json`:
// the subject a session resolved, the tier it resolved it as, and the vault.
type Registration struct {
	// Subject is the page name, trimmed.
	Subject string
	// Branch is the tier — goal, topic, fleet or task — lowercased and trimmed.
	Branch string
	// Vault is the vault exactly as the record spells it; fold it with VaultName.
	Vault string
}

// ReadRegistration reads the registration one session wrote.
//
// A session with no record returns found=false and a nil error: a hand-opened
// tab or a worker has none, and that is not a failure. A record that exists but
// cannot be read or parsed is an error, never an empty registration — the caller
// must be able to tell "manages nothing" from "could not ask".
func ReadRegistration(
	ctx context.Context,
	workerManagerDir, sessionID string,
) (registration Registration, found bool, err error) {
	path := filepath.Join(workerManagerDir, sessionID+".json")
	raw, err := os.ReadFile(path) //nolint:gosec // the manager state dir plus a registry session id
	if os.IsNotExist(err) {
		return Registration{}, false, nil
	}
	if err != nil {
		return Registration{}, false, errors.Wrapf(ctx, err, "read registration %s", path)
	}
	var record struct {
		Subject string `json:"subject"`
		Branch  string `json:"branch"`
		Vault   string `json:"vault"`
	}
	if err := json.Unmarshal(raw, &record); err != nil {
		return Registration{}, false, errors.Wrapf(ctx, err, "parse registration %s", path)
	}
	return Registration{
		Subject: strings.TrimSpace(record.Subject),
		Branch:  strings.ToLower(strings.TrimSpace(record.Branch)),
		Vault:   record.Vault,
	}, true, nil
}

// unregisteredSubject names an armed subject whose session wrote no registration.
//
// An arm writes the marker; the registration is written by a separate step, a
// subject resolution, and a manager that armed without one has a loop the wake
// command resolves (it reads the marker) and the gate used to withhold. Measured
// 2026-11-29: a live goal manager armed this way was the one subject the first
// deployed pass named `arming session has no registration` and did not tick.
//
// Both facts the registration carried are recovered from sources that cannot be
// another vault's:
//
//   - the VAULT from the session's own working directory, which must be this
//     gate's vault, inside it, or inside the vault's configured
//     session_project_dir. A session running anywhere else is withheld — the
//     marker store is global to the machine, so without a binding a manager of
//     another vault would get a same-named page here ticked as its own;
//   - the NAME from this vault's own page folder: the one page of the branch
//     whose name slugs to the marker's slug. Two such pages is a refusal.
//
// ⚠️ A SHARED session_project_dir is not a vault binding. Every seibert-* vault
// runs its sessions from one directory, so the cwd says "some seibert vault" and
// nothing more; a sibling vault holding a page with this slug would tick it too,
// on a manager that never armed it. That case is refused rather than guessed —
// see ambiguousAcrossSiblings.
func unregisteredSubject(
	ctx context.Context,
	cfg Config,
	sessionCwd, branch, slug string,
) (subject string, reason string) {
	if !insideVault(ctx, cfg.Vault, sessionCwd) &&
		!insideVault(ctx, cfg.SessionProjectDir, sessionCwd) {
		return "", "arming session has no registration and does not run in this vault"
	}
	names, err := listSubjectNames(ctx, cfg, cfg.Vault, branch)
	if err != nil {
		return "", "arming session has no registration and " + subjectFolder(branch) + " is unreadable"
	}
	matches := 0
	for _, name := range names {
		if pageSlug, err := Slug(ctx, name); err == nil && pageSlug == slug {
			subject = name
			matches++
		}
	}
	switch matches {
	case 1:
		if sibling, ambiguous := ambiguousAcrossSiblings(ctx, cfg, branch, slug); ambiguous {
			return "", "arming session has no registration and vault " + sibling +
				" shares its session_project_dir and holds a page with this slug"
		}
		return subject, ""
	case 0:
		return "", "no " + branch + " page in this vault"
	default:
		return "", "arming session has no registration and several pages share its slug"
	}
}

// ambiguousAcrossSiblings reports the first sibling vault that holds a page with
// this slug, or "" when none does.
//
// A sibling is a vault the daemon serves whose sessions run from the same
// session_project_dir. When one of those holds the page too, the cwd cannot say
// which vault the manager belongs to — every seibert-* vault runs its sessions
// from one directory — so ticking here would wake a manager on another vault's
// rows. Refusing is the only honest answer: the arm carries no other binding.
//
// An unreadable sibling folder counts as "no page": the alternative is a refusal
// that names a vault whose folder could not even be read.
func ambiguousAcrossSiblings(
	ctx context.Context,
	cfg Config,
	branch, slug string,
) (sibling string, ambiguous bool) {
	for _, siblingVault := range cfg.SiblingVaults {
		if strings.TrimSpace(siblingVault) == "" {
			continue
		}
		names, err := listSubjectNames(ctx, cfg, siblingVault, branch)
		if err != nil {
			continue
		}
		for _, name := range names {
			if pageSlug, slugErr := Slug(ctx, name); slugErr == nil && pageSlug == slug {
				return filepath.Base(siblingVault), true
			}
		}
	}
	return "", false
}

// listSubjectNames lists one vault's goal or topic page names, without `.md`.
//
// It reads through the configured SubjectSource. With none wired it returns an
// error rather than falling back to the folder: both callers only ever REFUSE on
// this answer, and a folder fallback would quietly reinstate the filesystem read
// this conversion removes — while a nil source is a wiring defect the operator
// should see, not one a fallback hides.
func listSubjectNames(
	ctx context.Context,
	cfg Config,
	vault, branch string,
) ([]string, error) {
	if cfg.SubjectPages == nil {
		return nil, errors.Wrapf(ctx, ErrNoSubjectSource, "list %s pages of %s", branch, vault)
	}
	kind := SubjectKindGoal
	if branch == "topic" {
		kind = SubjectKindTopic
	}
	names, err := cfg.SubjectPages.ListSubjects(ctx, vault, kind)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "list %s pages of %s", branch, vault)
	}
	return names, nil
}

// subjectFolder is the vault folder a branch's pages live in, for a refusal that
// names it.
func subjectFolder(branch string) string {
	if branch == "topic" {
		return "23 Topics"
	}
	return "24 Goals"
}

// insideVault reports whether dir is the vault directory or lies inside it.
// Both sides are made absolute and symlink-resolved where they can be; an empty
// or unresolvable directory is outside.
func insideVault(ctx context.Context, vault, dir string) bool {
	if strings.TrimSpace(dir) == "" || strings.TrimSpace(vault) == "" {
		return false
	}
	root, rootErr := canonicalDir(ctx, vault)
	inner, innerErr := canonicalDir(ctx, dir)
	if rootErr != nil || innerErr != nil {
		return false
	}
	rel, err := filepath.Rel(root, inner)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// canonicalDir is the absolute, symlink-resolved form of a directory.
func canonicalDir(ctx context.Context, dir string) (string, error) {
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return "", errors.Wrapf(ctx, err, "make %s absolute", dir)
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return "", errors.Wrapf(ctx, err, "resolve symlinks of %s", absolute)
	}
	return resolved, nil
}

// stoodDown reports whether the subject's page says it is stood down.
//
// The page's `running` field is the only stand-down signal: `running: false`
// stands the subject down. An absent or unparseable `running` is never a
// stand-down — the field was written by the cutover, so reading absence as
// stopped would retire every pre-cutover subject on deploy. The legacy
// `<branch>--<slug>.stopped` and `<slug>.stopped` markers are no longer read:
// the stop path stopped writing them, so a leftover marker is not a decision.
// Any page-read error is returned, so the caller withholds rather than treating
// an unreadable page as awake.
func stoodDown(ctx context.Context, cfg Config, branch, subject string) (bool, error) {
	if cfg.SubjectPages == nil {
		return false, errors.Wrapf(ctx, ErrNoSubjectSource, "read %s page %q", branch, subject)
	}
	relPath := subjectFolder(branch) + "/" + subject + ".md"
	doc, found, err := cfg.SubjectPages.Page(ctx, cfg.Vault, relPath)
	if err != nil {
		return false, errors.Wrapf(ctx, err, "read %s page %q", branch, subject)
	}
	if !found {
		return false, nil
	}
	return pageRunningFalse(doc.Frontmatter), nil
}

// pageRunningFalse reports whether a page's frontmatter explicitly carries
// `running: false`.
//
// The frontmatter arrives as `map[string]any`: YAML gives a bool for a bare
// `false`, and a string for a quoted `"false"`. Absent, empty, or unparseable
// `running` is NOT a stand-down.
func pageRunningFalse(frontmatter map[string]any) bool {
	raw, ok := frontmatter["running"]
	if !ok {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(scalarString(raw))) {
	case "false", "no", "0":
		return true
	}
	return false
}

// VaultName folds a vault as a registration or a flag spells it — a bare name, a
// path, any case, or a retired name — to the live vault's directory name.
func VaultName(raw string) string {
	return vaultName(raw)
}

// vaultName is VaultName; the unexported spelling is what this package calls.
func vaultName(raw string) string {
	name := strings.ToLower(filepath.Base(strings.TrimRight(strings.TrimSpace(raw), "/")))
	if name == "." || name == "/" {
		return "(none)"
	}
	if replaced, ok := retiredVaults[name]; ok {
		return replaced
	}
	return name
}

// TickSubjects returns every subject one pass covers: the configured list first,
// in its configured order, then the armed subjects not already in it.
//
// The fold is on the slug, the key every state file is named by, so a subject
// configured in one case and armed in another is ticked once into one ledger.
func TickSubjects(ctx context.Context, cfg Config) (subjects []string, withheld []string) {
	if !cfg.Armed {
		// Verbatim, duplicates and all: the flag's off position is the rollback,
		// and a rollback must answer exactly what the configured list says.
		return cfg.Subjects, nil
	}
	seen := map[string]bool{}
	subjects = make([]string, 0, len(cfg.Subjects))
	for _, subject := range cfg.Subjects {
		if key := foldSubject(ctx, subject); !seen[key] {
			seen[key] = true
			subjects = append(subjects, subject)
		}
	}
	armed, withheld := ArmedSubjects(ctx, cfg)
	for _, subject := range armed {
		if key := foldSubject(ctx, subject); !seen[key] {
			seen[key] = true
			subjects = append(subjects, subject)
		}
	}
	return subjects, withheld
}

// foldSubject is the de-duplication key: the slug, or the lowered name for a
// subject that does not slug (which the tick then refuses by name).
func foldSubject(ctx context.Context, subject string) string {
	if slug, err := Slug(ctx, subject); err == nil {
		return slug
	}
	return strings.ToLower(strings.TrimSpace(subject))
}

// readMarker returns a marker file's trimmed content, and whether it has any.
func readMarker(path string) (string, bool) {
	raw, err := os.ReadFile(path) //nolint:gosec // the state dir plus a slugged key
	if err != nil {
		return "", false
	}
	value := strings.TrimSpace(string(raw))
	return value, value != ""
}
