#!/usr/bin/env python3
"""Capture goldens for the who-needs-me function surface from the Python reference.

Every golden here is produced by calling the Python implementation in
`scripts/who-needs-me.py` — never by hand, and never from Go output. Re-run this
after any change to the Python reference; a golden that disagrees with the Python
is the bug.

    python3 testdata/wnmsurface/capture.py

Writes `<case>/input.json` and `<case>/golden.json` beside this file. Cases that
need a filesystem or a `wezterm` binary build a throwaway tree under a temp dir,
so the capture is reproducible on any host.
"""

import importlib.util
import json
import os
import pathlib
import subprocess
import sys
import tempfile

HERE = pathlib.Path(__file__).resolve().parent
REPO = HERE.parent.parent
REFERENCE = REPO / "scripts" / "who-needs-me.py"


def load_reference():
    spec = importlib.util.spec_from_file_location("who_needs_me", REFERENCE)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def write(case, given, golden):
    d = HERE / case
    d.mkdir(parents=True, exist_ok=True)
    (d / "input.json").write_text(json.dumps(given, indent=2, sort_keys=True) + "\n")
    (d / "golden.json").write_text(json.dumps(golden, indent=2, sort_keys=True) + "\n")
    print(f"  {case}: {json.dumps(golden, sort_keys=True)[:100]}")


# --- is_live ---------------------------------------------------------------
#
# Two clauses: a READABLE pane map that lacks the pane drops the row (None keeps
# it, {} drops everything), except a store-vouched row with pane "" which is
# exempt; and a `quiet` set drops the row unless the registry was unreadable.

def capture_is_live(wnm):
    panes = {"134": {"pane_id": 134}, "6": {"pane_id": 6}}
    cases = {
        "live-vouched-paneless-survives": (
            {"session_id": "s1", "pane": "", "store_vouched": True},
            panes,
            set(),
        ),
        "live-unvouched-paneless-drops": (
            {"session_id": "s2", "pane": "", "store_vouched": False},
            panes,
            set(),
        ),
        "live-readable-map-missing-pane-drops": (
            {"session_id": "s3", "pane": "999", "store_vouched": False},
            panes,
            set(),
        ),
        "live-nil-map-keeps": (
            {"session_id": "s4", "pane": "999", "store_vouched": False},
            None,
            set(),
        ),
        "live-empty-map-drops-everything": (
            {"session_id": "s5", "pane": "134", "store_vouched": True},
            {},
            set(),
        ),
        "live-quiet-drops": (
            {"session_id": "s6", "pane": "134", "store_vouched": True},
            panes,
            {"s6"},
        ),
        "live-not-quiet-keeps": (
            {"session_id": "s7", "pane": "134", "store_vouched": True},
            panes,
            {"other"},
        ),
    }
    for name, (rec, pmap, quiet) in cases.items():
        write(
            f"is_live/{name}",
            {"rec": rec, "pmap": pmap, "quiet": sorted(quiet)},
            bool(wnm.is_live(rec, pmap, quiet)),
        )


# --- wezterm_panes ---------------------------------------------------------
#
# The reference shells out to `wezterm cli list --format json`. A stub binary on
# PATH exercises the real parse and the pane_id keying without a live mux; a
# failing stub exercises the None refusal.

def capture_wezterm_panes(wnm):
    listing = (HERE / "wezterm_panes" / "live-listing.json").read_text()
    with tempfile.TemporaryDirectory() as tmp:
        stub = pathlib.Path(tmp) / "wezterm"
        stub.write_text(
            "#!/bin/sh\n"
            "if [ \"$STUB_FAIL\" = \"1\" ]; then echo 'mux not running' >&2; exit 1; fi\n"
            f"cat {HERE / 'wezterm_panes' / 'live-listing.json'}\n"
        )
        stub.chmod(0o755)
        old_path = os.environ["PATH"]
        os.environ["PATH"] = tmp + os.pathsep + old_path
        try:
            os.environ.pop("STUB_FAIL", None)
            got = wnm.wezterm_panes()
            write(
                "wezterm_panes/live-listing",
                {"source": "wezterm_panes/live-listing.json", "stub": "exit 0"},
                {k: v["pane_id"] for k, v in got.items()},
            )
            os.environ["STUB_FAIL"] = "1"
            failed = wnm.wezterm_panes()
            write(
                "wezterm_panes/unreadable-is-none",
                {"source": "none", "stub": "exit 1"},
                failed,
            )
        finally:
            os.environ.pop("STUB_FAIL", None)
            os.environ["PATH"] = old_path
    _ = listing


def main():
    if not REFERENCE.exists():
        sys.exit(f"reference not found: {REFERENCE}")
    wnm = load_reference()
    print(f"capturing from {REFERENCE}")
    capture_is_live(wnm)
    capture_wezterm_panes(wnm)
    print("done")


if __name__ == "__main__":
    main()
