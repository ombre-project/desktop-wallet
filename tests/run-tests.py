#!/usr/bin/env python3.15
# /// script
# requires-python = ">=3.15"
# dependencies = []
# ///
# Test runner of Ombre's desktop wallet, version 3. Standard library only; for Linux, macOS and Windows.
# Its runner, start lines, logs and hang detection are those of the web wallet's tests/ombre/run-tests.py.
#
# Runs the desktop wallet's tests from its source folder. Before every test it prints one start line,
#     === HH:MM:SS <relative path> ===        (at most 100 characters)
# and after it one result line with the time it took and its peak memory: the resident memory of all of its
# processes together, sampled every second (on Windows, the most that they had asked for together). Every line a
# test prints goes, with the time it arrived, straight into build/logs/<mode>.txt. A test that prints nothing for
# --stall minutes, or runs longer than --limit minutes, is stopped together with every process it started.
#
# Modes:
#   selftest  proves on this machine that start lines, logging and hang detection work (about 10 s)
#   unit      the tests beside the Go code: `go vet` for the four platforms, and `go test` for every package
#   chain     builds the test chain, unless build/testnet-chain/chain.json says it is there: block 1, the testnet
#             claims block, mined through ombred's calc_pow RPC, and 20 more (about a minute on 2 cores)
#   checks    the checks in tests/, against build/ombre-wallet-gui, with Ombre's programs. Those of commits 1.3 and 1.2
#             run on all systems, and need only the programs: --ombre-bin names their folder. That of commit 1.1 is for
#             Linux. It needs the test chain too, and --ombre, which names an Ombre source folder whose programs are
#             built in build/release/bin; and Chrome or Chromium. With the chain, that of 1.3 looks at more. No window is
#             shown where there is no desktop session
#
# Results: build/logs/<mode>-summary.txt (one line per test, with its time and peak memory) and
# build/logs/<mode>-failures.txt (the output of every test that did not pass).
# Exit code: 0 when every test passed, 1 when any did not, 130 after Ctrl+C.
#
# Run from the desktop wallet's source folder, after build.py:
#   python3.15 tests/run-tests.py selftest
#   python3.15 tests/run-tests.py unit
#   python3.15 tests/run-tests.py --ombre <Ombre source folder> chain
#   python3.15 tests/run-tests.py --ombre <Ombre source folder> checks
# or, on any system, with Ombre's published programs:
#   python3.15 tests/ombre_release.py
#   python3.15 tests/run-tests.py --ombre-bin build/ombre-release/<platform> checks
import sys

if sys.version_info < (3, 15):
    sys.exit(f"run-tests.py needs Python 3.15 or newer; this is Python {sys.version.split()[0]}.")

import argparse, fnmatch, os, queue, re, shutil, subprocess, threading, time
from dataclasses import dataclass, field
from pathlib import Path

import anywhere
import build  # build.py; anywhere.py has found it
import computer

LOGS = Path("build/logs")
ANSI = re.compile(r"\x1b\[[0-9;?]*[A-Za-z]")             # colour codes in the programs' log lines
WIDTH = 100                                         # longest start line
CHECKS_FOLDER = "tests"                             # the checks, beside this runner
CHECKS = ("commit-1.3-check.py", "commit-1.2-check.py", "commit-1.1-check.py")  # newest first
NEED_CHAIN = ("commit-1.1-check.py",)               # and Linux, and Ombre's source folder
CHAIN_BUILDER = f"{CHECKS_FOLDER}/ombre_testnet.py"
PASSED = ("PASS",)


@dataclass(slots=True)
class Test:
    name: str                       # what selects the test: a script, or a folder with Go code
    path: str                       # relative path of the file or folder that holds it
    status: str = ""                # PASS FAIL STALLED LIMIT STOPPED NOT-RUN
    seconds: float = 0.0
    peak_mb: float | None = None
    output: list[str] = field(default_factory=list)

    @property
    def label(self) -> str:
        return self.path if self.name == self.path else f"{self.path} {self.name}"


def start_line(label: str) -> str:
    stamp = time.strftime("%H:%M:%S")
    room = WIDTH - len(f"=== {stamp}  ===")
    if len(label) > room:
        label = "..." + label[len(label) - room + 3:]
    return f"=== {stamp} {label} ==="


