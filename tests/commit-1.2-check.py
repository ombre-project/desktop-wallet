#!/usr/bin/env python3.15
# /// script
# requires-python = ">=3.15"
# dependencies = []
# ///
# Commit 1.2 check: the wallet as a whole on Linux, macOS and Windows, with Ombre's real programs, on a testnet that has
# only its block 0. Standard library only; needs Python 3.15 or newer, and Go as build.py does.
#
# It uses build/ombre-wallet-gui (build.py) and looks at
#   options    what the wallet says at a terminal
#   programs   Ombre's programs: how they are started, who can reach them, stopping the node and starting it again; and
#              on Windows, what the page says when their manifests are missing
#   endings    every way in which the wallet can end, with an open wallet: what is open is stored, the node closes its
#              database, and nothing goes on running
#   again      starting the wallet while one runs, and right after one was killed
#   browsers   the browsers that are installed: each opens the wallet's page in a real window, which reaches nobody else.
#              Without a desktop this part is left out
# and then at all that it has seen: no secret in any command line or log, and no connection to another computer.
#
# In the first parts a small program stands in for the browser (tests/stand-in), so that they are the same everywhere. What
# the page shows and does, tests/commit-1.1-check.py looks at, on Linux.
#
# Run from the desktop wallet's source folder, by itself or through tests/run-tests.py:
#   python3.15 tests/commit-1.2-check.py --ombre-bin <folder with Ombre's programs>
# Everything it writes is in build/check-1.2, which is removed when all is well, but for the pictures of the browsers'
# windows in build/pictures.
import sys

if sys.version_info < (3, 15):
    sys.exit(f"This script needs Python 3.15 or newer; this is Python {sys.version.split()[0]}.")

import argparse, contextlib, os, re, shutil, signal, subprocess, time
from pathlib import Path

import anywhere
import computer as c
from anywhere import OMBRES, PROGRAM, Page, Wallet
from computer import until
from desktop import Rpc, check, finish, say, skip

WORK, PICTURES = Path("build/check-1.2"), Path("build/pictures")
VERSION = re.search(r'const version = "(.+)"', Path("main.go").read_text())[1]
BLOCK_0 = "d482cf7fd283590e41da304e6b5c539be31449a59e1c8dcdbf44287eb87f0a1b"  # of the testnet
FILE = "savings"  # the name of a wallet file, and its password


@contextlib.contextmanager
def section(name: str):
    """A part of the check. Something in it that does not work is a failed check, and the other parts go on."""
    say(name)
    try:
        yield
    except Exception as error:
        check(False, f"{name}: this part stopped", f"{type(error).__name__}: {error}")
    finally:
        for wallet in list(Wallet.running):
            say(f"what the wallet said: {wallet.output()!r}, and its log: {wallet.log()[-1500:]!r}")
            wallet.end()


