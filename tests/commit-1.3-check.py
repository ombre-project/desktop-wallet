#!/usr/bin/env python3.15
# /// script
# requires-python = ">=3.15"
# dependencies = []
# ///
# Commit 1.3 check: the nodes that the wallet gets its blocks from, on Linux, macOS and Windows, with Ombre's real programs.
# Standard library only; needs Python 3.15 or newer, and Go as build.py does.
#
# It uses build/ombre-wallet-gui (build.py) and looks at
#   settings   the list of nodes: what can be in it, what stays when the wallet is started again, and what becomes of a
#              file that somebody has damaged or changed
#   list       which node the wallet uses: not one of another network or coin, not one that is behind while another is
#              there, and another one when that one is gone
#   relay      Ombre's wallet program with a node of somebody else's: it reaches the node through the wallet, and nobody
#              else can. With the test chain, it finds its coins there and pays
#   own        the node on this computer: other nodes, the folder of the chain, and what goes wrong with them. With the test
#              chain, it loads blocks from another node
#   proxy      nodes that are asked through a proxy, as Tor is one
#   page       the page, in the browsers on PATH; on Linux
# and then at all that it has seen: no secret in any command line or log, and no connection to another computer. On Linux it
# runs in a network of its own (tests/offline.py), which notes every packet for another computer.
#
# In all parts but `page` a small program stands in for the browser (tests/stand-in). The other nodes are stand-ins too, or
# Ombre's real node (tests/nodes.py).
#
# Run from the desktop wallet's source folder, by itself or through tests/run-tests.py:
#   python3.15 tests/commit-1.3-check.py --ombre-bin <folder with Ombre's programs>
# Everything it writes is in build/check-1.3, which is removed when all is well, but for pictures of the page in
# build/pictures.
import sys

if sys.version_info < (3, 15):
    sys.exit(f"This script needs Python 3.15 or newer; this is Python {sys.version.split()[0]}.")

import argparse, contextlib, json, shutil, time
from pathlib import Path

import anywhere
import computer as c
import desktop as d
from anywhere import OMBRES, PROGRAM, Page, Wallet
from computer import until
from desktop import App, Rpc, check, finish, say, skip
from nodes import Ombred, Socks, StandIn

if sys.platform == "linux":
    import offline  # no other system can import it

WORK, PICTURES = Path("build/check-1.3"), Path("build/pictures")
FILE = "savings"  # the name of a wallet file, and its password
ROUND = 30  # seconds after which the wallet asks its nodes again
ONION = "a" * 55 + "7.onion"
ONLINE = ("--offline=false",)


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
            say(f"what its page heard last: {wallet.shown and json.dumps(wallet.shown.state)}")
            wallet.end()
        for app in list(App.running):
            app.end()


def node(page: Page, address: str) -> dict:
    """What the wallet says of a node of its list."""
    return next((n for n in page.state["nodes"] if n["address"] == address), {})


def used(page: Page) -> str:
    """The node that the wallet uses: an address, "own" or ""."""
    return "own" if page.state["own"]["used"] else next((n["address"] for n in page.state["nodes"] if n["used"]), "")


def said(page: Page) -> dict[str, str]:
    """What the wallet has against each node of its list."""
    return {n["address"]: n["problem"] for n in page.state["nodes"] if n["problem"]}


def moved(folder: Path, to: Path) -> bool:
    """Renames a folder, if Windows lets it: not as long as somebody, such as a virus scanner, has a file in it open."""
    try:
        folder.rename(to)
    except PermissionError:
        if not c.WINDOWS:
            raise
        return False
    return True


def quiet(page: Page) -> None:
    """Waits until the wallet has all the answers that it waits for: what a node becomes now, only the next question finds."""
    until(lambda: not any(n["asking"] for n in page.state["nodes"]), "end of the questions")


