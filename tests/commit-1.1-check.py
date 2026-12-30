#!/usr/bin/env python3.15
# /// script
# requires-python = ">=3.15"
# dependencies = []
# ///
# Commit 1.1 check: the wallet as a whole, with the real browsers and Ombre's real programs, on a private testnet.
# Standard library only; needs Python 3.15 or newer, on Linux.
#
# It runs in a network of its own (tests/offline.py): nothing in it can reach another computer, and it notes every try.
#
# It uses build/ombre-wallet-gui (build.py) and the chain in build/testnet-chain (tests/ombre_testnet.py), and looks at
#   options      what the wallet says at a terminal, and when it refuses to start
#   page         the page: what it shows, what it may load, and what stays of it on the disk
#   programs     Ombre's programs: how they are started, who can reach them, stopping and starting them again
#   strangers    who else asks the wallet for something: other programs, other web pages, another account
#   again        starting the wallet a second time
#   trouble      programs that are missing, are another coin's, do not start, or are killed
#   endings      every way in which the wallet can end, with an open wallet: what is open is stored, the node closes its
#                database, and nothing goes on running
#   waiting      a wallet that is started while the programs of the one before are still stopping
#   browsers     the other browsers that are installed
# and then at all that it has seen: no secret in any command line or log, and not one packet for another computer.
#
# Run from the desktop wallet's source folder, by itself or through tests/run-tests.py:
#   python3.15 tests/commit-1.1-check.py --ombre <Ombre source folder>
# Everything it writes is in build/check-1.1, which is removed when all is well.
import sys

if sys.version_info < (3, 15):
    sys.exit(f"This script needs Python 3.15 or newer; this is Python {sys.version.split()[0]}.")

import argparse, http.client, http.server, json, os, re, shutil, signal, socket, subprocess, threading, time
from pathlib import Path

import desktop as d
import offline
import ombre_testnet as tn
from desktop import App, check, say, section, skip, until

WORK = Path("build/check-1.1")
VERSION = re.search(r'const version = "(.+)"', Path("main.go").read_text())[1]
SAVINGS = "savings"  # the name of a wallet file, and its password


