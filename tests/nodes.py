# Nodes that the wallet under test can ask, for the checks: stand-ins that say what a check wants, Ombre's real node as if it
# were somebody else's, and a proxy as Tor is one. All of them are on 127.0.0.1. Standard library only; for Linux, macOS and
# Windows.
import contextlib, http.server, json, socket, socketserver, subprocess, threading, time, urllib.request
from pathlib import Path

import computer as c
import ombre_testnet as tn

BLOCK_0 = {  # of Ombre's networks, and of another coin
    "mainnet": "2332d5cb4390d0b05b54181b2ee43784092ec963cb417d5c291df69e68832a26",
    "testnet": "d482cf7fd283590e41da304e6b5c539be31449a59e1c8dcdbf44287eb87f0a1b",
    "monero": "418015bb9ae982a1975da7d79277c2705727a56894ba0fb246adaabb1f4632e3",
}


def _gone(port: int) -> None:
    """Waits until the system refuses connections to a port that nobody serves any more. A program that another thread of the
    check starts at this moment, such as ps, has a copy of the socket until it runs. As long as there is one, connections are
    accepted, and then break off."""
    while not c.WINDOWS:  # there, programs get no such copies
        with socket.socket() as s:
            if s.connect_ex(("127.0.0.1", port)):
                return
        time.sleep(0.01)


class StandIn:
    """Says that it is a node of the testnet, with all blocks; or what `info` says. It notes what it is asked, and when."""

    def __init__(self, first: str = "testnet", **info):
        self.info = {"nettype": "testnet", "status": "OK", "height": 5000, "target_height": 0, "synchronized": True} | info
        self.first, self.status = first, 200
        self.asked: list[tuple[float, str]] = []
        self.port, self.server = tn.free_port(), None
        self.start()

    @property
    def url(self) -> str:
        return f"http://127.0.0.1:{self.port}"

    def start(self) -> None:
        outer = self

        class Handler(http.server.BaseHTTPRequestHandler):  # each connection ends with its answer
            def do_POST(self) -> None:
                body = self.rfile.read(int(self.headers["Content-Length"]))
                method = json.loads(body)["method"] if self.path == "/json_rpc" else self.path
                outer.asked.append((time.monotonic(), method))
                result = {"get_info": outer.info, "on_get_block_hash": BLOCK_0[outer.first]}.get(method)
                status = outer.status if result is not None else 404
                answer = json.dumps({"id": "0", "jsonrpc": "2.0", "result": result}).encode()
                self.send_response(status)
                self.send_header("Content-Length", str(len(answer)))
                self.end_headers()
                self.wfile.write(answer)

            def log_message(self, *_) -> None:
                pass

        self.server = _Server(("127.0.0.1", self.port), Handler)
        threading.Thread(target=self.server.serve_forever, args=(0.05,), daemon=True).start()

    def stop(self) -> None:
        """Nobody listens there any more, until start()."""
        if self.server:
            self.server.shutdown()
            self.server.server_close()
            self.server = None
            _gone(self.port)

    def since(self, moment: float) -> list[str]:
        return [method for at, method in self.asked if at >= moment]


class _Server(http.server.ThreadingHTTPServer):
    daemon_threads = True

    def handle_error(self, *_) -> None:
        pass  # somebody has hung up


class Ombred(tn.Daemon):
    """Ombre's real node on the testnet, as if it were somebody else's. It answers wallets at `address`, as nodes for the
    public do (restricted), and this check at `url`. If it is `online`, other nodes can connect to it at `peer`. It can be
    started several times."""

    def __init__(self, programs: Path, work: Path, *options: str, online: bool = False, chain: Path | None = None):
        super().__init__(programs, work / "data", work / "output.txt")
        work.mkdir(parents=True)
        if chain:
            tn.copy_chain(chain, work / "data")
        public, other = tn.free_port(), tn.free_port()
        self.address, self.peer = f"http://127.0.0.1:{public}", f"127.0.0.1:{other}"
        self.cmd = [programs / f"ombred{c.EXE}", "--testnet", "--non-interactive", "--no-zmq", "--rpc-ssl", "disabled"]
        self.cmd += ["--data-dir", (work / "data").resolve(), "--log-file", (work / "ombred.log").resolve(), "--log-level", "0"]
        self.cmd += ["--rpc-bind-ip", "127.0.0.1", "--rpc-bind-port", str(self.port)]
        self.cmd += ["--rpc-restricted-bind-ip", "127.0.0.1", "--rpc-restricted-bind-port", str(public)]
        self.cmd += ["--p2p-bind-ip", "127.0.0.1", "--p2p-bind-port", str(other), "--igd", "disabled", "--check-updates", "disabled"]
        self.cmd += [*(() if online else ("--offline",)), *options]

    def shown(self) -> int:
        """How many payments wait for a block, as it tells the public. A new one is not among them for a moment, and is in no
        block then: the node keeps it back, so that nobody can tell where it comes from."""
        with urllib.request.urlopen(f"{self.address}/get_info", timeout=20) as answer:
            return json.load(answer)["tx_pool_size"]

    def __exit__(self, *_) -> None:
        with contextlib.suppress(OSError):  # so it ends well on Windows too, where a signal ends it at once
            request = urllib.request.Request(f"http://{self.url}/stop_daemon", b"{}", {"Content-Type": "application/json"})
            urllib.request.urlopen(request, timeout=20).close()
        with contextlib.suppress(subprocess.TimeoutExpired):
            self.process.wait(timeout=60)
            return
        self.process.kill()
        self.process.wait()


class Socks:
    """A SOCKS5 proxy (RFC 1928) that connects to one address, whatever it is asked for. It notes that."""

    def __init__(self, target: str):
        self.target, self.asked = target.removeprefix("http://"), []
        outer = self

        class Handler(socketserver.StreamRequestHandler):
            def handle(self) -> None:
                with contextlib.suppress(OSError, ValueError, IndexError):
                    outer.attend(self.rfile, self.connection)

        class Server(socketserver.ThreadingTCPServer):
            allow_reuse_address = daemon_threads = True

        self.server = Server(("127.0.0.1", tn.free_port()), Handler)
        self.address = "127.0.0.1:%d" % self.server.server_address[1]
        threading.Thread(target=self.server.serve_forever, args=(0.05,), daemon=True).start()

    def attend(self, said, wallet: socket.socket) -> None:
        said.read(said.read(2)[1])  # the ways to log in that it can choose from
        wallet.sendall(b"\x05\x00")
        kind = said.read(4)[3]
        host = said.read(said.read(1)[0]).decode() if kind == 3 else ".".join(map(str, said.read(4)))
        self.asked.append(f"{'name' if kind == 3 else 'number'} {host}:{int.from_bytes(said.read(2))}")
        host, port = self.target.split(":")
        with socket.create_connection((host, int(port)), 10) as node:
            wallet.sendall(b"\x05\x00\x00\x01" + bytes(6))

            def back() -> None:
                with contextlib.suppress(OSError):
                    while data := node.recv(1 << 16):
                        wallet.sendall(data)
                    wallet.shutdown(socket.SHUT_WR)

            threading.Thread(target=back, daemon=True).start()
            while data := said.read1(1 << 16):
                node.sendall(data)

    def stop(self) -> None:
        self.server.shutdown()
        self.server.server_close()
        _gone(self.server.server_address[1])