class Checks:
    def __init__(self, args, net: offline.Net | None):
        self.args, self.programs, self.net = args, args.ombre_bin, net
        self.chain = json.loads((args.chain / "chain.json").read_text()) if args.chain else None
        self.wallets: list[Wallet] = []
        self.apps: list[App] = []

    def wallet(self, name: str, programs: Path | None = None) -> Wallet:
        self.wallets.append(Wallet(WORK / name, programs or self.programs))
        return self.wallets[-1]

    # ------------------------------------------------------------------------------------ settings
    def settings(self) -> None:
        wallet = self.wallet("settings")
        page = wallet.start()
        page.wait_for("stopped", "running")
        own = page.state["own"]
        check(
            (own["on"], own["folder"], own["prune"], own["peers"]) == (False, "", True, [])
            and Path(own["usual"]) == wallet.folder / "node"
            and (page.state["nodes"], page.state["proxy"], used(page)) == ([], "", ""),
            "at first the wallet has no node: the one on this computer is switched off, and the list is empty",
            str(page.state),
        )
        here = StandIn()
        for address in ("node.example.org:29749", "192.168.1.10", here.url):
            if problem := page.press("add", address=address):
                raise RuntimeError(problem)
        until(lambda: used(page) == here.url, "node in use")
        wrong = {
            "http://node.example.org": "On the internet, only https is safe.",
            "https://node.example.org/json_rpc": "without a path",
            "ftp://node.example.org": "This is not the address of a node.",
            "node example": "This is not the address of a node.",
            "https://Node.Example.org:29749/": "This node is in the list already.",
        }
        answers = {address: page.press("add", address=address) for address in wrong}
        given = [n["address"] for n in page.state["nodes"]]
        far = "The wallet was started with --offline, and asks no other computer."
        check(
            all(wrong[address] in answers[address] for address in wrong)
            and given == ["https://node.example.org:29749", "http://192.168.1.10:29744", here.url]
            and said(page) == {given[0]: far, given[1]: far},
            "the list takes nodes with https, and without it those that are near; with --offline only those on this computer are asked",
            f"{answers} {page.state['nodes']}",
        )
        page.press("switch", address=given[1], on=False)
        page.press("change", address=given[0], to="node.example.net")
        page.press("first", address=here.url)
        page.press("own", on=True)
        page.wait_for("running", "running")
        gone = [page.press("remove", address=address) for address in (given[0], "https://node.example.net")]
        stored = json.loads((wallet.folder / "settings.json").read_text())
        check(
            gone == ["This node is not in the list any more.", ""]
            and stored["nodes"] == [{"address": here.url, "on": True}, {"address": given[1], "on": False}]
            and stored["own"]["on"]
            and (c.WINDOWS or (wallet.folder / "settings.json").stat().st_mode & 0o777 == 0o600),
            "nodes can be switched off, changed, put first and removed, and the wallet writes that into a file of its own",
            f"{gone} {stored}",
        )
        page.press("quit")
        wallet.ended()
        page = wallet.start()
        page.wait_for("running", "running")
        check(
            [(n["address"], n["on"]) for n in page.state["nodes"]] == [(here.url, True), (given[1], False)] and used(page) == "own",
            "the next start has all that again, and starts the node on this computer by itself",
            str(page.state),
        )
        page.press("quit")
        wallet.ended()
        here.stop()

        (wallet.folder / "settings.json").write_text('{"nodes": [')
        page = wallet.start()
        told, left = page.state["notice"], page.state["nodes"]
        page.press("quit")
        wallet.ended()
        kept = (wallet.folder / "settings.json.old").read_text()
        check(
            "could not be read" in told and kept == '{"nodes": [' and not left and not page.state["own"]["on"],
            "settings that cannot be read are put aside, and the page says so",
            f"{told} {kept} {left}",
        )
        changed = {
            "own": {"on": True, "folder": "somewhere", "prune": True, "peers": ["--exec=x"]},
            "nodes": [{"address": "http://node.example.org", "on": True}, {"address": "https://node.example.org", "on": True}],
            "proxy": "proxy.example.org:9050",
        }
        (wallet.folder / "settings.json").write_text(json.dumps(changed))
        page = wallet.start()
        told, own, left = page.state["notice"], page.state["own"], page.state["nodes"]
        page.press("quit")
        wallet.ended()
        check(
            "is left out" in told
            and not (own["on"] or own["folder"] or own["peers"] or page.state["proxy"])
            and [(n["address"], n["on"]) for n in left] == [("https://node.example.org", False)],
            "what somebody else has written into them has to pass the rules of the page; without its proxy no node is asked",
            f"{told} {own} {left}",
        )

    # ------------------------------------------------------------------------------------ list
    def list(self) -> None:
        coin, network = StandIn("monero"), StandIn("mainnet", nettype="mainnet")
        behind = StandIn(synchronized=False, height=1200, target_height=5000)
        good, spare, later = StandIn(height=5000), StandIn(height=4999), StandIn(height=5001)
        wallet = self.wallet("list")
        page = wallet.start()
        page.wait_for("stopped", "running")
        for one in (coin, network, behind, good, spare, later):
            page.press("add", address=one.url)
        until(lambda: [n["known"] or n["problem"] != "" for n in page.state["nodes"]] == [True] * 6, "answer of each node")
        until(lambda: used(page) == good.url, "node in use")
        there, moment = {k: node(page, behind.url)[k] for k in ("known", "blocks", "of", "ready")}, time.monotonic()
        check(
            said(page) == {coin.url: "It is no node of Ombre's, or its chain is not the right one.", network.url: "It is a node of another network of Ombre's: mainnet."}
            and there == {"known": True, "blocks": 1200, "of": 5000, "ready": False}
            and [node(page, one.url)["blocks"] for one in (good, spare, later)] == [5000, 4999, 5001],
            "the wallet asks each new node who it is, and uses the first one of the right network that has all blocks",
            str(page.state["nodes"]),
        )
        # A node can become another one: its name can lead somewhere else tomorrow.
        begun = time.monotonic()
        good.first = "monero"
        until(lambda: used(page) == spare.url, "other node in use", ROUND + 30)
        check(
            time.monotonic() - begun < ROUND + 15 and node(page, good.url)["problem"].startswith("It is no node of Ombre's") and not later.since(moment),
            f"it asks again and again, and drops a node that has become another coin's ({time.monotonic() - begun:.0f} s); it asks none after the one that it uses",
            f"{page.state['nodes']} {later.since(moment)}",
        )
        spare.stop()
        later.stop()
        rpc = wallet.rpc("ombre-wallet-rpc")
        rpc("create_wallet", filename=FILE, password=FILE, language="English")  # its question to the node gets no answer
        until(lambda: used(page) == behind.url, "node in use that is better than none", ROUND / 2)  # not only when it asks again
        check(
            said(page)[spare.url] == said(page)[later.url] == "Nothing answers there.",
            "when the wallet program gets no answer, the wallet asks all of them, and uses one that is behind if there is no other",
            str(page.state["nodes"]),
        )
        quiet(page)
        good.first = "testnet"
        page.press("ask")
        until(lambda: used(page) == good.url, "node in use that is right again", 10)
        page.press("own", on=True)
        page.wait_for("running", "running")
        quiet(page)
        begun, own = time.monotonic(), used(page) == "own"
        time.sleep(ROUND + 3)
        asked = [one.since(begun + 0.5) for one in (coin, network, behind, good)]
        page.press("own", on=False)
        until(lambda: used(page) == good.url, "node of the list in use", 10)
        check(
            own and not any(asked),
            "the node on this computer comes before all others once it has all blocks, and nobody else is asked as long as it runs",
            f"{own} {asked}",
        )
        page.press("quit")
        code, took, left = wallet.ended()
        check(code == 0 and not left, f"the wallet ends as ever ({took:.1f} s)", f"{code} {left}")
        for one in (coin, network, behind, good):
            one.stop()

    # ------------------------------------------------------------------------------------ relay
    def relay(self) -> None:
        wallet = self.wallet("relay")
        page = wallet.start()
        page.wait_for("stopped", "running")
        options = ("--fixed-difficulty", "1") if self.chain else ()
        with Ombred(self.programs, WORK / "relay-node", *options, chain=self.args.chain) as other:
            page.press("add", address=other.address)
            until(lambda: used(page) == other.address, "node in use")
            rpc, height = wallet.rpc("ombre-wallet-rpc"), other.rpc("get_info")["height"]
            rpc("create_wallet", filename=FILE, password=FILE, language="English")
            rpc("refresh")
            program, found = wallet.ombre("ombre-wallet-rpc"), wallet.kin[-1].look_at_sockets()
            door = program.command.partition("--daemon-address ")[2].split()[0]
            to = [s.there for s in found if s.pid == program.pid and s.there]
            check(
                rpc("get_height")["height"] == height == node(page, other.address)["blocks"]
                and door in [s.here for s in found if s.pid == wallet.process.pid and s.listens]
                and door in to
                and other.address.removeprefix("http://") not in to,
                f"Ombre's wallet program gets the {height} block{'s' * (height > 1)} of a node of somebody else's from the wallet, and does not connect to that node",
                f"{height} {door} {other.address} {found}",
            )
            refusals = []
            for login in ("ombre:wrong", ":", rpc.user + ":" + rpc.password):
                try:
                    Rpc(int(door.rpartition(":")[2]), login)("get_info")
                    refusals.append("let in")
                except (RuntimeError, LookupError) as error:  # the second one if nobody asks for a login
                    refusals.append(f"{error}")
            status = page.ask("POST", "/json_rpc", page.own, "{}")[0]
            check(refusals == ["get_info: status 401"] * 3 and status == 403, "nobody else gets anything there without the login", f"{refusals} {status}")
            try:
                trusted = f"{rpc('rescan_spent')}"
            except RuntimeError as error:
                trusted = f"{error}"
            check("requires a trusted daemon" in trusted, "the wallet program does not trust such a node, and refuses to do what only one's own should hear of", trusted)
            if self.chain:
                self.pay(rpc, other)
            other.process.kill()  # the node of somebody else crashes
            other.process.wait()
            try:
                rpc("refresh")
                problem = ""
            except RuntimeError as error:
                problem = str(error)
            until(lambda: not used(page), "word that there is no node")
            why = said(page)
            with other:  # the same one, again
                quiet(page)
                page.press("ask")
                until(lambda: used(page) == other.address, "node in use that is there again", 10)
                rpc("refresh")
                check(
                    "no connection to daemon" in problem and why == {other.address: "Nothing answers there."},
                    "when the node is gone, the wallet program hears that, and it goes on as soon as the node is back",
                    f"{problem!r} {why}",
                )
                rpc("set_attribute", key="ending", value="well")
                page.press("quit")
                code, _, left = wallet.ended()
        check(
            code == 0 and not left and wallet.log("ombre-wallet-rpc").rstrip().endswith("Successfully saved"),
            "the open wallet is stored at the end",
            f"{code} {left} {wallet.log('ombre-wallet-rpc')[-300:]}",
        )

    def pay(self, rpc: Rpc, other: Ombred) -> None:
        """With the test chain: a wallet with coins, and a payment, by way of a node that answers the public only."""
        one, two = self.chain["wallets"][:2]
        keys = {"address": one["address"], "spendkey": one["spend_secret"], "viewkey": one["view_secret"]}
        rpc("generate_from_keys", filename="rich", password=FILE, restore_height=0, **keys)
        rpc("refresh")
        balance = rpc("get_balance")["balance"]
        other.mine(rpc("get_balance")["blocks_to_unlock"] + 1, self.chain["burn_address"])
        rpc("refresh")
        paid = rpc("transfer", destinations=[{"amount": 10**9, "address": two["address"]}], get_tx_key=True)
        until(lambda: other.shown() == 1, "payment at the node")
        other.mine(1, self.chain["burn_address"])
        rpc("refresh")
        shown = rpc("get_transfer_by_txid", txid=paid["tx_hash"])["transfer"]
        proof = rpc("check_tx_key", txid=paid["tx_hash"], tx_key=paid["tx_key"], address=two["address"])
        check(
            balance == one["total"] and shown.get("confirmations") == 1 and proof["received"] == 10**9,
            "with such a node it finds a wallet's coins, pays, and proves the payment",
            f"{balance} {shown} {proof}",
        )

    # ------------------------------------------------------------------------------------ own
    def own(self) -> None:
        wallet = self.wallet("own")
        page = wallet.start(options=ONLINE)
        rpc, _ = wallet.run_programs(page)
        info, own = rpc("get_info"), page.state["own"]
        found = [s for s in wallet.kin[-1].look_at_sockets() if s.pid == wallet.ombre("ombred").pid and (s.listens or s.kind == "udp")]
        check(
            not info["offline"] and (own["known"], own["ready"], own["others"], own["blocks"]) == (True, False, 0, 1) and used(page) == "own" and len(found) == 1,
            "the node on this computer looks for others and lets none connect to it; as long as it has found none, it does not say that it has all blocks",
            f"{info} {own} {found}",
        )
        behind, good = StandIn(synchronized=False, height=1200, target_height=5000), StandIn()
        for one in (behind, good):
            page.press("add", address=one.url)
            until(lambda: used(page) == one.url, "node in use")
        check(True, "until then the wallet uses a node of the list, rather one that has all blocks than one that has more than this one")
        file = WORK / "a file"
        file.write_text("")
        wrong = {
            "a part of a path": dict(folder="node", peers=[]),
            "a file": dict(folder=str(file.resolve()), peers=[]),
            "in a file": dict(folder=str(file.resolve() / "node"), peers=[]),
            "what wallets ask": dict(folder="", peers=["https://node.example.org"]),
            "an option": dict(folder="", peers=["--exec"]),
        }
        answers = {name: page.press("chain", prune=True, **what) for name, what in wrong.items()}
        pid = wallet.ombre("ombred").pid
        check(
            all(answers.values())
            and answers["a part of a path"].startswith("Give the whole path of the folder")
            and "is not the address of another node" in answers["an option"]
            and page.phases() == ["running", "running"],
            "folders that cannot be used and nodes that are none are refused, and the node goes on",
            str(answers),
        )
        folder = (WORK / "Kette für Ombre" / "neu").resolve()
        with Ombred(self.programs, WORK / "peer", online=True) as peer:
            problem = page.press("chain", folder=str(folder), prune=False, peers=[peer.peer.replace("127.0.0.1", "localhost")])
            until(lambda: page.state["own"]["ready"] and page.state["own"]["others"] == 1, "other node that it has found", 60)
            command = wallet.ombre("ombred").command
            check(
                not problem
                and wallet.ombre("ombred").pid != pid
                and (folder / "testnet/lmdb/data.mdb").is_file()
                and (wallet.folder / "node/testnet/lmdb/data.mdb").is_file()
                and "--prune-blockchain" not in command
                and peer.rpc("get_info")["incoming_connections_count"] == 1
                and used(page) == "own",
                "with another folder and another node to begin with, it starts again by itself, connects to that one, and has all blocks",
                f"{problem} {command} {page.state['own']}",
            )
        page.press("quit")
        code, took, left = wallet.ended()
        check(code == 0 and not left and wallet.log("ombred").rstrip().endswith("stopped successfully"), f"it ends with the wallet ({took:.1f} s)", f"{code} {left}")
        behind.stop()
        good.stop()
        away = folder.with_name("away")
        until(lambda: moved(folder, away), "folder that can be moved")
        page = wallet.start(options=ONLINE)
        until(lambda: page.state["programs"][0]["problem"], "word about the folder")
        problem = page.state["programs"][0]["problem"]
        until(lambda: moved(away, folder), "folder that can be moved")
        page.press("again")
        page.wait_for("running", "running")
        check(
            problem == f"The folder {folder} is not there. Is its disk connected?" and not page.state["programs"][0]["problem"],
            "it does not begin a new chain when the folder is not there, and goes on when it is there again",
            problem,
        )
        page.press("quit")
        wallet.ended()
        if self.chain:
            self.load()

    def load(self) -> None:
        """With the test chain: the node on this computer loads blocks from another one. They were made with
        --fixed-difficulty 1, so it needs that too."""
        folder = WORK / "easy programs"
        folder.mkdir()
        for name in (*OMBRES, "ombre-wallet-cli"):
            more = " --fixed-difficulty 1" if name == "ombred" else ""
            (folder / name).write_text(f'#!/bin/sh\n[ "$1" = --version ] && exec "{self.programs / name}" "$1"\nexec "{self.programs / name}" "$@"{more}\n')
            (folder / name).chmod(0o700)
        wallet = self.wallet("load", folder)
        wallet.programs = self.programs  # that is what runs
        page = wallet.start(options=ONLINE)
        page.wait_for("stopped", "running")
        slow = ("--fixed-difficulty", "1", "--limit-rate-up", "40")  # kB per second: block 1 has 369 kB
        with Ombred(self.programs, WORK / "full", *slow, online=True, chain=self.args.chain) as full:
            page.press("chain", folder="", prune=True, peers=[full.peer])
            page.press("own", on=True)
            until(lambda: page.state["own"]["of"], "word how many blocks there are", 60)
            part = page.state["own"] | {}
            height = full.rpc("get_info")["height"]
            # ombred looks how many blocks it has, and only then whether these are all: with the last one it can say 21, and yes
            until(lambda: page.state["own"]["ready"] and page.state["own"]["blocks"] == height, "end of loading", 120)
            own = page.state["own"]
            pruned = wallet.rpc("ombred")("prune_blockchain", check=True)["pruned"]
            check(
                part["blocks"] < part["of"] == height and not part["ready"] and own["size"] > 0 and pruned and "--prune-blockchain" in wallet.ombre("ombred").command,
                f"it loads the {height} blocks of another node, says meanwhile how far it is, and keeps only what wallets need",
                f"{part} {own} {pruned}",
            )
        page.press("quit")
        wallet.ended()

    # ------------------------------------------------------------------------------------ proxy
    def proxy(self) -> None:
        near, onion = StandIn(), StandIn(height=7000)
        proxy = Socks(onion.url)
        wallet = self.wallet("proxy")
        page = wallet.start(options=ONLINE)
        page.wait_for("stopped", "running")
        page.press("add", address=ONION + ":80")
        until(lambda: said(page), "word about the proxy")
        without = said(page)
        refused = page.press("proxy", address="proxy.example.org:9050"), page.press("proxy", address="here:x")
        page.press("proxy", address=proxy.address)
        until(lambda: used(page), "node in use")
        there = f"http://{ONION}:80"
        check(
            without == {there: "An onion address needs Tor: name its proxy below."}
            and refused == ("A proxy has to be on this computer or in your own network: nothing encrypts the way to it.", "This is not the address of a proxy. That of Tor is 127.0.0.1:9050.")
            and used(page) == there
            and node(page, there)["blocks"] == 7000
            and set(proxy.asked) == {f"name {ONION}:80"},
            "an onion address is asked through the proxy, which gets its name",
            f"{without} {refused} {page.state['nodes']} {proxy.asked}",
        )
        page.press("add", address=near.url)
        page.press("first", address=near.url)
        until(lambda: used(page) == near.url, "node in use")
        quiet(page)
        proxy.stop()
        page.press("ask")
        until(lambda: said(page) == {there: "The proxy does not answer. Does Tor run?"}, "word that the proxy is gone", 10)
        check(
            set(proxy.asked) == {f"name {ONION}:80"} and used(page) == near.url,
            "a node on this computer is asked directly; when the proxy is gone, the page says so",
            f"{proxy.asked} {page.state['nodes']}",
        )
        page.press("proxy", address="")
        until(lambda: page.state["proxy"] == "", "end of the proxy")
        page.press("quit")
        code, _, left = wallet.ended()
        check(code == 0 and not left and "proxy" in (wallet.folder / "settings.json").read_text(), "it ends as ever", f"{code} {left}")
        near.stop()
        onion.stop()

    # ------------------------------------------------------------------------------------ page
    def page(self) -> None:
        if sys.platform != "linux":
            skip("the page itself", "tests/window.py uses browsers on Linux only")
            return
        PICTURES.mkdir(parents=True, exist_ok=True)
        for program in self.args.browsers:
            with section(f"page: {program}"):
                self.look_at_page(program)
        if not self.args.browsers:
            skip("the page itself", "there is no browser here")

    def look_at_page(self, program: str) -> None:
        good, far, coin = StandIn(height=61234), StandIn(synchronized=False, height=12345, target_height=60000), StandIn("monero")
        kind = "firefox" if "firefox" in Path(program).name else "chromium"
        app = App(WORK / f"page-{len(self.apps) + 1}", self.programs, program, self.args.show)
        self.apps.append(app)
        window = app.start()
        version = app.browser.version
        window.wait_text("The wallet has no node yet. Start one on this computer, or add one of somebody else.")
        window.fill("Address of a node", "http://node.example.org")
        window.enter()
        window.wait_text("On the internet, only https is safe.")
        focus = window.run("document.activeElement.labels[0].innerText")
        kept = window.filled("Address of a node"), window.complaint("Address of a node")
        check(
            focus == "Address of a node" and kept[0] == "http://node.example.org" and kept[1].startswith("On the internet, only https is safe."),
            f"{version}: what is wrong with an address stands at its field, which keeps the text and the focus",
            f"{focus} {kept}",
        )
        for one in (far, good, coin):
            window.fill("Address of a node", one.url)
            window.enter()
            window.wait(f"document.querySelector('.nodes').innerText.includes({json.dumps(one.url)})", "node in the list")
        window.wait_text(f"The wallet uses {good.url}.")
        window.click("Ask them all")
        for text in ("It is no node of Ombre's, or its chain is not the right one.", "It has 12,345 of 60,000 blocks.", "It has all 61,234 blocks."):
            window.wait_text(text)
        text = window.text()
        order = lambda: window.run("[...document.querySelectorAll('.nodes strong')].map(e => e.textContent)")
        check(
            order() == [far.url, good.url, coin.url]
            and f"{far.url}\nOn this computer. It has 12,345 of 60,000 blocks." in text
            and f"{good.url} in use\nOn this computer. It has all 61,234 blocks." in text
            and not window.can_press("Use it first", near=far.url),
            f"{version}: the list shows each node, how far it is, and which one is in use",
            text,
        )
        window.click("Use it first", near=coin.url)
        window.wait(f"document.querySelector('.nodes strong').textContent === {json.dumps(coin.url)}", "other order")
        focus = window.run("document.activeElement.closest('li')?.querySelector('strong').textContent ?? document.activeElement.tagName")
        window.click("Change", near=coin.url)
        window.fill("Address of the node", good.url)
        window.enter()
        window.wait_text("This node is in the list already.")
        window.click("Cancel")
        window.click("Remove", near=coin.url)
        window.wait(f"!document.querySelector('.nodes').innerText.includes({json.dumps(coin.url)})", "shorter list")
        window.click("Switch off", near=good.url)
        window.wait_text("Switched off.")
        window.click("Change", near=good.url)
        window.fill("Address of the node", good.url.replace("127.0.0.1", "localhost"))
        window.enter()
        window.wait_text(good.url.replace("127.0.0.1", "localhost"))
        window.click("Switch on", near=good.url.replace("127.0.0.1", "localhost"))
        window.wait_text(f"The wallet uses {good.url.replace('127.0.0.1', 'localhost')}.")
        check(
            focus == coin.url and order() == [far.url, good.url.replace("127.0.0.1", "localhost")] and window.run("document.activeElement !== document.body"),
            f"{version}: its buttons work, and the keyboard keeps its place when the list changes",
            f"{focus} {order()}",
        )
        window.fill("Address of a node", "half an addr")
        app.run_programs(window)  # its state comes every two seconds
        window.wait_text("The wallet uses the node on this computer.")
        before = window.text()
        time.sleep(5)
        window.click("Its settings")
        usual = window.filled("Folder for the chain")
        window.fill("Folder for the chain", "somewhere")
        window.click("Ask them all")  # the page hears something new from the wallet
        time.sleep(1)
        window.click("Save")
        window.wait_text("Give the whole path of the folder")
        first = window.complaint("Folder for the chain")
        folder = app.home / "chain"
        window.fill("Folder for the chain", str(folder))
        window.fill("Other nodes to begin with", "https://x")
        window.click("Save")
        window.wait_text("is not the address of another node")
        second = window.complaint("Other nodes to begin with")
        window.fill("Other nodes to begin with", "127.0.0.1:1, node.example.org")
        window.click("Save")
        window.wait_text("The settings are saved.")
        until((folder / "testnet/lmdb/data.mdb").is_file, "chain in the other folder")
        app.wait_phases(window, "Running", "Running")
        stored = json.loads((app.folder / "settings.json").read_text())["own"]
        check(
            window.filled("Address of a node") == "half an addr"
            and "It has all blocks: there is only the first one so far." in before
            and usual == str(app.folder / "node")
            and first.startswith("Give the whole path")
            and "is not the address of another node" in second
            and stored == {"on": True, "folder": str(folder), "prune": True, "peers": ["127.0.0.1:1", "node.example.org"]},
            f"{version}: the node on this computer can be started, and gets its settings; what somebody writes meanwhile stays",
            f"{window.filled('Address of a node')!r} {usual} {first!r} {second!r} {stored}",
        )
        window.click("Tor or another proxy")
        window.fill("Address of a SOCKS5 proxy", "127.0.0.1:9050")
        window.enter()
        window.wait_text("In use: 127.0.0.1:9050")
        window.click("Use no proxy")
        window.wait("!document.body.innerText.includes('In use: 127')", "end of the proxy")
        window.click("Ombre's programs")
        labels = window.run("[...document.querySelectorAll('input')].filter(i => !i.labels.length || !i.labels[0].textContent.trim()).length")
        sizes = {}
        for direction in ("ltr", "rtl"):
            window.run(f"void (document.documentElement.dir = '{direction}')")
            if kind == "chromium":
                window.picture(PICTURES / f"page-{direction}.png", width=360, dark=direction == "rtl")
                window.send("Emulation.setDeviceMetricsOverride", {"width": 320, "height": 800, "deviceScaleFactor": 1, "mobile": False})
                window.wait("innerWidth === 320", "narrow window")
            sizes[direction] = window.run("document.documentElement.scrollWidth - document.documentElement.clientWidth")
            if kind == "chromium":
                window.send("Emulation.clearDeviceMetricsOverride")
        window.run("void (document.documentElement.dir = 'ltr')")
        console = getattr(window, "console", [])
        check(
            labels == 0 and not any(sizes.values()) and not console,
            f"{version}: every field has its label, nothing is wider than the window, also from right to left, and nothing in the page goes wrong",
            f"{labels} {sizes} {console}",
        )
        window.reload()
        window.wait_text("The wallet uses the node on this computer.")
        again = order(), window.filled("Address of a node")
        window.click("Stop it")
        window.wait_text(f"The wallet uses {good.url.replace('127.0.0.1', 'localhost')}.", 10)
        window.click("Quit")
        code, _, left = app.ended()
        check(
            code == 0 and not left and again == ([far.url, good.url.replace("127.0.0.1", "localhost")], ""),
            f"{version}: loading the page again shows the same nodes; without the one on this computer the next one is used",
            f"{code} {left} {again}",
        )
        for one in (good, far, coin):
            one.stop()

    # ------------------------------------------------------------------------------------ all that was seen
    def seen(self) -> None:
        kin, secrets = [one for wallet in self.wallets for one in wallet.kin], set().union(*(one.secrets for one in [*self.wallets, *self.apps]))
        commands = {p.command for one in kin for p in one.known.values()}
        commands |= {" ".join(command) for app in self.apps for watch in app.watches for command in watch.commands}
        told = {command[:200] for command in commands if any(secret in command for secret in secrets)}
        check(secrets and len(commands) > 3 and not told, f"none of {len(secrets)} logins, keys and codes was in any command line ({len(commands)} command lines)", str(told))
        logs = [file for one in [*self.wallets, *self.apps] for file in one.folder.glob("logs/*")]
        found = {str(file) for file in logs if any(secret in file.read_text(errors="replace") for secret in secrets)}
        check(logs and not found, f"nor in any of {len(logs)} logs", str(found))
        strange = set().union(*(one.strange for one in kin), *(watch.strange for app in self.apps for watch in app.watches))
        if self.net:
            check(not self.net.packets, "no program, the browsers included, sent a packet to another computer or looked up a name", f"{set(self.net.packets)}; sockets: {strange}")
        else:
            check(not strange, "no program had a connection to another computer open", str(strange))


