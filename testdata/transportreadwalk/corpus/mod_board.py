"""A consumer two hops out: loads the render module, which loads the panes module."""

import importlib.util
import os

HERE = os.path.dirname(os.path.abspath(__file__))


def _load(name, filename):
    spec = importlib.util.spec_from_file_location(name, os.path.join(HERE, filename))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


r = _load("mod_render", "mod_render.py")


def board():
    return r.render()


def board_lines():
    return board().splitlines()
