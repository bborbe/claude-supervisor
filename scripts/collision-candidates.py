#!/usr/bin/env python3
"""Enumerate collision candidates: session pairs whose task bodies name the same artifact.

A collision candidate is a pair of sessions whose resolved task files name the
SAME concrete artifact:

  * the same `repo:` / `owner/repo` AND the same PR number on that repo, or
  * the same Deployment / StatefulSet / topic / queue being mutated.

A shared subject that is NOT the same artifact is not a collision candidate:

  * the same repo with different PRs (different surfaces in one repo),
  * overlapping distinctive name tokens in the task titles,
  * the same parent goal in `goals:` (a prior, not a collision).

Candidates only -- the caller confirms the pair is the same artifact. The
comparison is deliberately narrow: a false collision costs the manager a turn
and interrupts a peer's live work, so a shared subject alone is excluded.

Input is the session -> resolved task file mapping the sweep already holds:
either `--stdin` lines `<name>\\t<path>` (the `resolve-task-file.py --stdin`
shape) or repeated `--task NAME=PATH` flags.

Failure is loud and non-zero (exit 2) with an `UNKNOWN` line on stdout: a
caller that ignores the exit code must not read a failed check as "no
collisions".
"""

import argparse
import json
import os
import re
import sys

FRONTMATTER = re.compile(r"\A---\n(.*?)\n---\n", re.DOTALL)

# An `owner/repo` token. Filtered through `clean_repo`, so a file path like
# `pkg/openable` or `agents/fleet-sweep-reader.md` is not mistaken for a repo.
REPO_TOKEN = re.compile(r"(?<![\w/.-])([A-Za-z0-9][A-Za-z0-9_.-]*/[A-Za-z0-9][A-Za-z0-9_.-]*)(?![\w/.-])")
GITHUB_PR = re.compile(r"github\.com/([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)/pull/(\d+)")
GITHUB_REPO = re.compile(r"\bgithub\.com/([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)\b")
HASH_PR = re.compile(r"\b([A-Za-z0-9][\w.-]*/[A-Za-z0-9][\w.-]*)#(\d+)\b")
PR_NUMBER = re.compile(r"\bPR\s*#\s*(\d+)\b|\bpull/(\d+)\b")
ARTIFACT = re.compile(
    r"\b(Deployment|StatefulSet|Topic|Queue|deployment|statefulset|topic|queue)\s+[`\"']?([A-Za-z0-9][\w.-]*)"
)
REPO_FIELD = re.compile(r"^\s*repo:\s*(\S+)", re.MULTILINE)

# First path segments that name a directory in a repo, not a GitHub owner.
PATH_ROOTS = {
    "pkg", "cmd", "docs", "scripts", "src", "frontend", "agents", "commands",
    "skills", "server", "test", "tests", "internal", "lib", "app", "vault",
    "vaults", "bin", "etc", "tmp", "usr", "var", "opt", "home", "local",
}

# Slash tokens whose first segment is a git branch prefix or a URL path word,
# not a GitHub owner — `fix/board-arrival-order` is a branch, not a repo.
NON_REPO_OWNERS = {
    "fix", "feat", "refactor", "chore", "hotfix", "dev", "staging", "master",
    "main", "origin", "upstream", "release", "wip", "pull", "issues", "blob",
    "tree", "raw", "http", "https", "mailto", "refs", "branch", "branches",
    "tag", "tags",
}

# Generic English words that carry no subject signal in a task title.
STOPWORDS = {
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
}

# Words that follow Deployment/StatefulSet/Topic/Queue in prose, never an
# artifact name (`Deployment is broken` is not a deployment named `is`).
ARTIFACT_STOPWORDS = STOPWORDS | {
    "is", "are", "was", "were", "be", "been", "being", "has", "have", "had",
    "does", "do", "did", "will", "would", "can", "could", "should", "may",
    "might", "must", "to", "of", "in", "on", "for", "with", "and", "or", "not",
    "that", "this", "these", "those", "it", "its", "there", "here", "when",
    "if", "as", "at", "by", "into", "over", "under", "per", "via", "carries",
    "carry", "contains", "contain", "runs", "run", "shows", "show", "page",
    "pages", "name", "names", "group", "groups", "type", "types", "key", "keys",
}