PARTS = ("settings", "list", "relay", "own", "proxy", "page")


def main() -> int:
    p = argparse.ArgumentParser(description="Commit 1.3 check: the nodes that the wallet uses, on Linux, macOS and Windows, with Ombre's programs.")
    p.add_argument("--ombre-bin", required=True, type=Path, help="the folder with Ombre's programs")
    p.add_argument("--chain", type=Path, help="the test chain (tests/ombre_testnet.py), for what takes coins and blocks")
    p.add_argument("--browsers", nargs="*", help="browsers for the part `page` (default: Chrome or Chromium, and Firefox, on PATH)")
    p.add_argument("--show", action="store_true", help="show the windows of that part on the screen")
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
    if args.chain and not (args.chain / "chain.json").is_file():
        sys.exit(f"The test chain is not built in {args.chain}: run tests/run-tests.py chain first.")
    if args.browsers is None:
        found = [[path for name in names if (path := shutil.which(name))][:1] for names in (d.win.CHROMIUM, d.win.FIREFOX)]
        args.browsers = [path for paths in found for path in paths]
    elif missing := [name for name in args.browsers if not shutil.which(name)]:
        sys.exit(f"{missing[0]} is not a program that can run.")
    args.browsers = [shutil.which(name) for name in args.browsers]  # the wallet under test has another PATH
    shutil.rmtree(WORK, ignore_errors=True)
    WORK.mkdir(parents=True)
    anywhere.make_stand_in()
    net = offline.enter() if sys.platform == "linux" else None  # from here on this is another process
    checks = Checks(args, net)
    for part in args.only or PARTS:
        with section(part):
            getattr(checks, part)()
    with section("all that was seen"):
        checks.seen()
    return finish(WORK, args.keep)


if __name__ == "__main__":
    sys.exit(main())