class Checks:
    def __init__(self, args):
        self.args = args
        self.wallets: list[Wallet] = []

    def wallet(self, name: str, programs: Path | None = None) -> Wallet:
        self.wallets.append(Wallet(WORK / name, programs or self.args.ombre_bin))
        return self.wallets[-1]

    # ------------------------------------------------------------------------------------ options
    def options(self) -> None:
        def run(*options: str, **more) -> tuple[int, str]:
            env = {name: value for name, value in os.environ.items() if name not in ("DISPLAY", "WAYLAND_DISPLAY")} | more
            if sys.platform == "linux":
                env["HOME"] = str(WORK.resolve())
            command = [PROGRAM.resolve(), *options]
            done = subprocess.run(command, env=env, stdin=subprocess.DEVNULL, capture_output=True, encoding="utf-8", timeout=60)
            return done.returncode, done.stdout + done.stderr

        here = ("--folder", str((WORK / "options").resolve()))
        said, wrong, unknown = run("--version"), run("--network", "moon"), run(*here, "--browser", "netscape")
        check(
            said == (0, f"Ombre wallet {VERSION}\n") and wrong[0] == 2 and "--network NAME" in wrong[1] and unknown == (1, "There is no browser netscape.\n"),
            f"the wallet says that it is version {VERSION}, and what it does not know",
            f"{said} {wrong} {unknown}",
        )
        if sys.platform == "linux":
            silent = WORK / "silent"
            silent.write_text("#!/bin/sh\necho 'Failed to connect to the bus' >&2\nexit 1\n")
            silent.chmod(0o700)
            without, with_one = run(*here, "--browser", str(silent.resolve())), run(*here, "--browser", str(silent.resolve()), DISPLAY=":99")
            why = "did not show the wallet: exit status 1; it said last: Failed to connect to the bus.\n"
            hint = "There is no desktop session here in which a window could open: DISPLAY and WAYLAND_DISPLAY are not set.\n"
            check(
                without[0] == with_one[0] == 1 and without[1].endswith(why + hint) and with_one[1].endswith(why),
                "where there is no desktop session, it says so when no window opens",
                f"{without} {with_one}",
            )

    # ------------------------------------------------------------------------------------ programs
    def programs(self) -> None:
        wallet = self.wallet("programs")
        page = wallet.start()
        until(lambda: [p["phase"] for p in page.state["programs"]] == ["stopped", "running", "stopped"], "program that runs by itself")
        told = subprocess.run([wallet.programs / f"ombred{c.EXE}", "--version"], stdin=subprocess.DEVNULL, capture_output=True, encoding="utf-8").stdout
        version = re.search(r"\(v(\S+)\)", told)[1]
        shown = {p["name"]: p["version"] for p in page.state["programs"]}
        check(
            shown == dict.fromkeys((*OMBRES, "ombre-wallet-cli"), version) and page.state["network"] == "testnet",
            f"it finds Ombre's three programs, version {version}",
            str(page.state),
        )
        begun = time.monotonic()
        node, rpc = wallet.run_programs(page)
        took, info, first = time.monotonic() - begun, node("get_info"), block_0(node)
        check(
            first == BLOCK_0 and info["testnet"] and info["offline"] and info["height"] == 1,
            f"ombre-wallet-rpc runs by itself, and ombred when it is switched on ({took:.1f} s), offline; block 0 is that of Ombre's testnet",
            f"{first} {info}",
        )
        guard, ombres = wallet.guard(), {name: wallet.ombre(name) for name in OMBRES}
        family = [p.parent == guard.pid for p in ombres.values()]
        found = sorted((s.here.rpartition(":")[0], s.kind, s.pid) for s in wallet.kin[-1].look_at_sockets() if s.listens or s.kind == "udp")
        wanted = sorted(("127.0.0.1", "tcp", pid) for pid in (wallet.process.pid, wallet.process.pid, *(p.pid for p in ombres.values())))
        check(
            family == [True, True] and found == wanted,
            "the wallet's second process runs them; they listen on one port of 127.0.0.1 each, the wallet on two, and nobody else listens",
            f"{family} {found} {wanted}",
        )
        refusals = []
        for port in (node.port, rpc.port):
            for login in ("ombre:wrong", ":"):
                try:
                    Rpc(port, login)("get_version")
                    refusals.append(200)
                except RuntimeError as error:
                    refusals.append(int(str(error)[-3:]))
        no_key, elsewhere, nobody = {"Sec-Fetch-Site": "same-origin"}, page.own | {"Sec-Fetch-Site": "same-site"}, {"Cookie": page.key}
        asked = [page.ask("GET", "/", headers)[0] for headers in (no_key, elsewhere, nobody, page.own)]
        form = {"Origin": "null", "Content-Type": "application/x-www-form-urlencoded"}
        used = page.ask("POST", "/enter", form, f"code={page.code}")[0]
        check(
            refusals == [401] * 4 and asked == [403, 403, 403, 200] and used == 403,
            "nobody reaches the programs without their login, or the wallet without the page's key; the start page's code is good once",
            f"{refusals} {asked} {used}",
        )
        if not c.WINDOWS:
            private = {wallet.folder: 0o700, wallet.profile: 0o700, wallet.folder / "run/wallet.json": 0o600, wallet.folder / "logs/wallet.log": 0o600}
            modes = {path: path.stat().st_mode & 0o777 for path in private}
            check(modes == private, "only this account can look into the wallet's files", str(modes))
        login, wallet_pid = node.password, wallet.ombre("ombre-wallet-rpc").pid
        page.press("own", on=False)
        page.wait_for("stopped", "running")
        stopped = [p.pid for p in wallet.ombres().values()]
        node, rpc = wallet.run_programs(page)
        check(
            stopped == [wallet_pid] == [wallet.ombre("ombre-wallet-rpc").pid] and block_0(node) == BLOCK_0 and node.password != login,
            "the node can be stopped and started again, with a new login, while ombre-wallet-rpc goes on",
            f"{stopped} {wallet_pid}",
        )
        for name, others in (("ombred", ("stopped", "running")), ("ombre-wallet-rpc", ("running", "stopped"))):
            c.end(wallet.ombre(name))
            page.wait_for(*others)
            problem = page.state["programs"][OMBRES.index(name)]["problem"]
            page.press("again")
            page.wait_for("running", "running")
            check(
                problem.startswith("It stopped by itself") and not any(p["problem"] for p in page.state["programs"]),
                f"when {name} is killed, the page says so, the other one goes on, and it can be started again",
                problem,
            )
        page.press("own", on=False)
        page.press("own", on=True)
        page.press("quit")
        code, took, left = wallet.ended()
        check(
            code == 0 and not left and page.over == "closed" and not wallet.profile.exists(),
            f"Quit ends all, even while the node stops or starts ({took:.1f} s), and the browser's folder is removed",
            f"{code} {left} {page.over}",
        )
        if c.WINDOWS:
            self.without_manifests()

    def without_manifests(self) -> None:
        """Ombre's programs without the files that they need beside them on Windows (README.md)."""
        bare, names = WORK / "without manifests", (*OMBRES, "ombre-wallet-cli")
        bare.mkdir()
        for name in names:
            shutil.copyfile(self.args.ombre_bin / f"{name}.exe", bare / f"{name}.exe")
        wallet = self.wallet("without", bare)
        page = wallet.start()
        until(lambda: all(p["phase"] for p in page.state["programs"]), "answer about each program")
        told = [(p["phase"], p["problem"]) for p in page.state["programs"]]
        page.press("quit")
        wallet.ended()
        why = "it cannot work in a folder that has a letter like 'ä' in its name"
        check(
            told == [("missing", f"Without {name}.exe.manifest {why}: {wallet.folder}.") for name in names],
            "where Ombre's programs have no manifests, the page says that they cannot work in a folder with an ä in its name",
            str(told),
        )

    # ------------------------------------------------------------------------------------ endings
    def endings(self) -> None:
        wallet = self.wallet("endings")
        killed = 1 if c.WINDOWS else -signal.SIGKILL

        def kill(*whom: str):
            def do(page: Page) -> None:
                browser = wallet.started()["pid"]
                others = {"guard": wallet.guard(), "browser": next(p for p in wallet.processes() if p.pid == browser)}
                for name in whom:
                    wallet.process.kill() if name == "wallet" else c.end(others[name])
                if "browser" in whom:
                    page.close()  # its connections end with it

            return do

        def leave(page: Page) -> None:
            (wallet.stage / "go").touch()
            page.close()

        def ask(name: str):
            return lambda _: wallet.process.send_signal(getattr(signal, name))

        ways = [
            ("Quit in the page", lambda page: page.press("quit"), 0),
            ("the browser ends", leave, 0),
            ("the window is closed, and the browser runs on", Page.close, 0),
            ("the browser is killed", kill("browser"), 0),
        ]
        if not c.WINDOWS:  # there nobody can send such signals to a program without a window
            ways.append(("Ctrl+C in the terminal", ask("SIGINT"), 0))
            ways.append(("the terminal is closed", ask("SIGHUP"), 0))
            ways.append(("the system asks the wallet to end", ask("SIGTERM"), 0))
        ways += [
            ("the wallet is killed", kill("wallet"), killed),
            ("its second process is killed", kill("guard"), 1),
            ("the wallet and the browser are killed", kill("wallet", "browser"), killed),
        ]
        if not c.MAC:  # there Ombre's programs go on then, until the wallet is started again: see again()
            ways.append(("both processes are killed at once", kill("guard", "wallet"), killed))
        mark = address = None
        for name, how, wanted in ways:
            # Nobody is left to end a browser's helpers when both processes are killed, but for Windows. Elsewhere they have
            # to end by themselves, and those of real browsers do.
            page = wallet.start(helper="good" if name.startswith("both") and not c.WINDOWS else "")
            node, rpc = wallet.run_programs(page)
            if mark is None:
                rpc("create_wallet", filename=FILE, password=FILE, language="English")
                address, found = rpc("get_address")["address"], None
            else:  # as the ending before has left it
                rpc("open_wallet", filename=FILE, password=FILE)
                found = rpc("get_attribute", key="ending")["value"]
            whole = found == mark and rpc("get_address")["address"] == address and block_0(node) == BLOCK_0
            rpc("set_attribute", key="ending", value=name)  # stored only when the wallet program stops as it should
            how(page)
            code, took, left = wallet.ended()
            last = [(wallet.log(program).rstrip().splitlines() or [""])[-1] for program in OMBRES]
            stored = [last[0].endswith("Cryptonote protocol stopped successfully"), last[1].endswith("Successfully saved")]
            tidy = wanted == killed or not wallet.profile.exists() and not list((wallet.folder / "run").iterdir())
            if wanted == 0:  # the wallet has stopped them itself, the node last
                order = [wallet.log().rindex(line) for line in ("ombre-wallet-rpc has stopped", "ombred is asked to stop", "ombred has stopped")]
                tidy = tidy and order == sorted(order)
            if c.WINDOWS and name.startswith("both"):  # nobody is left who could ask the programs: Windows ends them
                good, what = not any(stored), "Windows ends the programs at once"
            else:
                good, what, mark = all(stored), "the open wallet is stored, the node closes its database", name
            check(
                whole and good and code == wanted and not left and tidy,
                f"{name}: {what}, and nothing goes on running ({took:.1f} s)",
                f"before: {found!r}, {whole}; code {code}; left {left}; {last}; {tidy}",
            )
        page = wallet.start()
        node, rpc = wallet.run_programs(page)
        rpc("open_wallet", filename=FILE, password=FILE)
        value, same = rpc("get_attribute", key="ending")["value"], rpc("get_address")["address"] == address
        page.press("quit")
        wallet.ended()
        check(value == mark and same, "after all of these the wallet file is whole, and so is the chain", value)

    # ------------------------------------------------------------------------------------ again
    def again(self) -> None:
        wallet = self.wallet("again")
        first = wallet.start()
        code, said = wallet.again()
        second = wallet.page(2)
        until(lambda: first.over, "end of the first window")
        status = first.ask("GET", "/", first.own)[0]
        check(
            (code, said) == (0, "The wallet is running already. It has opened another window.\n") and first.over == "moved" and status == 403,
            "a wallet that is started a second time asks the one that runs for a window, which has the wallet from then on",
            f"{code} {said} {first.over} {status}",
        )
        _, rpc = wallet.run_programs(second)
        rpc("create_wallet", filename=FILE, password=FILE, language="English")
        for name, both in (("one was", False), ("both processes of one were", True)):
            rpc("set_attribute", key="ending", value=name)
            before = {p.key: p for p in wallet.processes()}
            if both:
                c.end(wallet.guard())
            wallet.process.kill()
            wallet.process.wait()
            wallet.kin[-1].stop()
            page = wallet.start(helper="good")  # as in endings()
            still, waited = [p for p in wallet.processes() if p.key in before], "still being closed" in wallet.output()
            _, rpc = wallet.run_programs(page)
            rpc("open_wallet", filename=FILE, password=FILE)
            stored = rpc("get_attribute", key="ending")["value"] == name
            if both and c.WINDOWS:  # it has ended the programs
                good, what = not stored, "none of the programs runs any more"
            else:  # on a slow computer they have stopped before the new one looks
                good, what = stored, f"it begins when the programs have stopped{', which it waited for,' if waited else ''} and the open wallet is stored"
            check(good and not still, f"a wallet that is started right after {name} killed: {what}", f"{still} {stored}")
            if both and c.MAC:  # only the browser is left there, until somebody closes its window
                for p in before.values():
                    c.end(p)
        page.press("quit")
        code, took, left = wallet.ended()
        check(code == 0 and not left, f"after that it ends as ever ({took:.1f} s)", f"{code} {left}")

    # ------------------------------------------------------------------------------------ browsers
    def browsers(self) -> None:
        if sys.platform == "linux" and not (os.environ.get("DISPLAY") or os.environ.get("WAYLAND_DISPLAY")):
            skip("the installed browsers", "there is no desktop session here; tests/commit-1.1-check.py looks at them without one")
            return
        PICTURES.mkdir(parents=True, exist_ok=True)
        for name in ("chrome", "chromium", "firefox", "opera") if sys.platform == "linux" else ("chrome", "firefox", "opera"):
            with section(f"browsers: {name}"):
                self.browser(name)

    def browser(self, name: str) -> None:
        wallet = self.wallet(f"browser-{name}")
        wallet.start(name)
        until(lambda: wallet.process.poll() is not None or opened(wallet), "page of the wallet", 120)
        if "There is no browser" in wallet.output():
            wallet.ended()
            check(False, f"{name} is installed") if name in self.args.expect else skip(name, "it is not installed")
            return
        wallet.secrets.add(wallet.knock())
        version = re.findall(r"(?:Chrome|Firefox|OPR)/[\d.]+", wallet.log())[-1]
        titles = until(lambda: windows(wallet), "window", 60) if c.WINDOWS else []  # elsewhere the pictures have to do
        time.sleep(3)  # until it is drawn
        seen = ", see build/pictures" if c.picture(PICTURES / f"{sys.platform}-{name}.png") else ""
        check(True, f"{version} opens the wallet's page in a window{''.join(f' called {title!r}' for title in titles)}{seen}")
        code, said = wallet.again()
        until(lambda: opened(wallet, 2), "second window", 60)
        time.sleep(12)  # some things a browser tries only a few seconds after it has started
        if c.WINDOWS:
            c.close_windows({p.pid for p in wallet.processes()})
        else:
            os.kill(self.main_process(wallet).pid, signal.SIGTERM)
        ended = wallet.ended()
        check(
            code == 0 and ended[0] == 0 and not ended[2] and not wallet.profile.exists(),
            f"{version}: a second window opens when the wallet is started again; when both are closed, the wallet ends ({ended[1]:.1f} s)",
            f"{code} {said} {ended}",
        )
        ways = {"killed": wallet.process.__class__.kill} | ({} if c.WINDOWS else {"asked to end": wallet.process.__class__.terminate})
        for way, how in ways.items():
            wallet.start(name)
            until(lambda: opened(wallet), "page of the wallet", 120)
            wallet.secrets.add(wallet.knock())
            how(wallet.process)
            _, took, left = wallet.ended()
            check(not left, f"{version}: it ends when the wallet is {way} ({took:.1f} s)", str(left))

    @staticmethod
    def main_process(wallet: Wallet) -> c.Process:
        """The browser's first process: the guard has started it, as it has Ombre's programs."""
        guard, others = wallet.guard(), {p.pid for p in wallet.ombres().values()}
        return next(p for p in wallet.processes() if p.parent == guard.pid and p.pid not in others)

    # ------------------------------------------------------------------------------------ all that was seen
    def seen(self) -> None:
        if not self.wallets:
            return  # none of the parts that ran has started one
        kin, secrets = [one for wallet in self.wallets for one in wallet.kin], set().union(*(wallet.secrets for wallet in self.wallets))
        known = all(wallet.secrets or "There is no browser" in wallet.output() for wallet in self.wallets)
        commands = {p.command for one in kin for p in one.known.values()}
        told = {command[:200] for command in commands if any(secret in command for secret in secrets)}
        looks, lists = sum(one.looks for one in kin), sum(one.lists for one in kin)
        check(
            known and looks > 5 * len(kin) and not told,
            f"none of {len(secrets)} logins, keys and codes was in any command line ({len(commands)} command lines in {looks} looks)",
            f"{known} {looks} {told}",
        )
        logs = [file for wallet in self.wallets for file in [*wallet.folder.glob("logs/*"), *wallet.work.glob("*/output.txt")]]
        found = {str(file) for file in logs if any(secret in file.read_text(errors="replace") for secret in secrets)}
        check(len(logs) >= len(kin) and not found, f"nor in any of {len(logs)} logs", str(found))
        strange = set().union(*(one.strange for one in kin))
        check(not strange, f"in {lists} looks no program, the browsers included, had a connection to another computer open", str(strange))
        self.notices()

    @staticmethod
    def notices() -> None:
        """The last checks say that something was not seen. This one says that it would have been."""
        code = "import socket, sys; s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM); s.bind(('0.0.0.0', 0)); print(flush=True); sys.stdin.read()"
        helper = subprocess.Popen([sys.executable, "-c", code, "a-secret-word"], stdin=subprocess.PIPE, stdout=subprocess.PIPE)
        helper.stdout.readline()
        kin = anywhere.Kin(helper.pid, "a mark that nobody has")
        kin.look_at_sockets()
        helper.communicate()
        commands = [p.command for p in kin.known.values()]
        check(
            any("a-secret-word" in command for command in commands) and any(" 0.0.0.0:" in text for text in kin.strange),
            "(the check itself does notice a secret in a command line, and an open socket)",
            f"{commands} {kin.strange}",
        )


