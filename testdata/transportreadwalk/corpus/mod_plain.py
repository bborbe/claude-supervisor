"""Neither a seed nor a consumer: stdlib calls only, and one call to an unknown name.

The unknown name must produce no edge — `callees()` keeps it only when the target
module defines it, so `nowhere()` resolving to nothing is the negative control that
proves the walk is not inventing edges for every bare call.
"""

import os
import json


def encode(value):
    return json.dumps(value)


def join_parts(a, b):
    return os.path.join(a, b)


def calls_an_undefined_name():
    return nowhere()


def calls_stdlib_and_own_helper():
    return join_parts("a", encode("b"))