def scratch_home(mode: str) -> dict:
    """An environment whose HOME is a fresh, empty folder in build/, so the tests write nothing to ~. Browsers on macOS
    and Windows need the real one: there the tests leave an empty folder ombre-wallet-gui among the caches."""
    if sys.platform != "linux":
        return dict(os.environ)
    home = Path("build/test-home") / mode
    shutil.rmtree(home, ignore_errors=True)
    home.mkdir(parents=True)
    return dict(os.environ, HOME=str(home.resolve()))


def globs_match(name: str, only: str, skip: str) -> bool:
    keep = not only or any(fnmatch.fnmatchcase(name, g) for g in only.split(":") if g)
    return keep and not any(fnmatch.fnmatchcase(name, g) for g in skip.split(":") if g)


class Runner:
    def __init__(self, mode: str, stall_min: float, limit_min: float, echo: bool, grace: float = 30.0):
        LOGS.mkdir(parents=True, exist_ok=True)
        self.mode, self.echo, self.grace = mode, echo, grace
        self.stall, self.limit = stall_min * 60, limit_min * 60
        self.log = open(LOGS / f"{mode}.txt", "w", encoding="utf-8", errors="replace")
        self.tests: list[Test] = []
        self.notes: list[str] = []
        self.begun = time.monotonic()
        self.test_started = self.last_output = self.begun
        self.group: computer.Group | None = None        # the running child, and what it has started
        self.max_peak = 0.0                             # peak memory of all children, in MB

    # --- output -------------------------------------------------------------------------------
    def say(self, text: str, *, stamp: bool = True, show: bool = True) -> None:
        self.log.write(f"[{time.strftime('%H:%M:%S')}] {text}\n" if stamp else text + "\n")
        self.log.flush()
        if show:
            print(text, flush=True)

    def begin(self, test: Test) -> None:
        test.seconds = 0.0
        self.test_started = time.monotonic()
        self.say(start_line(test.label), stamp=False)

    def end(self, test: Test, status: str, seconds: float | None = None) -> None:
        test.status = status
        test.seconds = time.monotonic() - self.test_started if seconds is None else seconds
        peak = "" if test.peak_mb is None else f"  {test.peak_mb:,.0f} MB"
        self.say(f"    {status} {test.seconds:.2f} s{peak}")

    # --- one child process --------------------------------------------------------------------
    def child(self, cmd: list[str], on_line, env: dict | None = None) -> tuple[int, str, float]:
        """Runs cmd as a group of its own. Every output line is logged, then given to on_line.
        Returns (exit code, why it was killed: "" or STALLED or LIMIT, peak memory in MB)."""
        group = self.group = computer.Group(cmd, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, env=env)
        lines: queue.SimpleQueue = queue.SimpleQueue()

        def read() -> None:
            for raw in iter(group.process.stdout.readline, b""):
                lines.put(raw)
            lines.put(None)

        threading.Thread(target=read, daemon=True).start()
        self.last_output = self.test_started = time.monotonic()
        why, killed_at, exited_at, sampled, group_peak = "", 0.0, 0.0, 0.0, 0.0
        while True:
            if time.monotonic() - sampled >= 1:
                sampled = time.monotonic()
                group_peak = max(group_peak, group.memory())
            try:
                raw = lines.get(timeout=1)
            except queue.Empty:
                now = time.monotonic()
                if not why:
                    if now - self.last_output > self.stall:
                        why = "STALLED"
                    elif now - self.test_started > self.limit:
                        why = "LIMIT"
                    if why:
                        killed_at = now
                        self.say(f"    no output for {now - self.last_output:.0f} s" if why == "STALLED"
                                 else f"    running for {now - self.test_started:.0f} s", show=False)
                        group.ask()
                elif now - killed_at > self.grace:
                    group.kill()
                    if now - killed_at > self.grace + 10:
                        break                       # a process outside the group still holds the pipe
                if group.collect():                 # exited, yet something it started keeps the pipe open
                    exited_at = exited_at or now
                    if now - exited_at > 5:
                        group.kill()
                        if now - exited_at > 10:
                            break
                continue
            if raw is None:
                break
            self.last_output = time.monotonic()
            text = ANSI.sub("", raw.decode("utf-8", "replace")).rstrip("\r\n")
            self.say(text, show=self.echo)
            on_line(text)
        deadline = time.monotonic() + self.grace
        while not group.collect():
            if time.monotonic() > deadline:
                group.kill()
            time.sleep(0.1)
        peak = max(group.largest, group_peak)       # the first is for a test that ends within a second
        self.max_peak = max(self.max_peak, peak)
        if group.runs():                            # the child is gone, but something it started is not
            self.notes.append(f"{' '.join(map(str, cmd))[:80]}: left processes running; they were stopped")
            self.say("    left processes running; stopping them", show=True)
            self.stop_child()
        self.group = None
        return group.process.returncode, why, peak

    def stop_child(self) -> None:
        if self.group:
            self.group.ask()
            time.sleep(2)
            self.group.kill()

    # --- results -------------------------------------------------------------------------------
    def report(self) -> int:
        for t in self.tests:
            if not t.status:
                t.status = "NOT-RUN"
        bad = [t for t in self.tests if t.status not in PASSED]
        counts: dict[str, int] = {}
        for t in self.tests:
            key = t.status.split("(")[0]
            counts[key] = counts.get(key, 0) + 1
        took = time.monotonic() - self.begun
        total = (f"TOTAL {len(self.tests)} tests: " + ", ".join(f"{k} {v}" for k, v in sorted(counts.items()))
                 + f"; {int(took // 60)} min {int(took % 60)} s; peak memory {self.max_peak:,.0f} MB")
        with open(LOGS / f"{self.mode}-summary.txt", "w", encoding="utf-8") as f:
            for t in self.tests:
                peak = "" if t.peak_mb is None else f"{t.peak_mb:7,.0f} MB"
                f.write(f"{t.status:<18} {t.seconds:9.2f} s {peak:>10}  {t.label}\n")
            for note in self.notes:
                f.write(f"NOTE {note}\n")
            f.write(total + "\n")
        with open(LOGS / f"{self.mode}-failures.txt", "w", encoding="utf-8") as f:
            for t in bad:
                f.write(f"=== {t.status} {t.label} ===\n")
                f.write("\n".join(t.output[-200:]) + "\n\n")   # the last 200 lines of each
        self.say("")
        for note in self.notes:
            self.say(f"NOTE {note}")
        for t in bad:
            self.say(f"{t.status:<18} {t.label}")
            said = [line for line in t.output if line.startswith("FAIL ") or "_test.go:" in line]  # by a check or a Go test
            for line in said[:10]:
                self.say(f"    {line.strip()[:500]}")
        self.say(total)
        self.say("Logs: " + ", ".join(f"{LOGS.as_posix()}/{self.mode}{part}.txt" for part in ("", "-summary", "-failures")))
        self.log.close()
        return 0 if not bad else 1