def block_0(node: Rpc) -> str:
    return node("get_block_header_by_height", height=0)["block_header"]["hash"]


def opened(wallet: Wallet, count: int = 1) -> bool:
    """Whether so many windows have shown the page in this run: each has brought the code, and the page has connected."""
    return wallet.log()[wallet.log_before :].count("a window has the wallet") == count and not (wallet.profile / "start.html").exists()


def windows(wallet: Wallet) -> list[str]:
    """The titles of the browser's windows, on Windows."""
    return [title for title in c.windows({p.pid for p in wallet.processes()}).values() if "Ombre wallet" in title]


PARTS = ("options", "programs", "endings", "again", "browsers")


def main() -> int:
    p = argparse.ArgumentParser(description="Commit 1.2 check: the wallet as a whole on Linux, macOS and Windows, with Ombre's programs.")
    p.add_argument("--ombre-bin", required=True, type=Path, help="the folder with Ombre's programs")
    p.add_argument("--expect", nargs="*", default=[], help="browsers that must be there: chrome, chromium, firefox, opera")
    p.add_argument("--only", nargs="+", choices=PARTS, help="only these parts")
    p.add_argument("--keep", action="store_true", help=f"keep {WORK} after a run that passed")
    args = p.parse_args()
    args.ombre_bin = args.ombre_bin.expanduser().resolve()
    if not Path("internal/bridge/bridge.go").is_file():
        sys.exit("Run this from the desktop wallet's source folder.")
    if not PROGRAM.is_file():
        sys.exit(f"{PROGRAM} is not there: run build.py first.")
    if not (args.ombre_bin / f"ombre-wallet-cli{c.EXE}").is_file():
        sys.exit(f"Ombre's programs are not in {args.ombre_bin}.")
    shutil.rmtree(WORK, ignore_errors=True)
    WORK.mkdir(parents=True)
    anywhere.make_stand_in()
    checks = Checks(args)
    for part in args.only or PARTS:
        with section(part):
            getattr(checks, part)()
    with section("all that was seen"):
        checks.seen()
    return finish(WORK, args.keep)


if __name__ == "__main__":
    sys.exit(main())
