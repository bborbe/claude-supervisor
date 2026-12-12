"""Tests for scripts/service-guard.py."""

import importlib.util
import io
import json
import os
import subprocess
import sys
import tempfile
import unittest
from contextlib import redirect_stdout

_HERE = os.path.dirname(os.path.abspath(__file__))
_spec = importlib.util.spec_from_file_location(
    "service_guard", os.path.join(_HERE, "..", "service-guard.py"))
sg = importlib.util.module_from_spec(_spec)
sys.modules["service_guard"] = sg  # dataclass resolution looks the module up by name
_spec.loader.exec_module(sg)

LAUNCHCTL = '{\n\t"Label" = "x";\n\t"PID" = 56681;\n};\n'
FOOTPRINT = "attention-controller [56681]: 64-bit    Footprint: 865 MB\n    phys_footprint: 865 MB\n"
SERVICE = {"label": "com.example.svc", "max_footprint_mb": 150, "max_cpu_pct": 5,
           "task": "Some Task", "vault": "v"}


class FakeRunner:
    def __init__(self, outputs):
        self.outputs = outputs
        self.calls = []

    def __call__(self, cmd):
        self.calls.append(cmd)
        for key, out in self.outputs.items():
            if cmd[: len(key)] == list(key):
                if isinstance(out, Exception):
                    raise out
                # A list is a sequence of successive answers — the CPU limb
                # samples the same command N times and needs N distinct values.
                if isinstance(out, list):
                    return out.pop(0)
                return out
        raise AssertionError(f"unexpected command {cmd}")


def status_json(value):
    return json.dumps({"key": "status", "name": "Some Task", "value": value})


def runner_for(fp=FOOTPRINT, cpu="3.0\n", status=None, set_out=""):
    return FakeRunner({
        ("launchctl", "list"): LAUNCHCTL,
        ("footprint",): fp,
        ("ps",): cpu,
        ("vault-cli", "--vault", "v", "task", "get"): status if status is not None else status_json("completed"),
        ("vault-cli", "--vault", "v", "task", "set"): set_out,
        ("vault-cli", "--vault", "v", "task", "clear"): "",
    })


def run_main(services, runner, *args):
    with tempfile.NamedTemporaryFile("w", suffix=".json", delete=False) as fh:
        json.dump(services, fh)
    out = io.StringIO()
    try:
        with redirect_stdout(out):
            rc = sg.main(["--config", fh.name, *args], runner=runner, sleep=lambda _s: None)
    finally:
        os.unlink(fh.name)
    return rc, out.getvalue()


def measure(service, runner):
    """`sg.measure` with the sampling interval stubbed out.

    The 2 s gap between CPU samples is production behaviour; paying it once per
    call would add ~8 s to every test that measures a service.
    """
    return sg.measure(service, runner, sleep=lambda _s: None)


PATTERN_SERVICE = {"name": "session-exit-record.py",
                   "match": {"pgrep": "session-exit-record.py"},
                   "max_footprint_mb": 150, "max_cpu_pct": 5,
                   "task": "Some Task", "vault": "v"}


def match_runner(footprints, cpus, pids=None):
    """A runner for a `match` entry — `footprints` / `cpus` keyed by pid."""
    pids = list(footprints) if pids is None else pids
    outputs = {("pgrep", "-f"): "\n".join(str(p) for p in pids) + "\n"}
    for pid in pids:
        outputs[("footprint", "-p", str(pid))] = f"phys_footprint: {footprints[pid]} MB"
        outputs[("ps", "-o", "pcpu=", "-p", str(pid))] = f"{cpus[pid]}\n"
    return FakeRunner(outputs)


class ParseTest(unittest.TestCase):
    def test_footprint_units(self):
        self.assertEqual(sg.parse_footprint_mb("phys_footprint: 865 MB"), 865.0)
        self.assertEqual(sg.parse_footprint_mb("phys_footprint: 2 GB"), 2048.0)
        self.assertEqual(sg.parse_footprint_mb("phys_footprint: 2048 KB"), 2.0)
        self.assertEqual(sg.parse_footprint_mb("phys_footprint: 5,522 MB"), 5522.0)
        self.assertIsNone(sg.parse_footprint_mb("nothing here"))

    def test_launchctl_pid(self):
        self.assertEqual(sg.parse_launchctl_pid(LAUNCHCTL), 56681)
        self.assertIsNone(sg.parse_launchctl_pid('{\n\t"Label" = "x";\n};'))