def run_each(r: Runner, tests: list[Test], command, judge, env=lambda t: None, finish=None) -> int:
    r.tests = tests
    current: Test | None = None
    try:
        for t in tests:
            current = t
            r.begin(t)
            rc, why, peak = r.child(command(t), t.output.append, env(t))
            t.peak_mb = peak
            r.end(t, why or judge(rc, t))
            current = None
    except KeyboardInterrupt:
        r.stop_child()
        if current is not None and not current.status:
            r.end(current, "STOPPED")
        r.notes.append("stopped with Ctrl+C")
        r.report()
        return 130
    if finish is not None:
        finish()
    return r.report()


def ombre_args(args) -> list[str]:
    return ["--ombre", str(args.ombre), "--ombre-bin", str(args.ombre_bin), "--chain", args.chain]


def run_chain(args) -> int:
    r = Runner("chain", args.stall, args.limit, True)
    if (Path(args.chain) / "chain.json").is_file():
        r.say(f"The test chain is in {args.chain}; delete that folder to build it again.", stamp=False)
    test = Test(CHAIN_BUILDER, CHAIN_BUILDER)
    env = dict(os.environ, PYTHONUNBUFFERED="1", PYTHONDONTWRITEBYTECODE="1")
    return run_each(r, [test], lambda t: [sys.executable, CHAIN_BUILDER, *ombre_args(args)],
                    lambda rc, t: "PASS" if rc == 0 and any(s.startswith("CHAIN READY") for s in t.output)
                    else "FAIL", lambda t: env)


