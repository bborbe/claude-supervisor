// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package collisioncandidates enumerates collision candidates: session pairs
// whose resolved task bodies name the same concrete artifact.
//
// A collision candidate is a pair of sessions whose task files name the SAME
// concrete artifact:
//
//   - the same `repo:` / `owner/repo` AND the same PR number on that repo, or
//   - the same Deployment / StatefulSet / topic / queue being mutated.
//
// A shared subject that is NOT the same artifact is not a collision candidate:
// the same repo with different PRs, overlapping distinctive name tokens in the
// task titles, or the same parent goal in `goals:`. Candidates only — the
// caller confirms the pair is the same artifact. The comparison is deliberately
// narrow: a false collision costs the manager a turn and interrupts a peer's
// live work, so a shared subject alone is excluded.
package collisioncandidates

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/bborbe/errors"
)

var (
	frontmatterRE = regexp.MustCompile(`(?s)\A---\n(.*?)\n---\n`)
	githubPRRE    = regexp.MustCompile(`github\.com/([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)/pull/(\d+)`)
	githubRepoRE  = regexp.MustCompile(`\bgithub\.com/([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)\b`)
	hashPRRE      = regexp.MustCompile(`\b([A-Za-z0-9][\w.-]*/[A-Za-z0-9][\w.-]*)#(\d+)\b`)
	prNumberRE    = regexp.MustCompile(`\bPR\s*#\s*(\d+)\b|\bpull/(\d+)\b`)
	artifactRE    = regexp.MustCompile("\\b(Deployment|StatefulSet|Topic|Queue|deployment|statefulset|topic|queue)\\s+[`\"']?([A-Za-z0-9][\\w.-]*)")
	repoFieldRE   = regexp.MustCompile(`(?m)^\s*repo:\s*(\S+)`)
	repoTokenRE   = regexp.MustCompile(`[A-Za-z0-9][A-Za-z0-9_.-]*/[A-Za-z0-9][A-Za-z0-9_.-]*`)
	backtickRE    = regexp.MustCompile("`([^`\\s]+)`")
	goalsRE       = regexp.MustCompile(`(?m)^goals:[ \t]*(.*)$`)
	wikiLinkRE    = regexp.MustCompile(`\[\[([^\]]+)\]\]`)
	indentDashRE  = regexp.MustCompile(`^\s+-\s+`)
	tokenRE       = regexp.MustCompile(`[A-Za-z0-9][A-Za-z0-9_-]*`)
	lowerIdentRE  = regexp.MustCompile(`[-_0-9]`)
	ownerRE       = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	repoNameRE    = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
)

// pathRoots are first path segments that name a directory in a repo, not a
// GitHub owner.
var pathRoots = toSet(
	"pkg", "cmd", "docs", "scripts", "src", "frontend", "agents", "commands",
	"skills", "server", "test", "tests", "internal", "lib", "app", "vault",
	"vaults", "bin", "etc", "tmp", "usr", "var", "opt", "home", "local",
)

// nonRepoOwners are slash tokens whose first segment is a git branch prefix or
// a URL path word, not a GitHub owner — `fix/board-arrival-order` is a branch.
var nonRepoOwners = toSet(
	"fix", "feat", "refactor", "chore", "hotfix", "dev", "staging", "master",
	"main", "origin", "upstream", "release", "wip", "pull", "issues", "blob",
	"tree", "raw", "http", "https", "mailto", "refs", "branch", "branches",
	"tag", "tags",
)

// stopwords are generic English words that carry no subject signal in a task
// title.
var stopwords = toSet(
	"the", "and", "for", "with", "from", "into", "that", "this", "when",
	"what", "which", "where", "while", "only", "over", "under", "after",
	"before", "about", "into", "onto", "its", "not", "but", "all", "any",
	"are", "was", "were", "has", "have", "had", "will", "would", "can",
	"could", "should", "may", "might", "must", "does", "did", "done", "now",
	"new", "old", "one", "two", "per", "via", "use", "used", "using", "run",
	"runs", "ran", "make", "made", "fix", "fixes", "fixed", "add", "adds",
	"added", "remove", "removes", "removed", "update", "updates", "updated",
	"task", "tasks", "session", "sessions", "file", "files", "line", "lines",
	"board", "test", "tests", "code", "work", "still", "then", "than", "more",
	"less", "most", "least", "same", "each", "every", "some", "many", "much",
	"they", "them", "their", "there", "here", "your", "you", "our", "who",
)

