#!/usr/bin/env python3
"""Materialise one liveness fixture recipe into a throwaway state directory.

A recipe is a JSON object::

    {
      "case": "stooddown-older",
      "script": "manager-liveness.py",
      "args": ["--stood-down-past", "60"],
      "files": [
        {"path": "goal--some-goal.stopped", "age_seconds": 7200,
         "content": "@iso_mtime"}
      ]
    }

**Ages, never absolute times.** Every file is written with an mtime of
``now - age_seconds``, so a verdict computed from an age is identical on every
host and every run. The Python reference calls ``time.time()``; the Go port takes
an injected clock. Only the *clock* differs between them, which is the single
normalisation the parity test is allowed to make — the same rule
``pkg/sweepgate/render_parity_test.go`` follows.

**Content templates.** ``content`` is written verbatim except for these tokens:

* ``@iso_mtime`` — the file's own mtime in ``%Y-%m-%dT%H:%M:%S%z``, which is the
  format a ``.stopped`` marker holds (``manager-liveness.py`` parses it with
  exactly that strptime format).
* ``@now_epoch`` — the fixture's ``now`` as an integer epoch.

The Go side must materialise a recipe identically; ``materialize_test.go``
asserts that by materialising every checked-in recipe and comparing the
resulting tree against a golden listing produced by this script.
"""

import json
import os
import sys
import time

ISO_MTIME_FORMAT = "%Y-%m-%dT%H:%M:%S%z"


def render(content, mtime, now):
    """Expand the content tokens for one file."""
    out = content.replace("@iso_mtime", time.strftime(ISO_MTIME_FORMAT, time.localtime(mtime)))
    out = out.replace("@now_epoch", str(int(now)))
    return out


def materialize(recipe, dest, now=None):
    """Write every file in the recipe under `dest` and return the `now` used."""
    now = time.time() if now is None else now
    os.makedirs(dest, exist_ok=True)
    for entry in recipe.get("dirs", []):
        os.makedirs(os.path.join(dest, entry), exist_ok=True)
    for entry in recipe.get("files", []):
        path = os.path.join(dest, entry["path"])
        parent = os.path.dirname(path)
        if parent:
            os.makedirs(parent, exist_ok=True)
        mtime = now - float(entry.get("age_seconds", 0))
        with open(path, "w", encoding="utf-8") as fh:
            fh.write(render(entry.get("content", ""), mtime, now))
        os.utime(path, (mtime, mtime))
    return now


def main(argv):
    if len(argv) != 3:
        print("usage: materialize.py <recipe.json> <dest-dir>", file=sys.stderr)
        return 2
    with open(argv[1], encoding="utf-8") as fh:
        recipe = json.load(fh)
    now = materialize(recipe, argv[2])
    print(int(now))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
