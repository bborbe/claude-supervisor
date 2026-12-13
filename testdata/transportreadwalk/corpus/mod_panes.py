"""A transport call site: one function whose own subprocess call names `wezterm`."""

import subprocess


def wezterm_panes():
    out = subprocess.run(["wezterm", "cli", "list"], capture_output=True, text=True)
    return out.stdout


def panes():
    """One hop from the subprocess — the caller a one-hop walk would miss."""
    return [line for line in wezterm_panes().splitlines() if line.strip()]