def frontmatter(text):
    """Return the frontmatter block, or '' when the file has none."""
    match = FRONTMATTER.match(text)
    return match.group(1) if match else ""


def parent_goals(block):
    """Parent goal names from the `goals:` list in a frontmatter block."""
    goals = set()
    match = re.search(r"^goals:[ \t]*(.*)$", block, re.MULTILINE)
    if not match:
        return goals
    rest = match.group(1).strip()
    if rest:
        for goal in re.findall(r"\[\[([^\]]+)\]\]", rest) or [rest]:
            cleaned = goal.strip().strip('"').strip("'")
            if cleaned:
                goals.add(cleaned)
        return goals
    for line in block[match.end():].splitlines():
        if re.match(r"^\s+-\s+", line):
            found = re.search(r"\[\[([^\]]+)\]\]", line)
            if found:
                goals.add(found.group(1))
            else:
                value = line.strip().lstrip("-").strip().strip('"').strip("'")
                if value:
                    goals.add(value)
        elif line.strip() and not line.startswith(" "):
            break
    return goals


def distinctive_tokens(title):
    """Lowercased distinctive tokens from a task title (common words dropped)."""
    tokens = re.findall(r"[A-Za-z0-9][A-Za-z0-9_-]*", title.lower())
    return {
        token
        for token in tokens
        if len(token) >= 3 and token not in STOPWORDS and not token.isdigit()
    }


def clean_repo(token):
    """A repo slug `owner/repo`, or None when the token is a path or branch."""
    token = token.strip().strip("`").strip().strip('"').strip("'").rstrip(".,;:")
    if token.count("/") != 1:
        return None
    owner, repo = token.split("/", 1)
    if not owner or not repo:
        return None
    owner_lower = owner.lower()
    if owner_lower in PATH_ROOTS or owner_lower in NON_REPO_OWNERS:
        return None
    if owner_lower in STOPWORDS:
        return None
    if not re.fullmatch(r"[a-z0-9][a-z0-9-]*", owner_lower):
        return None
    if "." in repo or not re.fullmatch(r"[a-z0-9][a-z0-9_-]*", repo.lower()):
        return None
    return f"{owner_lower}/{repo.lower()}"


def parse_task(text, title):
    """Extract repos, (repo, pr) pairs, artifacts, goals and tokens from a task."""
    block = frontmatter(text)
    repos = set()
    prs = set()
    artifacts = {}

    for match in GITHUB_PR.finditer(text):
        repo = clean_repo(match.group(1))
        if repo:
            repos.add(repo)
            prs.add((repo, match.group(2)))
    for match in HASH_PR.finditer(text):
        repo = clean_repo(match.group(1))
        if repo:
            repos.add(repo)
            prs.add((repo, match.group(2)))
    for match in GITHUB_REPO.finditer(text):
        repo = clean_repo(match.group(1))
        if repo:
            repos.add(repo)
    for match in REPO_FIELD.finditer(text):
        repo = clean_repo(match.group(1))
        if repo:
            repos.add(repo)

    for line in text.splitlines():
        repo_positions = []
        for match in re.finditer(r"`([^`\s]+)`", line):
            repo = clean_repo(match.group(1))
            if repo:
                repo_positions.append((match.start(1), repo))
        for match in REPO_TOKEN.finditer(line):
            repo = clean_repo(match.group(1))
            if repo:
                repo_positions.append((match.start(), repo))
        for _, repo in repo_positions:
            repos.add(repo)
        # Pair each PR number with the nearest repo mention on the line, so a
        # line naming two repos does not attach its PRs to both.
        url_spans = [(m.start(), m.end()) for m in GITHUB_PR.finditer(line)]
        for match in PR_NUMBER.finditer(line):
            number = match.group(1) or match.group(2)
            if not repo_positions:
                continue
            if any(start <= match.start() < end for start, end in url_spans):
                continue
            before = [p for p in repo_positions if p[0] < match.start()]
            if before:
                _, repo = max(before, key=lambda p: p[0])
            else:
                _, repo = min(repo_positions, key=lambda p: p[0])
            prs.add((repo, number))
        for match in ARTIFACT.finditer(line):
            kind = match.group(1)
            name = match.group(2).rstrip(".-")
            if len(name) < 2 or name.lower() in ARTIFACT_STOPWORDS:
                continue
            # Lowercase prose words (topic/queue/deployment) are common; require
            # an identifier-shaped name so "topic page" is not an artifact.
            if kind.islower() and not re.search(r"[-_0-9]", name):
                continue
            key = f"{kind.lower()}:{name.lower()}"
            artifacts.setdefault(key, f"{kind} {name}")

    # A PR number on a line with no repo belongs to the document's sole repo.
    if len(repos) == 1:
        sole = next(iter(repos))
        for line in text.splitlines():
            if any(clean_repo(m.group(1)) for m in REPO_TOKEN.finditer(line)):
                continue
            for match in PR_NUMBER.finditer(line):
                number = match.group(1) or match.group(2)
                prs.add((sole, number))

    return {
        "title": title,
        "repos": repos,
        "prs": prs,
        "artifacts": artifacts,
        "goals": parent_goals(block),
        "tokens": distinctive_tokens(title),
    }