class Checks:
    def __init__(self, args, net: offline.Net | None):
        self.args, self.programs, self.net = args, args.ombre_bin, net
        self.sent: dict[str, set[str]] = {}  # packets for other computers, by the part that they were sent in
        self.record = json.loads((Path(args.chain) / "chain.json").read_text())
        self.apps: list[App] = []

    def app(self, name: str, programs: Path | None = None, browser: str = "", chain: bool = False, **more) -> App:
        """A wallet with a home folder of its own, and with a copy of the test chain if it is to have one."""
        app = App(WORK / name, programs or self.programs, browser or self.args.browser, self.args.show, **more)
        if chain:
            app.folder.mkdir(parents=True, mode=0o700)
            app.folder.chmod(0o700)
            tn.copy_chain(Path(self.args.chain), app.folder / "node")
            (app.folder / "node").chmod(0o700)
        self.apps.append(app)
        return app

    def make_savings(self, wallet: d.Rpc) -> int:
        """Makes a wallet file with the keys of one of the chain's test wallets, and returns what that one has."""
        one = self.record["wallets"][0]
        keys = {"address": one["address"], "spendkey": one["spend_secret"], "viewkey": one["view_secret"]}
        wallet("generate_from_keys", filename=SAVINGS, password=SAVINGS, restore_height=0, **keys)
        return one["total"]

    # ------------------------------------------------------------------------------------ options
    def options(self) -> None:
        app = self.app("options")

        def run(*options: str, **more) -> tuple[int, str, str]:
            done = subprocess.run([d.WALLET.resolve(), *options], env=app.environment() | more, capture_output=True, text=True, timeout=60)
            return done.returncode, done.stdout, done.stderr

        said, helped = run("--version"), run("--help")
        check(
            said == (0, f"Ombre wallet {VERSION}\n", "") and helped[0] == 0 and "--offline" in helped[1],
            f"the wallet says that it is version {VERSION}, and which options it has",
            f"{said} {helped}",
        )
        wrong = {options: run(*options) for options in (("--network", "moon"), ("--nothing",), ("wallet",), ("--folder",))}
        check(
            all(code == 2 and not out and "--network NAME" in told for code, out, told in wrong.values()),
            "it refuses options that it does not know",
            str(wrong),
        )
        nobody = str((WORK / "nobody").resolve())
        none, unknown = run("--programs", str(self.programs), PATH=nobody), run("--browser", "netscape")
        check(
            none[0] == 1 and "install Google Chrome, Chromium, Firefox or Opera" in none[1] and unknown[:2] == (1, "There is no browser netscape.\n"),
            "without a browser it says what is missing, and ends",
            f"{none} {unknown}",
        )
        silent = WORK / "silent"
        silent.write_text("#!/bin/sh\necho 'cannot open display'\nexit 7\n")
        silent.chmod(0o700)
        broken = run("--browser", str(silent.resolve()))
        check(
            broken[0] == 1 and "did not show the wallet: exit status 7; it said last: cannot open display.\n" in broken[1],
            "a browser that does not start is a reason to end, and the wallet says what it said",
            str(broken),
        )
        shared = WORK / "shared"
        shared.mkdir(mode=0o755)
        shared.chmod(0o755)
        refused = run("--folder", str(shared.resolve()))
        check(
            refused[0] == 1 and "ther accounts can look into the folder" in refused[1] and shared.stat().st_mode & 0o777 == 0o755,
            "it does not use a folder that other accounts can look into, and does not change it",
            f"{refused} {shared.stat().st_mode:o}",
        )
        check(not app.processes(), "none of these leaves a process behind", str(app.processes()))
        data = d.WALLET.read_bytes()
        table, size, count = int.from_bytes(data[32:40], "little"), int.from_bytes(data[54:56], "little"), int.from_bytes(data[56:58], "little")
        kinds = {int.from_bytes(data[at : at + 4], "little") for at in range(table, table + size * count, size)}
        check(
            data[:5] == b"\x7fELF\x02" and not kinds & {2, 3},  # PT_DYNAMIC, PT_INTERP
            "its file needs no libraries of the system",
            f"parts {sorted(kinds)}",
        )

    # ------------------------------------------------------------------------------------ page
    @staticmethod
    def linger(begun: float) -> None:
        """Browsers try some things by themselves only a few seconds after they have started. What they send then is noted."""
        time.sleep(max(0.0, begun + 12 - time.monotonic()))

    def page(self) -> None:
        app = self.app("page")
        begun = time.monotonic()
        window = app.start()
        app.wait_phases(window, "Not running", "Running")
        window.click("Ombre's programs")
        text = window.text()
        version = subprocess.run([self.programs / "ombred", "--version"], capture_output=True, text=True).stdout
        version = re.search(r"\(v(\S+)\)", version)[1]
        check(
            window.run("document.title") == "Ombre wallet"
            and app.phases(window) == ["Not running", "Running", "Found"]
            and text.count(f"Version {version}") == 3
            and f"Version {VERSION}." in text
            and "This is Ombre's testnet" in text
            and window.can_press("Start it")
            and not window.can_press("Stop it"),
            "the wallet opens a window, which shows Ombre's three programs with their versions, and that this is the testnet",
            text,
        )
        window.reload()
        app.wait_phases(window, "Not running", "Running")
        address = f"http://{app.address}/"
        elsewhere = [url for url in window.requests if not url.startswith((address, "file:///"))]
        fonts = window.run("document.fonts.ready.then(all => [...all].map(f => f.family + f.weight + f.status))")
        check(
            not elsewhere and not window.console and len(window.requests) > 20 and sorted(f[-6:] for f in fonts) == ["loaded"] * 3,
            "the page can be loaded again; all of it, fonts too, comes from the wallet itself, and nothing in it goes wrong",
            f"{elsewhere} {window.console} {len(window.requests)} {fonts}",
        )
        window.click("Licences")
        window.wait_text("SIL OPEN FONT LICENSE")
        licences = window.text()
        window.click("Back")
        window.wait_text("Ombre's programs")
        check(
            "3-Clause BSD License\n\nCopyright (c) 2026, The Ombre Project" in licences and "The Go Authors" in licences and app.phases(window)[0] == "Not running",
            "it shows the licences of what it is made of, and comes back",
            licences[:300],
        )
        self.reaches_nobody(app, window)

        secret = {app.browser.code(), app.browser.cookies()[0]["value"], str(self.programs)}
        app.secrets.add(app.browser.cookies()[0]["value"])
        found = kept(app.profile, secret)
        check(
            app.browser.is_private() and not found and not (app.profile / "start.html").exists() and len(app.browser.cookies()) == 1,
            "the window is a private one: neither its key nor what it shows is in the browser's files on the disk",
            f"{app.browser.is_private()} {found}",
        )
        cookie = app.browser.cookies()[0]
        check(
            cookie["httpOnly"] and cookie["sameSite"] == "Strict" and cookie["session"] and len(cookie["value"]) == 32,
            "the page's scripts cannot read the window's key",
            str({name: cookie[name] for name in cookie if name != "value"}),
        )
        modes = {str(p.relative_to(app.folder)): p.stat().st_mode & 0o777 for p in [app.folder, *app.folder.rglob("*")]}
        modes |= {str(p): p.stat().st_mode & 0o777 for p in (app.folder.parent, app.profile, app.profile.parent)}
        check(
            all(mode == 0o700 for name, mode in modes.items() if (app.folder / name).is_dir())
            and modes["run/wallet.json"] == modes["logs/wallet.log"] == modes["lock"] == 0o600,
            "only this account can look into the wallet's folders and files",
            str({name: oct(mode) for name, mode in modes.items()}),
        )
        self.linger(begun)
        browser = next(p for p in app.processes() if p.pid == app.browser.options()[0])
        os.kill(browser.pid, signal.SIGSEGV)  # as when it crashes
        code, took, left = app.ended()
        dumps = [str(p) for p in app.home.rglob("*") if p.suffix in (".dmp", ".extra", ".core") or p.name.startswith("core")]
        check(
            code == 0 and not left and not dumps and not list((app.home / ".cache/ombre-wallet-gui").iterdir()),
            "a browser that crashes leaves none of its memory on the disk, and its folder is removed",
            f"{code} {left} {dumps}",
        )
        found = kept(app.home, secret - {str(self.programs)})
        rest = sorted({str(p.relative_to(app.home)).split("/")[0] for p in app.home.rglob("*") if p.is_file()})
        say(f"folders with files in the home folder afterwards: {', '.join(rest)}")
        check(not found, "nothing in the home folder has the window's key afterwards", str(found))

    def reaches_nobody(self, app: App, window) -> None:
        """What a script in the page could do, if there were one that is not the wallet's."""
        with Listener() as other:
            tries = {
                "fetch": f"fetch('{other.url}f', {{mode: 'no-cors'}})",
                "picture": f"new Promise((ok, no) => {{ const i = new Image(); i.onload = ok; i.onerror = no; i.src = '{other.url}i'; }})",
                "socket": f"new Promise((ok, no) => {{ const s = new WebSocket('{other.url}s'.replace('http', 'ws')); s.onopen = ok; s.onerror = no; }})",
                "script": f"new Promise((ok, no) => {{ const s = document.createElement('script'); s.onload = ok; s.onerror = no; s.setAttribute('src', '{other.url}j'); document.head.append(s); }})",
                "written script": "new Promise((ok, no) => { const s = document.createElement('script'); s.append('window.__ran = 1'); document.head.append(s); setTimeout(() => window.__ran ? ok() : no(), 200); })",
                "eval": "new Promise((ok) => ok((0, eval)('1')))",
                "markup": "new Promise((ok) => { document.createElement('p').innerHTML = '<b>x</b>'; ok(); })",
                "frame": f"new Promise((ok, no) => {{ const f = document.createElement('iframe'); f.src = '{other.url}r'; document.body.append(f); setTimeout(() => {{ f.remove(); no(); }}, 300); }})",
                "form": f"new Promise((ok, no) => {{ const f = document.createElement('form'); f.action = '{other.url}o'; f.method = 'post'; document.body.append(f); f.submit(); setTimeout(no, 300); }})",
                "message": f"new Promise((ok, no) => {{ navigator.sendBeacon('{other.url}b', 'x'); setTimeout(no, 200); }})",
            }
            if self.net:  # the page's rules do not cover these: the browser's settings do. They are tried only where nothing can get out
                tries["new window"] = f"new Promise((ok, no) => {{ window.open('{other.url}w'); window.open('http://ombre.example/'); setTimeout(no, 700); }})"
                tries["early lookup"] = (
                    f"new Promise((ok, no) => {{ for (const [rel, href] of [['dns-prefetch', '//early.ombre.example'], ['preconnect', '{other.url}']]) document.head.append(Object.assign(document.createElement('link'), {{ rel, href }})); setTimeout(no, 500); }})"
                )
                tries["call"] = (
                    "(async () => { const c = new RTCPeerConnection({ iceServers: [{ urls: 'stun:192.0.2.1:3478' }] }); c.createDataChannel('x'); await c.setLocalDescription(); await new Promise((next) => setTimeout(next, 700)); if (!/candidate/.test(c.localDescription.sdp)) throw 0; })()"
                )
            went = [name for name, code in tries.items() if window.run(f"(async () => {{ try {{ await {code}; return true; }} catch {{ return false; }} }})()")]
            time.sleep(0.3)
            seen = list(other.seen)
            with socket.create_connection(other.address, timeout=5) as c:  # it does listen
                c.sendall(b"GET /here HTTP/1.1\r\nHost: x\r\n\r\n")
                c.recv(100)
            packets = self.net.packets if self.net else []
            check(
                not went and not seen and other.seen == ["GET /here"] and not packets,
                f"even a script in the page could send nothing to anybody but the wallet, in {len(tries)} ways, on this computer or elsewhere",
                f"worked: {went}, arrived: {other.seen}, packets: {packets}",
            )

    # ------------------------------------------------------------------------------------ programs
    def program_checks(self) -> None:
        app = self.app("programs", chain=True)
        window = app.start()
        begun = time.monotonic()
        node, wallet = app.run_programs(window)
        took = time.monotonic() - begun
        info = node("get_info")
        check(
            info["height"] == self.record["height"] and info["top_block_hash"] == self.record["last_hash"] and info["testnet"] and info["offline"],
            f"ombre-wallet-rpc runs by itself, and ombred when it is switched on ({took:.1f} s), with the chain that is in the wallet's folder",
            f"{info}",
        )
        guard, ombres = app.guard(), app.ombres()
        family = {name: p.parent == guard.pid and p.session == guard.pid for name, p in ombres.items()}
        check(
            guard.parent == app.process.pid and guard.session == guard.pid and family == dict.fromkeys(d.OMBRES, True),
            "the wallet's second process runs them, apart from the terminal",
            f"{guard} {family}",
        )
        numbers = {number: p.name for p in app.processes() for number in p.sockets()}
        open_ones = [s for s in d.sockets() if s.number in numbers and (s.listens or s.kind.startswith("udp"))]
        by_name = sorted(numbers[s.number] for s in open_ones)
        check(
            all(s.here.startswith("127.0.0.1:") and s.kind == "tcp" for s in open_ones) and by_name == ["ombre-wallet-gui"] * 2 + ["ombre-wallet-rpc", "ombred"],
            "the two programs listen on one port of 127.0.0.1 each, the wallet on two, for its page and for the wallet program, and nobody else listens at all",
            f"{by_name} {open_ones}",
        )
        refusals = {}
        for name in d.OMBRES:
            port = app.rpc(name).port
            refusals[name] = [
                ask(f"127.0.0.1:{port}", "POST", "/json_rpc", {"Content-Type": "application/json"}, '{"jsonrpc":"2.0","id":"0","method":"get_version"}')[0]
            ]
            for login in ("ombre:wrong", "wrong:" + app.rpc(name).password):
                try:
                    d.Rpc(port, login)("get_version")
                    refusals[name].append(200)
                except RuntimeError as error:
                    refusals[name].append(int(str(error)[-3:]))
        check(
            refusals == dict.fromkeys(d.OMBRES, [401, 401, 401]) and wallet("get_version")["version"] > 0,
            "both answer only to the login that the wallet has made up for them",
            str(refusals),
        )
        coins = self.make_savings(wallet)
        wallet("refresh")
        balance, height = wallet("get_balance")["balance"], wallet("get_height")["height"]
        check(
            balance == coins and height == self.record["height"] and not (app.folder / "run/wallet-rpc.conf").exists(),
            "ombre-wallet-rpc reaches the node through the wallet, with a login from a file that is gone by now, and finds a wallet's coins",
            f"{balance} {height} {list((app.folder / 'run').iterdir())}",
        )
        login, wallet_pid = node.password, app.ombres()["ombre-wallet-rpc"].pid
        window.click("Stop it")
        app.wait_phases(window, "Not running", "Running")
        stopped = [p.pid for p in app.ombres().values()]
        node, wallet = app.run_programs(window)
        check(
            stopped == [wallet_pid] == [app.ombres()["ombre-wallet-rpc"].pid]
            and node("get_info")["top_block_hash"] == self.record["last_hash"]
            and node.password != login
            and wallet("refresh") is not None,
            "the node can be stopped and started again, with a new login, while ombre-wallet-rpc goes on and finds it again",
            f"{stopped} {wallet_pid}",
        )
        window.click("Stop it")
        window.click("Start it", 60)  # it waits until it can be pressed
        app.wait_phases(window, "Running", "Running")
        window.click("Quit")
        code, took, left = app.ended()
        log = app.log()
        order = [log.rindex(line) for line in ("ombre-wallet-rpc has stopped", "ombred is asked to stop", "ombred has stopped")]
        check(code == 0 and not left and order == sorted(order), f"Quit ends the wallet, the programs, the node last, and the browser ({took:.1f} s)", f"{code} {left} {order}")

        online = self.app("online")
        window = online.start("--offline=false")
        node, _ = online.run_programs(window)
        window.wait_text("It has found no other node so far.")
        numbers = {number: p.name for p in online.processes() for number in p.sockets()}
        listeners = sorted(numbers[s.number] for s in d.sockets() if s.number in numbers and s.listens)
        info = node("get_info")
        check(
            not info["offline"] and not info["synchronized"] and listeners == ["ombre-wallet-gui"] * 2 + ["ombre-wallet-rpc", "ombred"],
            "without --offline the node looks for others, and does not listen for them",
            f"{info} {listeners}",
        )
        window.click("Quit")
        online.ended()

    # ------------------------------------------------------------------------------------ strangers
    def strangers(self) -> None:
        with Listener() as other:
            self.stranger_checks(other)

    def stranger_checks(self, other: Listener) -> None:
        app = self.app("strangers")
        window = app.start(reach=f"127.0.0.1:{other.address[1]}")
        app.wait_phases(window, "Not running", "Running")
        key = "ombre=" + app.browser.cookies()[0]["value"]
        app.secrets.add(key[6:])
        at = app.address
        page = {"Cookie": key, "Sec-Fetch-Site": "same-origin"}  # what the wallet's own page sends
        calls = page | {"Origin": f"http://{at}", "Content-Type": "application/json"}
        form = {"Content-Type": "application/x-www-form-urlencoded"}
        code = f"code={app.browser.code()}"
        asks = {
            "nothing at all": ("GET", "/", {}, ""),
            "a script": ("GET", "/app.js", {"Sec-Fetch-Site": "same-origin"}, ""),
            "the stream": ("GET", "/events", {"Sec-Fetch-Site": "same-origin"}, ""),
            "a wrong key": ("GET", "/", page | {"Cookie": "ombre=" + "A" * 32}, ""),
            "an empty key": ("GET", "/", page | {"Cookie": "ombre="}, ""),
            "a call without the key": ("POST", "/call/quit", calls | {"Cookie": ""}, "{}"),
            "the key from another site": ("GET", "/events", page | {"Sec-Fetch-Site": "cross-site"}, ""),
            "the key from another port": ("GET", "/", page | {"Sec-Fetch-Site": "same-site"}, ""),
            "the key from no page": ("GET", "/events", {"Cookie": key}, ""),
            "another name for this computer": ("GET", "/", page | {"Host": at.replace("127.0.0.1", "localhost")}, ""),
            "a name that leads here": ("GET", "/", page | {"Host": "ombre.example"}, ""),
            "no port": ("GET", "/", page | {"Host": "127.0.0.1"}, ""),
            "a call from another page": ("POST", "/call/quit", calls | {"Origin": "http://127.0.0.1:1"}, "{}"),
            "a call from a file": ("POST", "/call/quit", calls | {"Origin": "null"}, "{}"),
            "a call that says not where from": ("POST", "/call/quit", {k: v for k, v in calls.items() if k != "Origin"}, "{}"),
            "a call as a form": ("POST", "/call/quit", calls | form, "{}"),
            "a call as text": ("POST", "/call/quit", calls | {"Content-Type": "text/plain"}, "{}"),
            "a call that is no JSON": ("POST", "/call/quit", calls, "quit"),
            "a call as a link": ("PUT", "/call/quit", calls, "{}"),
            "a code that was used": ("POST", "/enter", form | {"Origin": "null"}, code),
            "a wrong code": ("POST", "/enter", form | {"Origin": "null"}, "code=" + "A" * 32),
            "a code from a page": ("POST", "/enter", form | {"Origin": "http://ombre.example"}, code),
            "a second start with a wrong secret": ("POST", "/again", {"X-Ombre-Knock": "A" * 32}, ""),
            "a second start from a page": ("POST", "/again", {"X-Ombre-Knock": app.knock(), "Origin": f"http://{at}"}, ""),
            "a second start from a browser": ("POST", "/again", {"X-Ombre-Knock": app.knock(), "Sec-Fetch-Site": "none"}, ""),
            "a page of others": ("GET", "http://ombre.example/", page, ""),
            "a tunnel": ("CONNECT", "ombre.example:443", page, ""),
        }
        answers = {name: ask(at, *what) for name, what in asks.items()}
        let_in = {name: answer for name, answer in answers.items() if answer != (403, "Only the wallet's own window can open this.\n")}
        still = ask(at, "GET", "/", page)[0], ask(at, "POST", "/call/nothing", calls, "{}")
        check(
            not let_in
            and still[0] == 200
            and still[1][0] == 200
            and "does not know" in still[1][1]
            and app.browser.starts() == 1
            and app.phases(window)[0] == "Not running",
            f"{len(asks)} requests that are not the page's own are refused, and the page goes on",
            f"{let_in} {still} {app.browser.starts()}",
        )

        # A web page in the same browser. The window would not reach it; here it does, by an exception in the browser's options.
        # The browser even sends the window's key along with what that page asks for: ports do not count as another site.
        before = len(app.log())
        other.page = f"""<!doctype html><title>another page</title><iframe src="http://{at}/"></iframe><iframe name="f"></iframe><img src="http://{at}/favicon.svg">
<form method="post" action="http://{at}/call/quit" target="f" enctype="text/plain"><input name='{{"a' value='":1}}'></form><script>
const c = {{ mode: "no-cors", credentials: "include" }}, u = "http://{at}";
Promise.allSettled([fetch(u + "/events", c), fetch(u + "/call/quit", {{ ...c, method: "POST", body: "{{}}" }}), fetch(u + "/call/quit", {{ method: "POST", credentials: "include", headers: {{ "Content-Type": "application/json" }}, body: "{{}}" }})])
  .then((all) => {{ document.forms[0].submit(); return all; }}).then((all) => setTimeout(() => {{ document.title = "done " + all.map((r) => r.status + (r.value?.status ?? "")); }}, 700));
</script>"""
        foreign = app.browser.visit(window, other.url)
        title = until(lambda: (t := foreign.run("document.title")) and t.startswith("done") and t, "end of the other page's tries")
        refused = app.log()[before:].count(": it comes from another page")  # that is what the log says when the key was right
        check(
            "200" not in title and refused >= 5 and app.process.poll() is None and app.phases(window)[0] == "Not running",
            f"another web page in the same browser gets nothing from the wallet and changes nothing ({refused} refusals)",
            f"{title} {app.log()[before:]}",
        )
        self.another_account(app, page)
        window.click("Quit")
        app.ended()

    def another_account(self, app: App, page: dict) -> None:
        name = "another account of this computer is refused before it can say anything, even if it knew the key"
        if not self.net or not self.net.other:
            skip(name, offline.why or "this account has no user ID for another one (that takes the package uidmap)")
            return
        request = f"GET / HTTP/1.1\r\nHost: {app.address}\r\n" + "".join(f"{k}: {v}\r\n" for k, v in page.items()) + "\r\n"
        account, answer = self.net.ask_as_another(int(app.address.split(":")[1]), request.encode())
        with socket.create_connection(("127.0.0.1", int(app.address.split(":")[1])), 10) as c:  # the same, as this account
            c.sendall(request.encode())
            own = c.recv(1000)
        check(
            account != os.getuid() and answer == b"" and own.startswith(b"HTTP/1.1 200") and "refused a connection from another account" in app.log(),
            name,
            f"{account} {answer} {own}",
        )

    # ------------------------------------------------------------------------------------ again
    def again(self) -> None:
        app = self.app("again")
        first = app.start()
        old = "ombre=" + app.browser.cookies()[0]["value"]
        slow = app.browser.folder / "wait"
        slow.touch()  # the browser takes a while to open the second window, and the first one is loaded again meanwhile
        second = subprocess.run(app.command("--browser", str(app.browser.script)), env=app.environment(), capture_output=True, text=True, timeout=60)
        check(
            (second.returncode, second.stdout, second.stderr) == (0, "The wallet is running already. It has opened another window.\n", ""),
            "a wallet that is started a second time asks the one that runs for a window, and ends",
            str(second),
        )
        first.reload()
        app.wait_phases(first, "Not running", "Running")
        slow.unlink()
        window = app.browser.window(2)
        app.secrets |= {app.browser.code(2), old[6:]}
        app.wait_phases(window, "Not running", "Running")
        first.wait_text("The wallet is in another window")
        buttons = first.can_press("Quit"), window.can_press("Quit")
        status = ask(app.address, "GET", "/", {"Cookie": old, "Sec-Fetch-Site": "same-origin"})[0]
        check(
            buttons == (False, True) and status == 403 and app.process.poll() is None,
            "the newer window has the wallet; the one before says so, and its key opens nothing any more",
            f"{buttons} {status}",
        )
        beside = self.app("beside", network="stagenet", home=app.home)
        third = beside.start()
        third.wait_text("This is Ombre's stagenet")
        both = app.process.poll() is None and window.can_press("Quit")
        third.click("Quit")
        code, _, left = beside.ended()
        check(
            both and code == 0 and not left and window.can_press("Quit") and (beside.folder / "wallets").is_dir(),
            "a wallet of another network can be open beside it, and has a folder of its own",
            f"{both} {code} {left}",
        )
        first.close()
        time.sleep(1)
        app.run_programs(window)
        window.click("Quit")
        code, _, left = app.ended()
        check(code == 0 and not left, "the window before can be closed, and the newer one goes on", f"{code} {left}")

    # ------------------------------------------------------------------------------------ trouble
    def trouble(self) -> None:
        folder = WORK / "other-programs"
        folder.mkdir()
        app = self.app("trouble", folder.resolve())
        self.put(folder / "ombred", "echo \"Monero 'Fluorine Fermi' (v0.18.4.0-release)\"")
        self.put(folder / "ombre-wallet-rpc", "echo 'it cannot work'; exit 1")
        window = app.start()
        window.wait("[...document.querySelectorAll('.programs .phase')].filter(e => e.textContent === 'Not found').length === 3", "programs that are not found")
        text = window.text()
        window.click("Ombre's programs")
        check(
            "ombred, cannot be used.\n\nIt is not one of Ombre's programs." in text
            and "The wallet program does not work. It does not run: exit status 1." in text
            and "It is not there." in window.text()
            and not window.can_press("Start it")
            and "The wallet needs ombred for this." in call(app, "own", '{"on": true}')[1],
            "programs that are missing, do not run or are another coin's are told, and cannot be started",
            text,
        )
        window.click("Quit")
        app.ended()

        for name in ("ombred", "ombre-wallet-rpc", "ombre-wallet-cli"):
            real = self.programs / name
            self.put(folder / name, f'exec "{real}" "$@"')
        self.put(
            folder / "ombred",
            f'[ "$1" = --version ] && exec "{self.programs / "ombred"}" --version\necho "There is no space left"; echo "for the chain" >&2; exit 3',
        )
        window = app.start()
        window.click("Start it")
        window.wait_text("It stopped by itself (exit status 3).")
        window.click("What it said last")
        window.wait_text("There is no space left\nfor the chain")
        self.put(folder / "ombred", f'exec "{self.programs / "ombred"}" "$@"')
        window.click("Start it again")
        app.wait_phases(window, "Running", "Running")
        check(
            "It stopped by itself" not in window.text() and "What it said last" not in window.text(),
            "the page tells why a program did not start and what it said, and it can be started again",
            window.text(),
        )
        for name, other, left in (("ombred", "ombre-wallet-rpc", ("Not running", "Running")), ("ombre-wallet-rpc", "ombred", ("Running", "Not running"))):
            before = {name: p.pid for name, p in app.ombres().items()}
            os.kill(before[name], signal.SIGKILL)
            window.wait_text("It stopped by itself (signal: killed).")
            app.wait_phases(window, *left)
            text = window.text()
            window.click("Start it again")
            node, wallet = app.run_programs(window)
            after = {name: p.pid for name, p in app.ombres().items()}
            check(
                before[other] == after[other]
                and before[name] != after[name]
                and node("get_info")["height"] == 1
                and wallet("get_version")["version"] > 0
                and ("The wallet program does not work." in text) == (name == "ombre-wallet-rpc")
                and "It stopped" not in window.text(),
                f"when {name} is killed, the page says so, {other} goes on, and it can be started again",
                f"{before} {after} {window.text()}",
            )
        window.click("Quit")
        app.ended()

    @staticmethod
    def put(file: Path, script: str) -> None:
        file.unlink(missing_ok=True)
        file.write_text(f"#!/bin/sh\n{script}\n")
        file.chmod(0o700)

    # ------------------------------------------------------------------------------------ endings
    def endings(self) -> None:
        app = self.app("endings", chain=True)

        def kill(signum: int, *whom: str):
            def do(window) -> None:
                pids = {"wallet": app.process.pid, "guard": app.guard().pid, "browser": app.browser.options()[0]}
                for name in whom:
                    os.kill(pids[name], signum)

            return do

        # ombred must not be asked to stop a second time: that of 2.0.0-p1 crashes if it is while it closes its database, which
        # it begins to do when its server has ended. The next two ways do something to the others just then.
        def then(ask, signum: int, pids: list[int]) -> None:
            node = app.ombres()["ombred"]
            port = int(node.command[node.command.index("--rpc-bind-port") + 1])
            ask(node)
            until(lambda: not any(s.listens and s.here.endswith(f":{port}") for s in d.sockets()), "end of the node's server")
            for pid in pids:
                try:
                    os.kill(pid, signum)
                except ProcessLookupError:
                    pass  # it has ended by itself

        def late(window) -> None:
            then(lambda node: window.click("Quit"), signal.SIGKILL, [app.process.pid, app.guard().pid])

        def logout(window) -> None:
            """The system asks all processes to end, in any order. Here the node is the first."""
            node = app.ombres()["ombred"]
            then(lambda node: os.kill(node.pid, signal.SIGTERM), signal.SIGTERM, [p.pid for p in app.processes() if p.pid != node.pid])

        ways = (
            ("Quit in the page", lambda window: window.click("Quit"), (0,)),
            ("the browser is closed", lambda window: app.browser.quit(), (0,)),
            ("its window is closed, and the browser runs on", lambda window: window.close(), (0,)),
            ("the browser is killed", kill(signal.SIGKILL, "browser"), (0,)),
            ("Ctrl+C in the terminal", kill(signal.SIGINT, "wallet"), (0,)),
            ("the terminal is closed", kill(signal.SIGHUP, "wallet"), (0,)),
            ("the system asks the wallet to end", kill(signal.SIGTERM, "wallet"), (0,)),
            ("the wallet is killed", kill(signal.SIGKILL, "wallet"), (-9,)),
            ("its second process is killed", kill(signal.SIGKILL, "guard"), (1,)),
            ("its second process is asked to end", kill(signal.SIGTERM, "guard"), (0, 1)),
            ("both are killed at once", kill(signal.SIGKILL, "wallet", "guard"), (-9,)),
            ("both and the browser are killed at once", kill(signal.SIGKILL, "wallet", "guard", "browser"), (-9,)),
            ("both are killed while the programs are stopping", late, (-9, 0)),
            ("somebody logs out, and the system asks all of them to end", logout, (0, 1)),
        )
        mark = None
        for name, how, wanted in ways:
            window = app.start()
            node, wallet = app.run_programs(window)
            info = node("get_info")
            if mark is None:
                coins, found = self.make_savings(wallet), None
            else:  # as the ending before has left it
                wallet("open_wallet", filename=SAVINGS, password=SAVINGS)
                found = wallet("get_attribute", key="ending")["value"]
            wallet("refresh")
            balance = wallet("get_balance")["balance"]
            kept_well = found == mark and balance == coins and info["height"] == self.record["height"] and info["top_block_hash"] == self.record["last_hash"]
            wallet("set_attribute", key="ending", value=name)  # stored only when the wallet program stops as it should
            mark = name
            how(window)
            code, took, left = app.ended()
            logs = [(app.folder / f"logs/{program}.log").read_text().rstrip().splitlines()[-1] for program in ("ombred", "ombre-wallet-rpc")]
            stored = logs[0].endswith("Cryptonote protocol stopped successfully") and logs[1].endswith("Successfully saved")
            profile = list((app.home / ".cache/ombre-wallet-gui").iterdir())
            tidy = code == -9 or not profile and not list((app.folder / "run").iterdir())
            check(
                kept_well and stored and code in wanted and not left and tidy,
                f"{name}: the open wallet is stored, the node closes its database, and nothing goes on running ({took:.1f} s)",
                f"before: {found!r} {balance} {info['height']}; code {code}; left {left}; {logs}; {profile}",
            )
        window = app.start()
        node, wallet = app.run_programs(window)
        wallet("open_wallet", filename=SAVINGS, password=SAVINGS)
        value, height = wallet("get_attribute", key="ending")["value"], node("get_info")["height"]
        window.click("Quit")
        app.ended()
        check(value == mark and height == self.record["height"], "after all of these the wallet file and the chain are whole", f"{value} {height}")

    # ------------------------------------------------------------------------------------ waiting
    def waiting(self) -> None:
        folder = WORK / "slow-programs"  # with a node that takes three seconds longer to stop
        folder.mkdir()
        for name in ("ombred", "ombre-wallet-rpc", "ombre-wallet-cli"):
            self.put(folder / name, f'exec "{self.programs / name}" "$@"')
        real = self.programs / "ombred"
        self.put(folder / "ombred", f'[ "$1" = --version ] && exec "{real}" "$@"\n"{real}" "$@" &\ntrap "sleep 3; kill $!" TERM\nwait $!; wait $!')
        app = self.app("waiting", folder.resolve(), chain=True)
        window = app.start()
        app.run_programs(window)
        for pid in (app.process.pid, app.guard().pid):
            os.kill(pid, signal.SIGKILL)
        app.process.wait()
        app.watches[-1].stop()
        App.running.remove(app)
        begun, started = time.monotonic(), 0
        app.launch()
        until(lambda: "still being closed" in app.output.read_text(), "word that the wallet waits")
        while "ombred" in app.ombres() and time.monotonic() - begun < 20:
            started = app.browser.starts()
            time.sleep(0.02)
        waited = time.monotonic() - begun
        window = app.open()
        node, _ = app.run_programs(window)
        height = node("get_info")["height"]
        window.click("Quit")
        code, _, left = app.ended()
        check(
            started == 0 and 2 < waited < 20 and height == self.record["height"] and code == 0 and not left,
            f"a wallet waits until the programs of one that was killed have stopped ({waited:.1f} s here), and then starts",
            f"{started} {waited} {height} {code} {left}",
        )

    # ------------------------------------------------------------------------------------ browsers
    def browsers(self) -> None:
        for number, path in enumerate(self.args.others, 1):
            with section(f"browsers: {path}"):
                app = self.app(f"other-browser-{number}", browser=path)
                begun = time.monotonic()
                window = app.start()
                version = app.browser.version
                app.wait_phases(window, "Not running", "Running")
                app.run_programs(window)
                window.reload()
                app.wait_phases(window, "Running", "Running")
                private = app.browser.is_private()
                inside = kept(app.profile, {app.browser.code(), str(self.programs)})
                subprocess.run(app.command("--browser", str(app.browser.script)), env=app.environment(), capture_output=True, timeout=60)
                newer = app.browser.window(2)
                app.wait_phases(newer, "Running", "Running")
                window.wait_text("The wallet is in another window")
                self.linger(begun)
                newer.click("Quit")
                code, took, left = app.ended()
                check(
                    code == 0 and not left and private and not inside,
                    f"{version}: the page works there too, in a private window that leaves nothing on the disk; a second window, and Quit",
                    f"{code} {left} private: {private} {inside}",
                )
                window = app.start()
                with Listener() as other:
                    went = window.goes_to(other.url), other.seen
                os.kill(app.process.pid, signal.SIGKILL)
                code, took, left = app.ended()
                check(
                    went == (False, []) and code == -9 and not left,
                    f"{version}: its window reaches no other server on this computer, and it ends when the wallet is killed ({took:.1f} s)",
                    f"{went} {code} {left}",
                )

    # ------------------------------------------------------------------------------------ all that was seen
    def seen(self) -> None:
        secrets = set().union(*(app.secrets for app in self.apps))
        commands = set().union(*(watch.commands for app in self.apps for watch in app.watches))
        told = {" ".join(command)[:200] for command in commands if any(secret in part for secret in secrets for part in command)}
        looks = sum(watch.looks for app in self.apps for watch in app.watches)
        starts = sum(app.starts for app in self.apps)
        check(
            len(secrets) >= 2 * starts and looks > 10 * starts and not told,
            f"none of {len(secrets)} logins, keys and codes was in any command line ({len(commands)} command lines in {looks} looks)",
            str(told),
        )
        logs = [file for app in self.apps for file in [*app.folder.glob("logs/*"), *app.work.glob("output-*.txt")]]
        found = {str(file) for file in logs if any(secret in file.read_text(errors="replace") for secret in secrets)}
        check(len(logs) >= starts and not found, f"nor in any of {len(logs)} logs", str(found))
        strange = set().union(*(watch.strange for app in self.apps for watch in app.watches))
        name = "no program, the browsers included, sent a packet to another computer or looked up a name"
        if self.net:
            check(not self.sent, name, f"{self.sent}; sockets: {strange}")
        else:
            skip(name, offline.why)
            check(not strange, "no program was seen with a connection to another computer", str(strange))
        self.notices()

    def notices(self) -> None:
        """The last checks say that something was not seen. This one says that it would have been."""
        app = self.app("notices")
        lookup = "socket.getaddrinfo('ombre.example', 443)" if self.net else "0"
        code = f"""import socket, sys
s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM); s.bind(('0.0.0.0', 0))
try: {lookup}
except OSError: pass
print(flush=True); sys.stdin.read()"""
        helper = subprocess.Popen([sys.executable, "-c", code, "a-secret-word"], env=app.environment(), stdin=subprocess.PIPE, stdout=subprocess.PIPE)
        helper.stdout.readline()  # its socket is open to other computers, and sends nothing
        watch = d.Watch(app)
        watch.look()
        helper.communicate()
        check(
            any("0.0.0.0" in text for text in watch.strange)
            and any("a-secret-word" in command for command in watch.commands)
            and (not self.net or f"udp to {offline.NAME_SERVER}:53 (ombre.example)" in self.net.packets),
            "(the check itself does notice a secret in a command line, an open socket and a lookup)",
            f"{watch.strange} {self.net and self.net.packets}",
        )


