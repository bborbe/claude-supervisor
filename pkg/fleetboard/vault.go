// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard

import (
	"regexp"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

var (
	nonAlnum          = regexp.MustCompile(`[^a-z0-9]+`)
	managerSuffix     = regexp.MustCompile(`(?i)\s+manager$`)
	tierManagerSuffix = regexp.MustCompile(`(?i)\s+(goal|topic)\s+manager$`)
	// wikilink captures the target of `[[Target]]`, stopping at `|` or `#`.
	wikilink = regexp.MustCompile(`\[\[([^\]|#]+)`)
	listItem = regexp.MustCompile(`^\s*-\s`)
	// leadingDecoration strips a registry label's leading glyphs (`⚙ `) down to the
	// first word character or `(`.
	leadingDecoration = regexp.MustCompile(`^[^\w(]+`)
)

// truncationMinPrefix is the length below which a prefix match is refused. A
// registry name is a truncated title, and the truncation is long — measured 46
// characters on 2026-10-07. A short name that happens to open a title is a
// coincidence, not a truncation, so the prefix branch is gated on a length no role
// name reaches (`boss`, `alerts`, `agent_7`). The same constant is duplicated in
// `manager-predispatch.py` and `resolve-task-file.py`; all three must agree.
const truncationMinPrefix = 20

// Slug is the base slug: lowercased, runs of non-alphanumerics folded to `-`,
// trimmed. One definition, two readers (this board and manager-liveness).
func Slug(text string) string {
	return strings.Trim(nonAlnum.ReplaceAllString(strings.ToLower(text), "-"), "-")
}

// SubjectSlug is `goal--<base>` / `topic--<base>`. The branch prefix is what keeps
// a topic and a goal that share a name from colliding in one flat state directory.
func SubjectSlug(text, branch string) string {
	return branch + "--" + Slug(text)
}

// NameCandidates is every subject title a manager session name may reduce to.
//
// `X Goal Manager` and `X Topic Manager` reduce to `X`, and the legacy `X Manager`
// reduces to `X` too. Both the bare and the tier-stripped form are returned,
// because a subject's own title may end in `Goal` or `Topic` and the tier rule
// then reads it lossily.
func NameCandidates(name string) []string {
	out := []string{name}
	if bare := managerSuffix.ReplaceAllString(name, ""); bare != name && !containsStr(out, bare) {
		out = append(out, bare)
	}
	if tier := tierManagerSuffix.ReplaceAllString(name, ""); tier != name && !containsStr(out, tier) {
		out = append(out, tier)
	}
	return out
}

func containsStr(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// Frontmatter returns the frontmatter block of a vault page, or "" when it carries
// none. The block is the text between the opening `---` and the next `\n---`.
func Frontmatter(text string) string {
	if !strings.HasPrefix(text, "---") {
		return ""
	}
	end := strings.Index(text[3:], "\n---")
	if end == -1 {
		return ""
	}
	return text[3 : 3+end]
}

// UnescapeYAMLScalar undoes YAML's `''` escape for an apostrophe inside a
// single-quoted scalar. It is the FRONTMATTER side of a cross-file name
// comparison, and only that side: `_goals_section_links` reads markdown, which
// never carries the escape, so it is deliberately not unescaped.
func UnescapeYAMLScalar(text string) string {
	return strings.ReplaceAll(text, "''", "'")
}

// FrontmatterLinks returns the wikilink targets under one frontmatter list key
// (`goals:`), in order. Reads only the list form: `goals: []` and an absent key
// both answer nil, which is the same answer the grouping wants for both.
func FrontmatterLinks(fm, key string) []string {
	keyRe := regexp.MustCompile("^" + regexp.QuoteMeta(key) + `\s*:`)
	var out []string
	capturing := false
	for _, line := range strings.Split(fm, "\n") {
		if keyRe.MatchString(line) {
			capturing = true
			out = append(out, linkTargets(line)...)
			continue
		}
		if !capturing {
			continue
		}
		if listItem.MatchString(line) {
			out = append(out, linkTargets(line)...)
		} else if strings.TrimSpace(line) != "" {
			capturing = false
		}
	}
	return out
}

func linkTargets(line string) []string {
	matches := wikilink.FindAllStringSubmatch(line, -1)
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		out = append(out, UnescapeYAMLScalar(m[1]))
	}
	return out
}

// NormSessionName is the casefolded, decoration-stripped session label, for the
// task-file match. A registry label carries the `⚙ ` marker a task title does not,
// so a raw equality test never matches.
func NormSessionName(name string) string {
	text := strings.TrimSpace(norm.NFKC.String(name))
	text = leadingDecoration.ReplaceAllString(text, "")
	text = strings.Join(strings.Fields(text), " ")
	return cases.Fold().String(text)
}

// MatchesOneTitle reports whether the normalized key names exactly one entry of
// titles (a normalized-title map). Exact first; then a prefix, gated on the length
// floor and on identifying exactly one title — a guess must never displace a
// certainty, and an ambiguous one must never become a confident one.
func MatchesOneTitle(key string, titles map[string]string) bool {
	if _, ok := titles[key]; ok {
		return true
	}
	if len(key) < truncationMinPrefix {
		return false
	}
	n := 0
	for k := range titles {
		if strings.HasPrefix(k, key) {
			n++
		}
	}
	return n == 1
}

// PrefixTitle returns the single title key unambiguously prefixes, or ("", false).
// The same two guards MatchesOneTitle applies — a length floor and "exactly one" —
// but returning the title, because a manager's subject has to be named.
func PrefixTitle(key string, titles map[string]string) (string, bool) {
	if key == "" || len(key) < truncationMinPrefix {
		return "", false
	}
	var hits []string
	for k, t := range titles {
		if strings.HasPrefix(k, key) {
			hits = append(hits, t)
		}
	}
	if len(hits) != 1 {
		return "", false
	}
	return hits[0], true
}