def read_sessions(sessions):
    """Read each (name, path) pair into a parsed task, or raise OSError."""
    parsed = []
    for name, path in sessions:
        with open(path, encoding="utf-8", errors="replace") as handle:
            text = handle.read()
        title = os.path.basename(path)
        if title.endswith(".md"):
            title = title[:-3]
        entry = parse_task(text, title)
        entry["name"] = name
        parsed.append(entry)
    return parsed


def find_candidates(sessions):
    """Return [(nameA, nameB, [shared artifacts])] for same-artifact pairs only."""
    parsed = read_sessions(sessions)
    found = []
    for index, left in enumerate(parsed):
        for right in parsed[index + 1:]:
            shared = []
            for repo, number in left["prs"] & right["prs"]:
                shared.append(f"{repo}#{number}")
            for key in set(left["artifacts"]) & set(right["artifacts"]):
                shared.append(left["artifacts"][key])
            if shared:
                found.append((left["name"], right["name"], sorted(set(shared))))
    found.sort(key=lambda row: (row[0], row[1]))
    return found


def read_stdin():
    """Read `<name>\\t<path>` lines from stdin."""
    sessions = []
    for line in sys.stdin:
        line = line.rstrip("\n")
        if not line.strip():
            continue
        if "\t" not in line:
            raise ValueError(f"expected <name>\\t<path>, got: {line!r}")
        name, path = line.split("\t", 1)
        sessions.append((name.strip(), path.strip()))
    return sessions


def read_flags(values):
    """Read repeated `--task NAME=PATH` flags."""
    sessions = []
    for value in values:
        if "=" not in value:
            raise ValueError(f"expected NAME=PATH, got: {value!r}")
        name, path = value.split("=", 1)
        sessions.append((name.strip(), path.strip()))
    return sessions


class _Parser(argparse.ArgumentParser):
    """ArgumentParser whose usage errors honour the UNKNOWN failure contract."""

    def error(self, message):
        print("⚠️ COLLISION CHECK FAILED — the result is not clean, it is UNKNOWN.")
        self.print_usage(sys.stderr)
        print(f"{self.prog}: error: {message}", file=sys.stderr)
        raise SystemExit(2)


def main():
    parser = _Parser(description=__doc__)
    parser.add_argument("--stdin", action="store_true", help="read <name>\\t<path> lines from stdin")
    parser.add_argument("--task", action="append", default=[], metavar="NAME=PATH", help="a session name and its resolved task file")
    parser.add_argument("--json", action="store_true", help="emit JSON")
    args = parser.parse_args()

    try:
        sessions = read_flags(args.task)
        if args.stdin:
            sessions.extend(read_stdin())
        found = find_candidates(sessions)
    except (OSError, ValueError) as exc:
        print("⚠️ COLLISION CHECK FAILED — the result is not clean, it is UNKNOWN.")
        print(f"   {exc}", file=sys.stderr)
        return 2

    if args.json:
        json.dump(
            [{"a": a, "b": b, "artifacts": artifacts} for a, b, artifacts in found],
            sys.stdout,
            indent=2,
        )
        print()
    else:
        for a, b, artifacts in found:
            print(f"{a} ↔ {b} · {', '.join(artifacts)}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
