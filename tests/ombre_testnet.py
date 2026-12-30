#!/usr/bin/env python3.15
# /// script
# requires-python = ">=3.15"
# dependencies = []
# ///
# The private Ombre testnet that the desktop wallet's checks run on. Standard library only; needs Python 3.15 or newer.
# The checks import it; run on its own, it builds the chain. The web wallet's tests/ombre/ombre_testnet.py builds the same
# one in the same way.
#
# The chain (build/testnet-chain, made once by build_chain, then copied by every check):
#   block 1       the synthetic testnet claims block of Ombre's utils/ombre/block1.py: 9,004 outputs whose transaction hash
#                 is testnet's BLOCK1_CLAIMS_TX_HASH, mined through ombred's calc_pow RPC. Four of the claims belong to
#                 test wallets whose private keys are public (block1.py's synthetic_testnet_keys)
#   blocks 2-21   empty, paid to an address nobody can spend from (made of block1.py's filler point) and mined with
#                 ombred's --fixed-difficulty 1, where any nonce does
# chain.json records block 1, the last block, the test wallets and that address. It takes Ombre's programs from
# <Ombre source>/build/release/bin and block1.py from <Ombre source>.
#
# Daemon starts ombred, testnet, offline, with --fixed-difficulty 1, on free ports of 127.0.0.1 only. It stops when its
# `with` block ends.
#
# Build the chain on its own, from the desktop wallet's source folder:
#   python3.15 tests/ombre_testnet.py --ombre <Ombre source folder>
import sys

if sys.version_info < (3, 15):
    sys.exit(f"This script needs Python 3.15 or newer; this is Python {sys.version.split()[0]}.")

import argparse, importlib.util, json, random, shutil, socket, subprocess, time, urllib.request
from pathlib import Path

CHAIN = Path("build/testnet-chain")
MORE_BLOCKS = 20


given: set[int] = set()  # the ports of free_port() so far


def free_port() -> int:
    """A free port of 127.0.0.1, another one every time. It is below those that Linux gives to outgoing connections
    (32768 and up): one of them could take it before the program that it is for."""
    for port in random.sample(range(21_000, 29_000), 1_000):
        with socket.socket() as s:
            if sys.platform != "win32":  # a program that another thread is starting may keep a copy for a moment: that does no harm then
                s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
            try:
                s.bind(("127.0.0.1", port))
            except OSError:
                continue
        if port not in given:
            given.add(port)
            return port
    raise RuntimeError("no free port between 21000 and 29000")


