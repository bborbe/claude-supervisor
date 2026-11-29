#!/usr/bin/env python3
"""Fold per-PR changelog fragments into `## Unreleased`.

Each PR adds `changelog.d/<slug>.md` and never edits CHANGELOG.md, so two PRs that
both carry an entry touch different files and cannot conflict — the collision the
single shared `## Unreleased` block caused on every merge and again on every release.

The fold runs post-merge, on the push to master, and concatenates the pending
fragments into `## Unreleased`. The release cut then promotes `## Unreleased` exactly
as it always has, so neither the release watcher nor the release agent needs to know
fragments exist.

ORDERING IS FILENAME SORT, C LOCALE. mtime is not used: git does not preserve it, so
an order derived from it would differ between a fresh clone and the machine that
wrote the file. A fragment's position in the released section is therefore the
lexical position of its filename, and `0001-`, `0002-` prefixes pin it when order
matters.

A fragment holds `- ` bullet lines, conventionally prefixed (`feat:`, `fix:`, …).
Anything else in the file — a heading, prose — is ignored, so a fragment can carry a
short rationale above its bullet without it reaching CHANGELOG.md.
"""
import argparse
import pathlib
import re
import sys

FRAGMENT_DIR = "changelog.d"
IGNORED = {"README.md"}
PREFIXES = ("feat:", "fix:", "refactor:", "test:", "docs:", "chore:", "perf:")
UNRELEASED = re.compile(r"^## Unreleased$", re.M)
FIRST_RELEASED = re.compile(r"^## v\d+\.\d+\.\d+$", re.M)


def fragment_paths(root):
    """Pending fragment files, in the fold order (filename sort, C locale)."""
    d = pathlib.Path(root) / FRAGMENT_DIR
    if not d.is_dir():
        return []
    return sorted((p for p in d.glob("*.md") if p.name not in IGNORED),
                  key=lambda p: p.name)


def bullets(path):
    """The `- ` bullet lines a fragment contributes, in file order."""
    return [line.rstrip() for line in path.read_text().splitlines()
            if line.startswith("- ")]


def assemble(paths):
    """Concatenate every fragment's bullets in filename order."""
    out = []
    for p in paths:
        out.extend(bullets(p))
    return out


def fold(text, entries):
    """Insert `entries` into `## Unreleased`, creating the section when absent.

    An existing section keeps its own bullets and gains the new ones after them;
    a tree with no section gets one inserted directly above the newest released
    heading, which is where the convention puts it.
    """
    if not entries:
        return text
    block = "\n".join(entries)
    m = UNRELEASED.search(text)
    if m is not None:
        rest = text[m.end():]
        nxt = re.search(r"\n## ", rest)
        if nxt is None:
            return text.rstrip("\n") + "\n" + block + "\n"
        body = rest[:nxt.start()]
        tail = rest[nxt.start():]
        if not body.strip():
            return text[:m.end()] + "\n\n" + block + "\n" + tail
        return text[:m.end()] + body.rstrip("\n") + "\n" + block + "\n" + tail
    r = FIRST_RELEASED.search(text)
    if r is None:
        return text.rstrip("\n") + "\n\n## Unreleased\n\n" + block + "\n"
    return text[:r.start()] + "## Unreleased\n\n" + block + "\n\n" + text[r.start():]


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--root", default=".", help="repository root (default: cwd)")
    ap.add_argument("--write", action="store_true",
                    help="fold into CHANGELOG.md and delete the consumed fragments")
    ap.add_argument("--check", action="store_true",
                    help="exit 1 when fragments are pending (a fold is owed)")
    args = ap.parse_args(argv)

    root = pathlib.Path(args.root).resolve()
    paths = fragment_paths(root)
    entries = assemble(paths)

    bad = [e for e in entries if not e[2:].startswith(PREFIXES)]
    if bad:
        print("fragments carry entries without a conventional prefix: "
              + "; ".join(bad), file=sys.stderr)
        return 1

    if args.check:
        if paths:
            print(f"{len(paths)} fragment(s) pending a fold: "
                  + ", ".join(p.name for p in paths), file=sys.stderr)
            return 1
        print("  changelog ok: no fragments pending")
        return 0

    if not args.write:
        for e in entries:
            print(e)
        return 0

    if not paths:
        print("  changelog fold: nothing to fold")
        return 0

    cl = root / "CHANGELOG.md"
    cl.write_text(fold(cl.read_text(), entries))
    for p in paths:
        p.unlink()
    print(f"  changelog fold: {len(entries)} entr(ies) from {len(paths)} fragment(s)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