def run_unit(args) -> int:
    go = build.find_go()
    if not Path("ui/dist/app.js").is_file():
        sys.exit("ui/dist is not built: run build.py first.")
    tests = [Test(f"go vet for {name}", "go.mod") for name in build.PLATFORMS]
    tests += [Test(folder, folder) for folder in sorted({file.parent.as_posix() for file in Path("internal").rglob("*_test.go")})]

    def command(t: Test) -> list[str]:
        return [go, "vet", "./..."] if t.path == "go.mod" else [go, "test", "-count=1", "-v", f"./{t.path}"]

    platforms = {f"go vet for {name}": platform for name, platform in build.PLATFORMS.items()}
    return run_each(Runner("unit", args.stall, args.limit, False), tests, command,
                    lambda rc, t: "PASS" if rc == 0 else "FAIL", lambda t: build.go_env(*platforms.get(t.name, ())))


def run_checks(args) -> int:
    if not anywhere.PROGRAM.is_file():
        sys.exit(f"{anywhere.PROGRAM.as_posix()} is not built: run build.py first.")
    names = [c for c in CHECKS if globs_match(c, args.only or "", args.skip or "")]
    left_out = [c for c in names if c in NEED_CHAIN and not args.ombre]
    names = [c for c in names if c not in left_out]
    if not names:
        sys.exit("None of these checks can run" + (": they need --ombre, and the test chain." if left_out else "."))
    if args.ombre and not (Path(args.chain) / "chain.json").is_file():
        sys.exit(f"The test chain is not built in {args.chain}: run this runner's chain mode first.")
    tests = [Test(s, s) for s in (f"{CHECKS_FOLDER}/{c}" for c in names)]
    r = Runner("checks", args.stall, args.limit, True)
    r.say(f"{len(tests)} check script{'s' * (len(tests) != 1)} against {anywhere.PROGRAM.as_posix()}, with the programs in {args.ombre_bin}; "
          f"stall {args.stall:g} min, limit {args.limit:g} min each", stamp=False)
    r.notes += [f"{c} was left out: it is for Linux, and needs --ombre and the test chain" for c in left_out]
    anywhere.make_stand_in()                # here, because the checks have an empty home folder without Go's files
    env = dict(scratch_home("checks"), PYTHONUNBUFFERED="1", PYTHONDONTWRITEBYTECODE="1")

    def leftovers() -> None:                # a check should write only into its own temporary folder
        home = Path("build/test-home/checks")
        if left := sorted(p.name for p in home.iterdir()) if home.is_dir() else []:
            r.notes.append(f"the checks wrote into their home folder {home}: {', '.join(left)}")

    programs = ["--ombre-bin", str(args.ombre_bin)]
    browser = ["--browser", args.browser] if args.browser else []
    others = ["--others", *args.others] if args.others is not None else []
    named = [*([args.browser] if args.browser else []), *(args.others or [])]
    options = {
        "commit-1.3-check.py": [*programs, *(["--chain", args.chain] if args.ombre else []), *(["--browsers", *named] if named else [])],
        "commit-1.2-check.py": [*programs, "--expect", *args.expect],
        "commit-1.1-check.py": [*ombre_args(args), *browser, *others],
    }
    return run_each(r, tests, lambda t: [sys.executable, t.name, *options[Path(t.name).name]],
                    lambda rc, t: "PASS" if rc == 0 else "FAIL", lambda t: env, finish=leftovers)