class MeasureTest(unittest.TestCase):
    def test_breach_on_footprint(self):
        r = measure(SERVICE, runner_for())
        self.assertEqual(r.state, "BREACH")
        self.assertIn("footprint 865 MB > 150 MB", r.reason)

    def test_breach_on_cpu(self):
        r = measure(SERVICE, runner_for(fp="phys_footprint: 100 MB", cpu="12.9"))
        self.assertEqual(r.state, "BREACH")
        self.assertIn("cpu 12.9% > 5%", r.reason)

    def test_ok_within_bar(self):
        r = measure(SERVICE, runner_for(fp="phys_footprint: 100 MB", cpu="1.0"))
        self.assertEqual(r.state, "OK")

    def test_unknown_when_not_running(self):
        runner = FakeRunner({("launchctl", "list"): '{\n\t"Label" = "x";\n};'})
        self.assertEqual(measure(SERVICE, runner).state, "UNKNOWN")

    def test_unknown_when_footprint_unreadable(self):
        self.assertEqual(measure(SERVICE, runner_for(fp="garbage")).state, "UNKNOWN")


GUARDED = dict(SERVICE, max_cpu_pct=75)
# The recorded burst pattern of the daemon this guard flapped: individual
# samples far above the bar, the median far below it.
BURST = ["361.7\n", "57.8\n", "0.7\n", "12.0\n", "231.7\n"]


class MedianTest(unittest.TestCase):
    """The CPU limb compares a median of N samples, not one point reading."""

    def test_burst_pattern_reads_ok_because_the_median_is_compared(self):
        r = measure(GUARDED, runner_for(fp="phys_footprint: 100 MB", cpu=list(BURST)))
        self.assertEqual(r.state, "OK")
        self.assertAlmostEqual(r.cpu_pct, 57.8)
        self.assertIn("median of 5 samples @ 2s", r.line())
        # The last sample alone would have breached — the point reading the
        # guard used to take reopened the row on exactly this value.
        self.assertGreater(float(BURST[-1]), GUARDED["max_cpu_pct"])

    def test_sustained_high_median_breaches(self):
        r = measure(GUARDED, runner_for(fp="phys_footprint: 100 MB", cpu=["90.0\n"] * 5))
        self.assertEqual(r.state, "BREACH")
        self.assertIn("cpu 90.0% > 75%", r.reason)

    def test_cpu_is_sampled_the_stated_number_of_times(self):
        runner = runner_for(fp="phys_footprint: 100 MB", cpu=list(BURST))
        measure(GUARDED, runner)
        self.assertEqual(len([c for c in runner.calls if c[:1] == ["ps"]]), sg.CPU_SAMPLES)
        self.assertGreaterEqual(sg.CPU_SAMPLES, 5)

    def test_footprint_stays_a_single_read_per_pid(self):
        runner = runner_for(fp="phys_footprint: 100 MB", cpu=list(BURST))
        measure(GUARDED, runner)
        self.assertEqual(len([c for c in runner.calls if c[:1] == ["footprint"]]), 1)

    def test_match_entry_compares_median_of_round_sums(self):
        # Neither instance is over the bar on its own; the aggregate is.
        runner = FakeRunner({
            ("pgrep", "-f"): "11\n22\n",
            ("footprint", "-p", "11"): "phys_footprint: 10 MB",
            ("footprint", "-p", "22"): "phys_footprint: 20 MB",
            ("ps", "-o", "pcpu=", "-p", "11"): ["30.0\n"] * 5,
            ("ps", "-o", "pcpu=", "-p", "22"): ["50.0\n"] * 5,
        })
        r = measure(dict(PATTERN_SERVICE, max_cpu_pct=75), runner)
        self.assertAlmostEqual(r.cpu_pct, 80.0)
        self.assertEqual(r.state, "BREACH")


