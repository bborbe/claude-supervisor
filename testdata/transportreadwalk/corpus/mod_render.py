"""A consumer one hop out: loads the panes module through the `_load` alias shape."""

import importlib.util
import os

HERE = os.path.dirname(os.path.abspath(__file__))


def _load(name, filename):
    spec = importlib.util.spec_from_file_location(name, os.path.join(HERE, filename))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


p = _load("mod_panes", "mod_panes.py")


def render():
    return p.panes()
