"""A second transport call site, naming the other argv[0] — `ps`."""

import subprocess


def process_table():
    out = subprocess.run(["ps", "-eo", "pid,command"], capture_output=True, text=True)
    return out.stdout