class Listener:
    """A web server on another port of this computer, which notes what it is asked for."""

    def __enter__(self):
        self.seen, self.page = [], ""
        outer = self

        class Handler(http.server.BaseHTTPRequestHandler):
            def answer(self) -> None:
                outer.seen.append(f"{self.command} {self.path}")
                body = outer.page.encode()
                self.send_response(200)
                self.send_header("Content-Type", "text/html")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            do_GET = do_POST = do_OPTIONS = answer

            def log_message(self, *_) -> None:
                pass

        class Server(http.server.ThreadingHTTPServer):
            def handle_error(self, *_) -> None:
                pass  # a browser that hangs up

        self.server = Server(("127.0.0.1", 0), Handler)
        self.address = self.server.server_address
        self.url = f"http://127.0.0.1:{self.server.server_port}/"
        threading.Thread(target=self.server.serve_forever, daemon=True).start()
        return self

    def __exit__(self, *_) -> None:
        self.server.shutdown()
        self.server.server_close()


def ask(address: str, method: str, path: str, headers: dict, body: str = "") -> tuple[int, str]:
    """One request, with these headers and no others."""
    connection = http.client.HTTPConnection(address, timeout=10)
    try:
        connection.putrequest(method, path, skip_host=True, skip_accept_encoding=True)
        for name, value in ({"Host": address, "Content-Length": str(len(body)), "Connection": "close"} | headers).items():
            connection.putheader(name, value)
        connection.endheaders(body.encode())
        answer = connection.getresponse()
        return answer.status, answer.read().decode()
    finally:
        connection.close()