class MainTest(unittest.TestCase):
    def test_missing_config_is_not_an_error(self):
        out = io.StringIO()
        with redirect_stdout(out):
            rc = sg.main(["--config", "/nonexistent/service-guard.json"], runner=runner_for())
        self.assertEqual(rc, 0)
        self.assertIn("no config", out.getvalue())

    def test_breach_without_apply_reports_only(self):
        runner = runner_for()
        rc, out = run_main([SERVICE], runner)
        self.assertEqual(rc, 0)
        self.assertIn("BREACH", out)
        self.assertFalse(any(c[0] == "vault-cli" for c in runner.calls))

    def test_apply_reopens_terminal_row(self):
        runner = runner_for(status=status_json("completed"))
        rc, out = run_main([SERVICE], runner, "--apply")
        self.assertEqual(rc, 0)
        self.assertIn('REOPENED "Some Task" (was completed)', out)
        writes = [c for c in runner.calls if c[:4] == ["vault-cli", "--vault", "v", "task"] and c[4] != "get"]
        self.assertEqual(writes, [
            ["vault-cli", "--vault", "v", "task", "set", "Some Task", "phase", "execution"],
            ["vault-cli", "--vault", "v", "task", "clear", "Some Task", "completed_date"],
            ["vault-cli", "--vault", "v", "task", "set", "Some Task", "status", "in_progress"],
        ])

    def test_failed_clear_leaves_the_row_terminal_for_a_retry(self):
        # The status write is last, so a clear that fails never reaches it and
        # the row still reads terminal on the next round.
        runner = runner_for()
        runner.outputs[("vault-cli", "--vault", "v", "task", "clear")] = RuntimeError("boom")
        rc, out = run_main([SERVICE], runner, "--apply")
        self.assertEqual(rc, 1)
        self.assertIn("REOPEN FAILED", out)
        status_writes = [c for c in runner.calls if c[4:5] == ["set"] and c[6:7] == ["status"]]
        self.assertEqual(status_writes, [])

    def test_apply_leaves_aborted_row_alone(self):
        runner = runner_for(status=status_json("aborted"))
        rc, out = run_main([SERVICE], runner, "--apply")
        self.assertEqual(rc, 0)
        self.assertIn("aborted — not reopened", out)
        self.assertFalse(any(c[4:5] in (["set"], ["clear"]) for c in runner.calls))

    def test_disabled_service_reads_off_and_exits_zero(self):
        runner = runner_for()
        rc, out = run_main([dict(SERVICE, enabled=False)], runner, "--apply")
        self.assertEqual(rc, 0)
        self.assertIn("OFF — disabled in config", out)
        self.assertEqual(runner.calls, [])

    def test_enabled_must_be_a_bool(self):
        rc, out = run_main([dict(SERVICE, enabled="no")], runner_for())
        self.assertEqual(rc, 1)
        self.assertIn("enabled must be true or false", out)

    def test_title_containing_failed_does_not_fail_a_clean_reopen(self):
        svc = dict(SERVICE, task="Fix FAILED nightly build")
        rc, out = run_main([svc], runner_for(), "--apply")
        self.assertEqual(rc, 0)
        self.assertIn("REOPENED", out)

    def test_status_read_error_is_reopen_failed_not_already_open(self):
        err = json.dumps({"error": "find task: file not found", "success": False})
        rc, out = run_main([SERVICE], runner_for(status=err), "--apply")
        self.assertEqual(rc, 1)
        self.assertIn("REOPEN FAILED", out)
        self.assertNotIn("already open", out)

    def test_write_failure_is_reopen_failed(self):
        rc, out = run_main([SERVICE], runner_for(set_out=RuntimeError("boom")), "--apply")
        self.assertEqual(rc, 1)
        self.assertIn("REOPEN FAILED", out)

    def test_apply_leaves_open_row_alone(self):
        runner = runner_for(status=status_json("in_progress"))
        _, out = run_main([SERVICE], runner, "--apply")
        self.assertIn("already open", out)
        self.assertFalse(any(c[4:5] == ["set"] for c in runner.calls))

    def test_apply_does_nothing_when_ok(self):
        runner = runner_for(fp="phys_footprint: 100 MB", cpu="1.0")
        run_main([SERVICE], runner, "--apply")
        self.assertFalse(any(c[0] == "vault-cli" for c in runner.calls))

    def test_malformed_config_is_refused_not_a_traceback(self):
        rc, out = run_main([{"label": "x"}], runner_for())
        self.assertEqual(rc, 1)
        self.assertIn("REFUSED", out)
        self.assertIn("missing max_footprint_mb", out)

    def test_bad_entries_are_refused(self):
        for bad, needle in (
            (dict(SERVICE, max_footprint_mb=0), "greater than 0"),
            (dict(SERVICE, max_footprint_mb=-5), "greater than 0"),
            (dict(SERVICE, max_footprint_mb=True), "not a number"),
            (dict(SERVICE, max_cpu_pct=False), "not a number"),
            (dict(SERVICE, label=""), "non-empty string"),
            (dict(SERVICE, task=["x"]), "non-empty string"),
            (dict(SERVICE, vault=None), "non-empty string"),
            (dict(SERVICE, task="--vault"), "must not start with '-'"),
        ):
            with self.subTest(bad=bad):
                runner = runner_for()
                rc, out = run_main([bad], runner)
                self.assertEqual(rc, 1)
                self.assertIn("REFUSED", out)
                self.assertIn(needle, out)
                self.assertEqual(runner.calls, [])

    def test_json_holds_on_early_exits(self):
        out = io.StringIO()
        with redirect_stdout(out):
            rc = sg.main(["--config", "/nonexistent/service-guard.json", "--json"], runner=runner_for())
        self.assertEqual(rc, 0)
        self.assertEqual(json.loads(out.getvalue()), {"readings": [], "outcomes": [], "error": None})

        rc, out = run_main([{"label": "x"}], runner_for(), "--json")
        self.assertEqual(rc, 1)
        payload = json.loads(out)
        self.assertEqual(payload["readings"], [])
        self.assertIn("missing", payload["error"])

    def test_non_numeric_bar_is_refused(self):
        rc, out = run_main([dict(SERVICE, max_footprint_mb="150")], runner_for())
        self.assertEqual(rc, 1)
        self.assertIn("not a number", out)

    def test_entry_without_cpu_bar_skips_ps(self):
        svc = {k: v for k, v in SERVICE.items() if k != "max_cpu_pct"}
        runner = runner_for(fp="phys_footprint: 100 MB")
        rc, out = run_main([svc], runner)
        self.assertEqual(rc, 0)
        self.assertIn("OK", out)
        self.assertFalse(any(c[0] == "ps" for c in runner.calls))

    def test_json_output(self):
        _, out = run_main([SERVICE], runner_for(), "--json")
        payload = json.loads(out)
        self.assertEqual(payload["readings"][0]["state"], "BREACH")
        self.assertEqual(payload["outcomes"], [])

    def test_unknown_exits_non_zero(self):
        rc, out = run_main([SERVICE], runner_for(fp="garbage"))
        self.assertEqual(rc, 1)
        self.assertIn("UNKNOWN", out)