// artifactStopwords are words that follow Deployment/StatefulSet/Topic/Queue
// in prose, never an artifact name (`Deployment is broken` is not a deployment
// named `is`).
var artifactStopwords = union(stopwords, toSet(
	"is", "are", "was", "were", "be", "been", "being", "has", "have", "had",
	"does", "do", "did", "will", "would", "can", "could", "should", "may",
	"might", "must", "to", "of", "in", "on", "for", "with", "and", "or", "not",
	"that", "this", "these", "those", "it", "its", "there", "here", "when",
	"if", "as", "at", "by", "into", "over", "under", "per", "via", "carries",
	"carry", "contains", "contain", "runs", "run", "shows", "show", "page",
	"pages", "name", "names", "group", "groups", "type", "types", "key", "keys",
))

// Session is one live session and its resolved task file path.
type Session struct {
	Name string
	Path string
}

// Candidate is a same-artifact pair and the artifacts the two task bodies share.
type Candidate struct {
	A         string   `json:"a"`
	B         string   `json:"b"`
	Artifacts []string `json:"artifacts"`
}

type prKey struct {
	repo   string
	number string
}

type parsedTask struct {
	name      string
	repos     map[string]struct{}
	prs       map[prKey]struct{}
	artifacts map[string]string
	goals     map[string]struct{}
	tokens    map[string]struct{}
}

func toSet(values ...string) map[string]struct{} {
	out := make(map[string]struct{}, len(values))
	for _, value := range values {
		out[value] = struct{}{}
	}
	return out
}

func union(left, right map[string]struct{}) map[string]struct{} {
	out := make(map[string]struct{}, len(left)+len(right))
	for key := range left {
		out[key] = struct{}{}
	}
	for key := range right {
		out[key] = struct{}{}
	}
	return out
}

// Frontmatter returns the frontmatter block, or "" when the text has none.
func Frontmatter(text string) string {
	match := frontmatterRE.FindStringSubmatch(text)
	if match == nil {
		return ""
	}
	return match[1]
}

// ParentGoals returns the parent goal names from the `goals:` list in a
// frontmatter block.
func ParentGoals(block string) map[string]struct{} {
	goals := map[string]struct{}{}
	loc := goalsRE.FindStringSubmatchIndex(block)
	if loc == nil {
		return goals
	}
	rest := strings.TrimSpace(block[loc[2]:loc[3]])
	if rest != "" {
		links := wikiLinkRE.FindAllStringSubmatch(rest, -1)
		if len(links) == 0 {
			if cleaned := strings.Trim(strings.TrimSpace(rest), "\"'"); cleaned != "" {
				goals[cleaned] = struct{}{}
			}
			return goals
		}
		for _, link := range links {
			if cleaned := strings.Trim(strings.TrimSpace(link[1]), "\"'"); cleaned != "" {
				goals[cleaned] = struct{}{}
			}
		}
		return goals
	}
	for line := range strings.SplitSeq(block[loc[1]:], "\n") {
		if indentDashRE.MatchString(line) {
			if link := wikiLinkRE.FindStringSubmatch(line); link != nil {
				goals[link[1]] = struct{}{}
				continue
			}
			value := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "-"))
			value = strings.Trim(value, "\"'")
			if value != "" {
				goals[value] = struct{}{}
			}
		} else if strings.TrimSpace(line) != "" && !strings.HasPrefix(line, " ") {
			break
		}
	}
	return goals
}

// DistinctiveTokens returns the lowercased distinctive tokens from a task
// title, with common words dropped.
func DistinctiveTokens(title string) map[string]struct{} {
	tokens := map[string]struct{}{}
	for _, token := range tokenRE.FindAllString(strings.ToLower(title), -1) {
		if len(token) < 3 || allDigits(token) {
			continue
		}
		if _, common := stopwords[token]; common {
			continue
		}
		tokens[token] = struct{}{}
	}
	return tokens
}

func allDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

// CleanRepo returns the repo slug `owner/repo`, or false when the token is a
// path or branch.
func CleanRepo(token string) (string, bool) {
	token = strings.TrimSpace(token)
	token = strings.Trim(token, "`")
	token = strings.Trim(token, "\"'")
	token = strings.TrimRight(token, ".,;:")
	if strings.Count(token, "/") != 1 {
		return "", false
	}
	parts := strings.SplitN(token, "/", 2)
	owner := strings.ToLower(parts[0])
	repo := strings.ToLower(parts[1])
	if owner == "" || repo == "" {
		return "", false
	}
	if _, ok := pathRoots[owner]; ok {
		return "", false
	}
	if _, ok := nonRepoOwners[owner]; ok {
		return "", false
	}
	if _, ok := stopwords[owner]; ok {
		return "", false
	}
	if !ownerRE.MatchString(owner) {
		return "", false
	}
	if strings.Contains(repo, ".") || !repoNameRE.MatchString(repo) {
		return "", false
	}
	return owner + "/" + repo, true
}

func isRepoBoundaryChar(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '/' || r == '.' || r == '-'
}

type repoTokenMatch struct {
	pos   int
	token string
}

// repoTokenMatches returns the boundary-checked repo tokens in a line with
// their byte offsets. Go's regexp has no lookbehind/lookahead, so the boundary
// is checked here.
func repoTokenMatches(line string) []repoTokenMatch {
	runes := []rune(line)
	out := []repoTokenMatch{}
	for _, loc := range repoTokenRE.FindAllStringIndex(line, -1) {
		start := len([]rune(line[:loc[0]]))
		end := len([]rune(line[:loc[1]]))
		if start > 0 && isRepoBoundaryChar(runes[start-1]) {
			continue
		}
		if end < len(runes) && isRepoBoundaryChar(runes[end]) {
			continue
		}
		out = append(out, repoTokenMatch{pos: loc[0], token: line[loc[0]:loc[1]]})
	}
	return out
}