def call(app: App, name: str, what: str = "{}") -> tuple[int, str]:
    """A call as the page makes it."""
    key = "ombre=" + app.browser.cookies()[-1]["value"]
    headers = {"Cookie": key, "Sec-Fetch-Site": "same-origin", "Origin": f"http://{app.address}", "Content-Type": "application/json"}
    return ask(app.address, "POST", f"/call/{name}", headers, what)


def kept(folder: Path, texts: set[str]) -> list[str]:
    """The files in a folder that have one of these texts, as bytes or as the two-byte text that browsers also write."""
    wanted = [text.encode(code) for text in texts for code in ("utf-8", "utf-16-le")]
    found = []
    for path in folder.rglob("*"):
        try:
            if path.is_file() and any(part in (data := path.read_bytes()) for part in wanted):
                found.append(f"{path} ({len(data)} bytes)")
        except OSError:
            pass  # it is gone again, or it is no ordinary file
    return found


PARTS = ("options", "page", "programs", "strangers", "again", "trouble", "endings", "waiting", "browsers")


def main() -> int:
    p = argparse.ArgumentParser(description="Commit 1.1 check: the wallet as a whole, with real browsers and Ombre's programs, on a private testnet.")
    p.add_argument("--ombre", required=True, help="Ombre's source folder, with its programs in build/release/bin")
    p.add_argument("--ombre-bin", help="Ombre's programs (default <Ombre source>/build/release/bin)")
    p.add_argument("--chain", default=str(tn.CHAIN), help=f"the test chain (default {tn.CHAIN})")
    p.add_argument("--browser", help="Chrome or Chromium for most of the checks (default: the first one on PATH)")
    p.add_argument("--others", nargs="*", help="other browsers for the part `browsers` (default: all others on PATH)")
    p.add_argument("--show", action="store_true", help="show the windows on the screen")
    p.add_argument("--only", nargs="+", choices=PARTS, help="only these parts")
    p.add_argument("--keep", action="store_true", help=f"keep {WORK} after a run that passed")
    args = p.parse_args()
    ombre = Path(args.ombre).expanduser().resolve()
    args.ombre_bin = (Path(args.ombre_bin).expanduser() if args.ombre_bin else ombre / "build" / "release" / "bin").resolve()
    if not Path("internal/bridge/bridge.go").is_file():
        sys.exit("Run this from the desktop wallet's source folder.")
    if not d.WALLET.is_file():
        sys.exit(f"{d.WALLET} is not there: run build.py first.")
    if not (args.ombre_bin / "ombre-wallet-cli").is_file():
        sys.exit(f"Ombre's programs are not in {args.ombre_bin}.")
    if not (Path(args.chain) / "chain.json").is_file():
        sys.exit(f"The test chain is not built in {args.chain}: run tests/run-tests.py chain first.")
    chromiums = {os.path.realpath(path): path for name in reversed(d.win.CHROMIUM) if (path := shutil.which(name))}
    chromiums = list(reversed(chromiums.values()))  # one name for each
    if not args.browser and not chromiums:
        sys.exit("Most of the checks need Chrome or Chromium: name one with --browser.")
    args.browser = args.browser or chromiums[0]
    if args.others is None:
        firefoxes = [path for name in d.win.FIREFOX if (path := shutil.which(name))]
        args.others = [path for path in chromiums if path != args.browser] + firefoxes[:1]
    shutil.rmtree(WORK, ignore_errors=True)
    WORK.mkdir(parents=True)
    net = offline.enter()  # from here on this is another process
    checks = Checks(args, net)
    say(f"{args.browser} for most of the checks, and {', '.join(args.others) or 'no other browser'}")
    for part in args.only or PARTS:
        do = {"programs": checks.program_checks}.get(part) or getattr(checks, part)
        with section(part):
            do()
        if net and net.packets:
            checks.sent[part] = set(net.packets)
            net.packets.clear()
    with section("all that was seen"):
        checks.seen()
    return d.finish(WORK, args.keep)


if __name__ == "__main__":
    sys.exit(main())