class PatternEntryTest(unittest.TestCase):
    """A `match` entry guards a set of processes: aggregate bars, per-instance lines."""

    # Known values, chosen so max and sum cannot be confused: footprints
    # 10/40/25 (max 40, sum 75), CPU 0.2/0.3/0.4 (max 0.4, sum 0.9).
    FP = {101: 10, 102: 40, 103: 25}
    CPU = {101: 0.2, 102: 0.3, 103: 0.4}

    def test_aggregate_is_max_footprint_and_summed_cpu(self):
        r = measure(PATTERN_SERVICE, match_runner(self.FP, self.CPU))
        self.assertEqual(r.state, "OK")
        self.assertEqual(r.footprint_mb, 40.0)  # the max, never 75 (the sum)
        self.assertAlmostEqual(r.cpu_pct, 0.9)  # the sum, never 0.4 (the max)
        self.assertEqual(r.max_footprint_pid, 102)
        self.assertEqual(len(r.instances), 3)

    def test_breach_names_the_pid_holding_the_max(self):
        svc = dict(PATTERN_SERVICE, max_footprint_mb=1)
        rc, out = run_main([svc], match_runner(self.FP, self.CPU))
        self.assertEqual(rc, 0)
        self.assertIn("BREACH", out)
        self.assertIn("(pid 102)", out)
        details = [ln for ln in out.splitlines()
                   if ln.startswith("service-guard: session-exit-record.py · pid")]
        self.assertEqual(len(details), 3)  # one per instance

    def test_zero_match_reads_unknown_and_exits_one(self):
        rc, out = run_main([PATTERN_SERVICE], match_runner({}, {}, pids=[]))
        self.assertEqual(rc, 1)
        self.assertIn("UNKNOWN", out)
        self.assertIn("no process matched", out)
        self.assertNotIn(" OK ", out)

    def test_pgrep_exit_one_is_zero_match_not_a_failure(self):
        # `pgrep` exits 1 on no match, and `run()` raises on any non-zero exit.
        runner = FakeRunner({("pgrep", "-f"): subprocess.CalledProcessError(1, ["pgrep"])})
        self.assertEqual(sg.resolve_pids(PATTERN_SERVICE, runner), [])

    def test_other_pgrep_failure_reads_unknown(self):
        runner = FakeRunner({("pgrep", "-f"): subprocess.CalledProcessError(2, ["pgrep"])})
        rc, out = run_main([PATTERN_SERVICE], runner)
        self.assertEqual(rc, 1)
        self.assertIn("UNKNOWN", out)
        self.assertIn("pid lookup failed", out)

    def test_label_entry_line_carries_the_cpu_statistic(self):
        r = measure(SERVICE, runner_for(fp="phys_footprint: 100 MB", cpu="1.0"))
        self.assertEqual(r.line(), "service-guard: com.example.svc OK · pid 56681"
                                   " · footprint 100 MB · cpu 1.0% (median of 5 samples @ 2s)")
        self.assertEqual(r.detail_lines(), [])

    def test_line_without_a_cpu_bar_has_no_statistic(self):
        svc = {k: v for k, v in SERVICE.items() if k != "max_cpu_pct"}
        r = measure(svc, runner_for(fp="phys_footprint: 100 MB"))
        self.assertEqual(r.line(), "service-guard: com.example.svc OK · pid 56681"
                                   " · footprint 100 MB")

    def test_single_instance_pattern_reports_the_aggregate(self):
        r = measure(PATTERN_SERVICE, match_runner({101: 10}, {101: 0.5}))
        self.assertEqual(r.state, "OK")
        self.assertIn("1 instance ·", r.line())

    def test_json_carries_the_instances(self):
        _, out = run_main([PATTERN_SERVICE], match_runner(self.FP, self.CPU), "--json")
        reading = json.loads(out)["readings"][0]
        self.assertEqual(reading["state"], "OK")
        self.assertEqual([i["pid"] for i in reading["instances"]], [101, 102, 103])

    def test_dual_shape_is_accepted_and_resolves_by_pattern(self):
        # Operator decision 2026-12-08: `label` + `match` together. `match`
        # resolves the pids; `label` is only the display name. This is the shape
        # a pre-`match` supervisor reads as one UNKNOWN entry, not a REFUSED list.
        svc = dict(PATTERN_SERVICE, label="session-exit-record.py")
        svc.pop("name")
        runner = match_runner({101: 10, 102: 40}, {101: 0.2, 102: 0.3})
        rc, out = run_main([svc], runner)
        self.assertEqual(rc, 0)
        self.assertIn("session-exit-record.py OK · 2 instances", out)
        # resolved by pgrep, never launchctl
        self.assertTrue(any(c[0] == "pgrep" for c in runner.calls))
        self.assertFalse(any(c[0] == "launchctl" for c in runner.calls))

    def test_dual_shape_prefers_label_over_name_for_display(self):
        svc = dict(PATTERN_SERVICE, label="the-label")
        r = measure(svc, match_runner({101: 10}, {101: 0.1}))
        self.assertEqual(r.label, "the-label")

    def test_neither_label_nor_match_is_refused(self):
        svc = {k: v for k, v in PATTERN_SERVICE.items() if k != "match"}
        rc, out = run_main([svc], runner_for())
        self.assertEqual(rc, 1)
        self.assertIn("needs a label or a match", out)

    def test_match_without_name_or_label_is_refused(self):
        svc = {k: v for k, v in PATTERN_SERVICE.items() if k != "name"}
        rc, out = run_main([svc], match_runner({101: 10}, {101: 0.1}))
        self.assertEqual(rc, 1)
        self.assertIn("needs a name (or label) alongside match", out)

    def test_bad_match_is_refused(self):
        for bad, needle in (
            ({"pgrep": ""}, "non-empty string"),
            ({"pgrep": 5}, "non-empty string"),
            ({"pgrep": "-x"}, "must not start with '-'"),
            ("notadict", "must be an object"),
        ):
            with self.subTest(bad=bad):
                rc, out = run_main([dict(PATTERN_SERVICE, match=bad)],
                                   match_runner({101: 10}, {101: 0.1}))
                self.assertEqual(rc, 1)
                self.assertIn("REFUSED", out)
                self.assertIn(needle, out)


if __name__ == "__main__":
    unittest.main()