func parseTask(text, title string) parsedTask {
	block := Frontmatter(text)
	parsed := parsedTask{
		repos:     map[string]struct{}{},
		prs:       map[prKey]struct{}{},
		artifacts: map[string]string{},
		goals:     ParentGoals(block),
		tokens:    DistinctiveTokens(title),
	}

	for _, match := range githubPRRE.FindAllStringSubmatch(text, -1) {
		if repo, ok := CleanRepo(match[1]); ok {
			parsed.repos[repo] = struct{}{}
			parsed.prs[prKey{repo: repo, number: match[2]}] = struct{}{}
		}
	}
	for _, match := range hashPRRE.FindAllStringSubmatch(text, -1) {
		if repo, ok := CleanRepo(match[1]); ok {
			parsed.repos[repo] = struct{}{}
			parsed.prs[prKey{repo: repo, number: match[2]}] = struct{}{}
		}
	}
	for _, match := range githubRepoRE.FindAllStringSubmatch(text, -1) {
		if repo, ok := CleanRepo(match[1]); ok {
			parsed.repos[repo] = struct{}{}
		}
	}
	for _, match := range repoFieldRE.FindAllStringSubmatch(text, -1) {
		if repo, ok := CleanRepo(match[1]); ok {
			parsed.repos[repo] = struct{}{}
		}
	}

	for line := range strings.SplitSeq(text, "\n") {
		type repoPosition struct {
			pos  int
			repo string
		}
		repoPositions := []repoPosition{}
		for _, loc := range backtickRE.FindAllStringSubmatchIndex(line, -1) {
			if repo, ok := CleanRepo(line[loc[2]:loc[3]]); ok {
				repoPositions = append(repoPositions, repoPosition{pos: loc[2], repo: repo})
			}
		}
		for _, match := range repoTokenMatches(line) {
			if repo, ok := CleanRepo(match.token); ok {
				repoPositions = append(repoPositions,
					repoPosition{pos: match.pos, repo: repo})
			}
		}
		for _, position := range repoPositions {
			parsed.repos[position.repo] = struct{}{}
		}
		// Pair each PR number with the nearest repo mention on the line, so a
		// line naming two repos does not attach its PRs to both.
		urlSpans := githubPRRE.FindAllStringIndex(line, -1)
		for _, match := range prNumberRE.FindAllStringSubmatchIndex(line, -1) {
			number := ""
			if match[2] >= 0 {
				number = line[match[2]:match[3]]
			} else if match[4] >= 0 {
				number = line[match[4]:match[5]]
			}
			if len(repoPositions) == 0 {
				continue
			}
			inURL := false
			for _, span := range urlSpans {
				if span[0] <= match[0] && match[0] < span[1] {
					inURL = true
					break
				}
			}
			if inURL {
				continue
			}
			chosen := repoPositions[0]
			foundBefore := false
			for _, position := range repoPositions {
				if position.pos < match[0] {
					if !foundBefore || position.pos > chosen.pos {
						chosen = position
					}
					foundBefore = true
				}
			}
			if !foundBefore {
				for _, position := range repoPositions {
					if position.pos < chosen.pos {
						chosen = position
					}
				}
			}
			parsed.prs[prKey{repo: chosen.repo, number: number}] = struct{}{}
		}
		for _, match := range artifactRE.FindAllStringSubmatch(line, -1) {
			kind := match[1]
			name := strings.TrimRight(match[2], ".-")
			if len(name) < 2 {
				continue
			}
			if _, stop := artifactStopwords[strings.ToLower(name)]; stop {
				continue
			}
			// Lowercase prose words (topic/queue/deployment) are common; require
			// an identifier-shaped name so "topic page" is not an artifact.
			if kind == strings.ToLower(kind) && !lowerIdentRE.MatchString(name) {
				continue
			}
			key := strings.ToLower(kind) + ":" + strings.ToLower(name)
			if _, exists := parsed.artifacts[key]; !exists {
				parsed.artifacts[key] = kind + " " + name
			}
		}
	}

	// A PR number on a line with no repo belongs to the document's sole repo.
	if len(parsed.repos) == 1 {
		var sole string
		for repo := range parsed.repos {
			sole = repo
		}
		for line := range strings.SplitSeq(text, "\n") {
			lineHasRepo := false
			for _, match := range repoTokenMatches(line) {
				if _, ok := CleanRepo(match.token); ok {
					lineHasRepo = true
					break
				}
			}
			if lineHasRepo {
				continue
			}
			for _, match := range prNumberRE.FindAllStringSubmatch(line, -1) {
				number := match[1]
				if number == "" {
					number = match[2]
				}
				parsed.prs[prKey{repo: sole, number: number}] = struct{}{}
			}
		}
	}
	return parsed
}

// FindCandidates returns the same-artifact pairs for the given sessions.
func FindCandidates(ctx context.Context, sessions []Session) ([]Candidate, error) {
	parsed := make([]parsedTask, 0, len(sessions))
	for _, session := range sessions {
		raw, err := os.ReadFile(session.Path)
		if err != nil {
			return nil, errors.Wrapf(ctx, err, "read task file %s", session.Path)
		}
		title := filepath.Base(session.Path)
		title = strings.TrimSuffix(title, ".md")
		entry := parseTask(string(raw), title)
		entry.name = session.Name
		parsed = append(parsed, entry)
	}
	found := []Candidate{}
	for i, left := range parsed {
		for _, right := range parsed[i+1:] {
			shared := map[string]struct{}{}
			for key := range left.prs {
				if _, ok := right.prs[key]; ok {
					shared[fmt.Sprintf("%s#%s", key.repo, key.number)] = struct{}{}
				}
			}
			for key, display := range left.artifacts {
				if _, ok := right.artifacts[key]; ok {
					shared[display] = struct{}{}
				}
			}
			if len(shared) == 0 {
				continue
			}
			artifacts := make([]string, 0, len(shared))
			for artifact := range shared {
				artifacts = append(artifacts, artifact)
			}
			sort.Strings(artifacts)
			found = append(found, Candidate{A: left.name, B: right.name, Artifacts: artifacts})
		}
	}
	sort.Slice(found, func(i, j int) bool {
		if found[i].A != found[j].A {
			return found[i].A < found[j].A
		}
		return found[i].B < found[j].B
	})
	return found, nil
}