def load_block1(ombre: Path):
    spec = importlib.util.spec_from_file_location("block1", ombre / "utils" / "ombre" / "block1.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


class Daemon:
    """ombred, testnet, offline, --fixed-difficulty 1, on the daemon folder `data`, with its output in the file `log`. It
    stays in the test's process group, so a runner that stops the test stops it too."""

    def __init__(self, ombre_bin: Path, data: Path, log: Path):
        self.port, p2p = free_port(), free_port()
        self.url, self.log = f"127.0.0.1:{self.port}", log
        self.cmd = [ombre_bin / "ombred", "--testnet", "--offline", "--non-interactive", "--fixed-difficulty", "1", "--no-zmq"]
        self.cmd += ["--data-dir", data.resolve(), "--rpc-bind-ip", "127.0.0.1", "--rpc-bind-port", str(self.port)]
        self.cmd += ["--p2p-bind-ip", "127.0.0.1", "--p2p-bind-port", str(p2p), "--igd", "disabled", "--log-level", "0"]

    def __enter__(self):
        self.log.parent.mkdir(parents=True, exist_ok=True)
        with open(self.log, "w") as output:
            self.process = subprocess.Popen(self.cmd, stdin=subprocess.DEVNULL, stdout=output, stderr=subprocess.STDOUT)
        end = time.monotonic() + 300
        while True:
            try:
                self.rpc("get_info", timeout=10)
                return self
            except Exception:
                if self.process.poll() is not None or time.monotonic() > end:
                    self.__exit__()
                    raise RuntimeError(f"ombred does not run: see {self.log}") from None
                time.sleep(0.2)

    def __exit__(self, *_):
        self.process.terminate()
        try:
            self.process.wait(timeout=60)
        except subprocess.TimeoutExpired:
            self.process.kill()
            self.process.wait()

    def rpc(self, method: str, params=None, timeout: float = 600):
        body = json.dumps({"jsonrpc": "2.0", "id": "0", "method": method, "params": params or {}}).encode()
        request = urllib.request.Request(f"http://{self.url}/json_rpc", body, {"Content-Type": "application/json"})
        with urllib.request.urlopen(request, timeout=timeout) as answer:
            reply = json.load(answer)
        if "error" in reply:
            raise RuntimeError(f"{method}: {reply['error']}")
        return reply["result"]

    def mine(self, blocks: int, address: str) -> None:
        """Adds blocks that pay `address`; under --fixed-difficulty 1 the template's own nonce does."""
        for _ in range(blocks):
            template = self.rpc("get_block_template", {"wallet_address": address, "reserve_size": 0})
            if self.rpc("submit_block", [template["blocktemplate_blob"]]).get("status") != "OK":
                raise RuntimeError(f"the daemon refused block {template['height']}")


def build_chain(ombre: Path, ombre_bin: Path, chain: Path = CHAIN, say=print) -> dict:
    """Builds the test chain in `chain` and returns its record, chain.json."""
    record_path = chain / "chain.json"
    if record_path.is_file():
        return json.loads(record_path.read_text())
    shutil.rmtree(chain, ignore_errors=True)  # a run that was stopped half way
    chain.mkdir(parents=True)
    block1 = load_block1(ombre)
    wallets = block1.synthetic_testnet_keys()
    filler = block1.pt_encode(block1.synthetic_filler_point())
    burn = block1.address(block1.network_config("testnet")["standard"], filler, filler)
    started = time.monotonic()
    with Daemon(ombre_bin, chain / "daemon", chain / "ombred.log") as daemon:
        claims = block1.claims_transaction(block1.synthetic_testnet_manifest(), "testnet")
        say(f"claims transaction {claims['hash'].hex()}, {time.monotonic() - started:.0f} s")
        blob, _ = block1.mine(daemon.url, claims, wallets[0]["address"], int(time.time()) - 3600)
        if daemon.rpc("submit_block", [blob.hex()]).get("status") != "OK":
            raise RuntimeError("the daemon refused block 1")
        first = daemon.rpc("get_block_header_by_height", {"height": 1})["block_header"]
        say(f"block 1 {first['hash']}, claims transaction {first['miner_tx_hash']}, {time.monotonic() - started:.0f} s")
        daemon.mine(MORE_BLOCKS, burn)
        last = daemon.rpc("get_last_block_header")["block_header"]
    record = {
        "network": "testnet",
        "height": last["height"] + 1,
        "last_hash": last["hash"],
        "wallets": wallets,
        "burn_address": burn,
        "block1": {"hash": first["hash"], "claims_tx_hash": first["miner_tx_hash"], "claims_total": claims["total"]},
    }
    record_path.write_text(json.dumps(record, indent=1))
    return record


def copy_chain(chain: Path, folder: Path) -> None:
    """Puts a copy of the chain into `folder`, as a node's folder."""
    shutil.copytree(chain / "daemon", folder, dirs_exist_ok=True, ignore=shutil.ignore_patterns("*.log"))


def main() -> int:
    p = argparse.ArgumentParser(description="Builds the private Ombre testnet that the desktop wallet's checks run on.")
    p.add_argument("--ombre", required=True, help="Ombre's source folder, with its programs in build/release/bin")
    p.add_argument("--ombre-bin", help="Ombre's programs (default <Ombre source>/build/release/bin)")
    p.add_argument("--chain", default=str(CHAIN), help=f"folder for the chain (default {CHAIN})")
    args = p.parse_args()
    ombre = Path(args.ombre).expanduser()
    ombre_bin = Path(args.ombre_bin).expanduser() if args.ombre_bin else ombre / "build" / "release" / "bin"
    if not (ombre / "utils" / "ombre" / "block1.py").is_file() or not (ombre_bin / "ombred").is_file():
        sys.exit(f"{ombre} is not an Ombre source folder with its programs built in {ombre_bin}")
    record = build_chain(ombre, ombre_bin, Path(args.chain), lambda text: print(text, flush=True))
    print(f"CHAIN READY: height {record['height']}, last block {record['last_hash']}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