def run_selftest(args) -> int:
    py = sys.executable
    cases = [
        ("selftest/pass.py", "print('one'); print('two')", "PASS"),
        ("selftest/fail.py", "print('about to fail'); raise SystemExit(1)", "FAIL"),
        ("selftest/hang.py", "import time; print('before the hang', flush=True); time.sleep(120)", "STALLED"),
        ("selftest/ignores-sigterm.py",
         "import signal, time; signal.signal(signal.SIGTERM, signal.SIG_IGN); print('stubborn', flush=True); "
         "time.sleep(120)", "STALLED"),
        ("selftest/leaves-a-process.py",
         "import subprocess, sys; subprocess.Popen([sys.executable, '-c', 'import time; time.sleep(120)'], "
         "stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL); print('started a process')", "PASS"),
        ("selftest/no-newline.py", "import sys, time; sys.stdout.write('half a line'); sys.stdout.flush(); "
         "time.sleep(120)", "STALLED"),
    ]
    r = Runner("selftest", 2 / 60, 1, False, grace=2.0)
    r.say("Six small programs; they are meant to end PASS, FAIL, STALLED, STALLED, PASS, STALLED.", stamp=False)
    tests = [Test(name, name) for name, _, _ in cases]
    code = {name: src for name, src, _ in cases}
    run_each(r, tests, lambda t: [py, "-c", code[t.name]], lambda rc, t: "PASS" if rc == 0 else "FAIL")
    problems = [f"{t.name}: {t.status}, expected {want}" for t, (_, _, want) in zip(tests, cases) if t.status != want]
    log = (LOGS / "selftest.txt").read_text(encoding="utf-8")
    for text in ("before the hang", "stubborn", "half a line"):
        if text not in log:
            problems.append(f"the line {text!r} is missing from {LOGS}/selftest.txt")
    if not any("left processes running" in n for n in r.notes):
        problems.append("the process left behind by leaves-a-process.py was not noticed")
    if any("time.sleep(120)" in p.command for p in computer.processes().values()):
        problems.append("a selftest process is still running")
    lengths = [len(line) for line in log.splitlines() if line.startswith("=== ")]
    if not lengths or max(lengths) > WIDTH:
        problems.append(f"a start line is longer than {WIDTH} characters")
    long_label = "tests/unit_tests/" + "x" * 150 + ".cpp Suite.test"
    if len(start_line(long_label)) != WIDTH or not start_line(long_label).endswith("Suite.test ==="):
        problems.append("long start lines are not cut to 100 characters")
    print()
    print("\n".join(problems) if problems else "SELFTEST PASSED: start lines, logging, hang detection and cleanup work")
    return 1 if problems else 0


def main() -> int:
    p = argparse.ArgumentParser(description="Runs the desktop wallet's tests with a start line per test and hang detection.")
    p.add_argument("mode", choices=["selftest", "unit", "chain", "checks"])
    p.add_argument("--ombre", help="Ombre's source folder, with its programs built in build/release/bin (for the test chain, and what needs it)")
    p.add_argument("--ombre-bin", help="the folder with Ombre's programs (default <Ombre source>/build/release/bin)")
    p.add_argument("--chain", default="build/testnet-chain", help="the test chain (default build/testnet-chain)")
    p.add_argument("--browser", help="Chrome or Chromium for the checks (default: the first one on PATH)")
    p.add_argument("--others", nargs="*", help="other browsers for the checks (default: all others on PATH)")
    p.add_argument("--expect", nargs="*", default=[], help="browsers that must be there: chrome, chromium, firefox, opera")
    p.add_argument("--only", help="run only checks matching these globs, separated by ':'")
    p.add_argument("--skip", help="leave out checks matching these globs, separated by ':'")
    p.add_argument("--stall", type=float, default=5, help="minutes without output before a test is stopped (5)")
    p.add_argument("--limit", type=float, default=30, help="minutes one test may run (30)")
    args = p.parse_args()
    if not Path("internal/bridge/bridge.go").is_file() or not Path(CHAIN_BUILDER).is_file():
        sys.exit("Run this from the desktop wallet's source folder.")
    if args.mode in ("chain", "checks"):
        if not args.ombre and (args.mode == "chain" or not args.ombre_bin):
            sys.exit("--ombre is needed: Ombre's source folder, with its programs built in build/release/bin.")
        args.ombre = Path(args.ombre).expanduser().resolve() if args.ombre else None
        args.ombre_bin = (Path(args.ombre_bin).expanduser() if args.ombre_bin
                          else args.ombre / "build" / "release" / "bin").resolve()
        if not (args.ombre_bin / f"ombred{computer.EXE}").is_file():
            sys.exit(f"Ombre's programs are not in {args.ombre_bin}.")
        if args.ombre and not (args.ombre / "utils/ombre/block1.py").is_file():
            sys.exit(f"{args.ombre} is not an Ombre source folder.")
    return {"selftest": run_selftest, "unit": run_unit, "chain": run_chain, "checks": run_checks}[args.mode](args)


if __name__ == "__main__":
    sys.exit(main())
