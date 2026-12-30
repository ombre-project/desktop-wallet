# What the checks of Ombre's desktop wallet share: the wallet under test, its processes, their connections and command
# lines, calls to Ombre's programs, and how a check tells its results. Standard library only; for Linux, whose /proc it
# reads.
import contextlib, hashlib, http.client, ipaddress, json, os, re, secrets, shutil, signal, subprocess, sys, threading, time
from dataclasses import dataclass
from pathlib import Path

import window as win

WALLET = Path("build/ombre-wallet-gui")
OMBRES = ("ombred", "ombre-wallet-rpc")  # the two programs that go on running

# ---------------------------------------------------------------------------------------- results
results: list[tuple[str, str]] = []


def check(ok, name: str, detail: str = "") -> bool:
    results.append(("PASS" if ok else "FAIL", name))
    print(f"{'PASS' if ok else 'FAIL'} {name}" + ("" if ok or not detail else f": {detail}"), flush=True)
    return bool(ok)


def skip(name: str, why: str) -> None:
    results.append(("SKIP", name))
    print(f"SKIP {name}: {why}", flush=True)


def say(text: str) -> None:
    print(f"{time.strftime('%H:%M:%S')} {text}", flush=True)


@contextlib.contextmanager
def section(name: str):
    """A part of a check. Something in it that does not work, such as a button that is not there, is a failed check, and
    the other parts go on."""
    say(name)
    try:
        yield
    except Exception as error:
        check(False, f"{name}: this part stopped", f"{type(error).__name__}: {error}")
    finally:
        for app in list(App.running):
            app.end()


def finish(work: Path, keep: bool) -> int:
    """Says how it went, and returns the exit code."""
    failed = [name for result, name in results if result == "FAIL"]
    skipped = sum(result == "SKIP" for result, _ in results)
    print()
    if failed:
        print(f"{len(failed)} OF {len(results)} CHECKS FAILED; the logs are in {work}")
        return 1
    print(f"ALL {len(results) - skipped} CHECKS PASSED" + (f", {skipped} SKIPPED" if skipped else ""))
    if not keep:
        shutil.rmtree(work, ignore_errors=True)
    return 0


def until(true, what: str, seconds: float = 30):
    """Waits until a function returns something true, and returns that."""
    end = time.monotonic() + seconds
    while not (value := true()):
        if time.monotonic() > end:
            raise RuntimeError(f"after {seconds:g} s: no {what}")
        time.sleep(0.02)
    return value


# ---------------------------------------------------------------------------------------- processes
@dataclass(frozen=True, slots=True)
class Process:
    pid: int
    parent: int
    session: int
    command: tuple[str, ...]

    @property
    def name(self) -> str:
        return Path(self.command[0]).name if self.command else "?"

    def environment(self) -> dict[str, str]:
        data = Path(f"/proc/{self.pid}/environ").read_bytes().decode(errors="replace")
        return dict(line.split("=", 1) for line in data.split("\0") if "=" in line)

    def sockets(self) -> set[str]:
        """The numbers of its sockets, as /proc/net has them."""
        found = set()
        try:
            for entry in os.scandir(f"/proc/{self.pid}/fd"):
                with contextlib.suppress(OSError):
                    if (link := os.readlink(entry.path)).startswith("socket:["):
                        found.add(link[8:-1])
        except OSError:
            pass  # it has ended, or it is one of the browser's closed-off helpers, which can open no socket
        return found


def table() -> dict[int, Process]:
    """All processes of this account that have not ended."""
    found = {}
    for entry in os.scandir("/proc"):
        if entry.name.isdigit():
            with contextlib.suppress(OSError, IndexError, ValueError):
                status = Path(entry.path, "status").read_text()
                if int(re.search(r"^Uid:\t(\d+)", status, re.M)[1]) != os.getuid():
                    continue
                state, parent, _, session = Path(entry.path, "stat").read_text().rsplit(")", 1)[1].split()[:4]
                if state not in "ZX":
                    command = Path(entry.path, "cmdline").read_bytes().decode(errors="replace").rstrip("\0").split("\0")
                    found[int(entry.name)] = Process(int(entry.name), int(parent), int(session), tuple(command))
    return found


@dataclass(frozen=True, slots=True)
class Socket:
    kind: str  # tcp, udp, tcp6, ...
    here: str  # an address and a port, or ""
    there: str
    listens: bool
    number: str

    @property
    def stays(self) -> bool:
        """Whether it has to do with this computer only."""
        return all(address.startswith(("127.", "[::1]", "[::ffff:127.0.0.1]")) for address in (self.here, self.there) if address)


def _address(text: str) -> str:
    """An address of /proc/net with its port, or "" for none."""
    data, port = text.split(":")
    if set(data + port) == {"0"}:
        return ""
    raw = b"".join(int(data[i : i + 8], 16).to_bytes(4, sys.byteorder) for i in range(0, len(data), 8))
    address = ipaddress.ip_address(raw)
    return f"{address}:{int(port, 16)}" if len(raw) == 4 else f"[{address}]:{int(port, 16)}"


def sockets() -> list[Socket]:
    """The internet sockets of this account."""
    found = []
    for kind in ("tcp", "tcp6", "udp", "udp6"):
        with contextlib.suppress(OSError):
            for line in Path("/proc/net", kind).read_text().splitlines()[1:]:
                f = line.split()
                if f[7] == str(os.getuid()):
                    found.append(Socket(kind, _address(f[1]), _address(f[2]), f[3] == "0A", f[9]))
    return found


class Watch(threading.Thread):
    """Looks at an app's processes again and again, from its start to its end."""

    def __init__(self, app: App):
        super().__init__(daemon=True)
        self.app, self.over = app, False
        self.looks = 0
        self.commands: set[tuple[str, ...]] = set()  # every command line of this account
        self.strange: set[str] = set()  # sockets that have to do with other computers

    def run(self) -> None:
        while not self.over:
            self.look()
            time.sleep(0.02)

    def look(self) -> None:
        odd = [s for s in sockets() if not s.stays]
        self.commands.update(p.command for p in table().values())
        if odd:
            mine = {number: p.name for p in self.app.processes() for number in p.sockets()}
            self.strange.update(f"{mine[s.number]}: {s.kind} {s.here} to {s.there}" for s in odd if s.number in mine)
        self.looks += 1

    def stop(self) -> None:
        self.over = True
        self.join()


# ---------------------------------------------------------------------------------------- calls to Ombre's programs
class Rpc:
    """One of the wallet's programs. Its server ties a login to the connection, so this keeps one."""

    def __init__(self, port: int, login: str):
        self.port, (self.user, self.password) = port, login.split(":", 1)
        self.connection, self.challenge, self.count = None, {}, 0

    def _send(self, body: bytes, headers: dict) -> tuple[int, str, bytes]:
        self.connection.request("POST", "/json_rpc", body, {"Content-Type": "application/json", **headers})
        answer = self.connection.getresponse()
        return answer.status, ", ".join(answer.headers.get_all("WWW-authenticate") or []), answer.read()

    def __call__(self, method: str, timeout: float = 120, **params):
        body = json.dumps({"jsonrpc": "2.0", "id": "0", "method": method, "params": params}).encode()
        if self.connection is None:
            self.connection, self.count = http.client.HTTPConnection("127.0.0.1", self.port, timeout=timeout), 0
            _, challenge, _ = self._send(body, {})
            self.challenge = dict(re.findall(r'(\w+)="?([^",]+)"?', challenge.split("Digest", 2)[1]))
        self.count += 1
        md5 = lambda *parts: hashlib.md5(":".join(parts).encode()).hexdigest()
        realm, nonce, count, own = self.challenge["realm"], self.challenge["nonce"], f"{self.count:08x}", secrets.token_hex(8)
        proof = md5(md5(self.user, realm, self.password), nonce, count, own, "auth", md5("POST", "/json_rpc"))
        login = f'Digest username="{self.user}", realm="{realm}", nonce="{nonce}", uri="/json_rpc", algorithm=MD5, qop=auth, nc={count}, cnonce="{own}", response="{proof}"'
        status, _, data = self._send(body, {"Authorization": login})
        if status != 200:
            raise RuntimeError(f"{method}: status {status}")
        answer = json.loads(data)
        if "error" in answer:
            raise RuntimeError(f"{method}: {answer['error']['message']}")
        return answer["result"]


# ---------------------------------------------------------------------------------------- the wallet under test
class App:
    """The wallet, started --offline, in a home folder of its own or in that of another one. It can be started several
    times there."""

    running: list[App] = []

    def __init__(self, work: Path, programs: Path, browser: str, show: bool = False, network: str = "testnet", home: Path | None = None):
        self.work, self.programs, self.program, self.show, self.network = work.resolve(), programs, browser, show, network
        self.home = home or self.work / "home"
        self.folder = self.home / ".local/share/ombre-wallet-gui" / network
        self.work.mkdir(parents=True)
        self.home.mkdir(exist_ok=True)
        self.mark = f"OMBRE_CHECK_{secrets.token_hex(8)}"  # in the environment of all processes that belong to this wallet
        self.starts = 0
        self.secrets: set[str] = set()  # all that no command line and no log may have
        self.watches: list[Watch] = []

    def environment(self) -> dict[str, str]:
        env = {name: value for name, value in os.environ.items() if not name.startswith("XDG_") and name != "RPC_LOGIN"}
        return env | {"HOME": str(self.home), self.mark: "1"}

    def command(self, *options: str) -> list[str]:
        return [str(WALLET.resolve()), "--network", self.network, "--offline", "--programs", str(self.programs), *options]

    def start(self, *options: str, reach: str = "") -> win.Window:
        """Starts the wallet and returns its window, which also reaches the address `reach`."""
        self.launch(*options, reach=reach)
        return self.open()

    def launch(self, *options: str, reach: str = "") -> None:
        self.starts += 1
        self.browser = win.Browser(self.program, self.work / f"browser-{self.starts}", self.show)
        if reach:
            (self.browser.folder / "reach").write_text(reach)
        self.output = self.work / f"output-{self.starts}.txt"
        with open(self.output, "w") as output:
            self.process = subprocess.Popen(
                self.command("--browser", str(self.browser.script), *options),
                env=self.environment(),
                stdin=subprocess.DEVNULL,
                stdout=output,
                stderr=subprocess.STDOUT,
            )
        App.running.append(self)
        self.watches.append(Watch(self))
        self.watches[-1].start()

    def open(self) -> win.Window:
        self.browser.connect(lambda: self.process.poll() is None)
        window = self.browser.window(1)
        self.secrets |= {self.browser.code(), self.knock()}
        return window

    def knock(self) -> str:
        """The secret with which another start of the wallet asks for a window."""
        return json.loads((self.folder / "run/wallet.json").read_text())["secret"]

    @property
    def profile(self) -> Path:
        """The browser's profile folder."""
        [folder] = (self.home / ".cache/ombre-wallet-gui").iterdir()
        return folder

    @property
    def address(self) -> str:
        return json.loads((self.folder / "run/wallet.json").read_text())["address"]

    def log(self) -> str:
        return (self.folder / "logs/wallet.log").read_text()

    def processes(self) -> list[Process]:
        """All processes that belong to this wallet: they have its mark, or its folder in their command line."""
        found = []
        for p in table().values():
            if p.pid != os.getpid():
                marked = any(str(self.work) in part for part in p.command)
                with contextlib.suppress(OSError, ValueError):
                    marked = marked or self.mark in p.environment()
                if marked:
                    found.append(p)
        return found

    def guard(self) -> Process:
        [guard] = [p for p in self.processes() if p.command[1:] == ("guard",)]
        return guard

    def ombres(self) -> dict[str, Process]:
        """Ombre's programs that run, by name."""
        return {p.name: p for p in self.processes() if p.name in OMBRES}

    def rpc(self, name: str) -> Rpc:
        """Calls to one of the programs, with the login that the wallet has given it."""
        p = self.ombres()[name]
        login = p.environment()["RPC_LOGIN"]
        self.secrets.add(login.split(":")[1])
        return Rpc(int(p.command[p.command.index("--rpc-bind-port") + 1]), login)

    def run_programs(self, window: win.Window) -> tuple[Rpc, Rpc]:
        """Has the node on this computer started with the page's button, unless it is on, and waits until both programs run.
        The wallet program starts by itself."""
        window.wait(f"!!{window._find('Stop it', '')} || !!{window._find('Start it', '')}", "button that switches the node on or off")
        if window.can_press("Start it"):
            window.click("Start it")
        self.wait_phases(window, "Running", "Running")
        return self.rpc("ombred"), self.rpc("ombre-wallet-rpc")

    def phases(self, window: win.Window) -> list[str]:
        """What the page says of Ombre's three programs. That part of it may be folded away."""
        return window.run("[...document.querySelectorAll('.programs .phase')].map(e => e.textContent)")

    def wait_phases(self, window: win.Window, node: str, wallet: str, seconds: float = 60) -> None:
        window.wait(
            f"[...document.querySelectorAll('.programs .phase')].slice(0, 2).map(e => e.textContent).join() === {json.dumps(f'{node},{wallet}')}",
            f"{node}, {wallet}",
            seconds,
        )

    def ended(self, seconds: float = 60) -> tuple[int | None, float, list[Process]]:
        """Waits until the wallet and all that belongs to it have ended. Returns its exit code, or None if it still runs,
        how long that took, and the processes that are left."""
        begun = time.monotonic()
        code = None
        with contextlib.suppress(subprocess.TimeoutExpired):
            code = self.process.wait(seconds)
        while (left := self.processes()) and time.monotonic() - begun < seconds:
            time.sleep(0.02)
        took = time.monotonic() - begun
        self.watches[-1].stop()
        with contextlib.suppress(OSError, AttributeError):
            self.browser.close()
        if code is not None and not left:
            App.running.remove(self)
        return code, took, left

    def end(self) -> None:
        """Ends what a part of a check that stopped has left behind."""
        with contextlib.suppress(ProcessLookupError):
            self.process.send_signal(signal.SIGTERM)
        code, _, left = self.ended(30)
        if code is None or left:
            for p in [*left, *self.processes()]:
                with contextlib.suppress(ProcessLookupError):
                    os.kill(p.pid, signal.SIGKILL)
            self.process.wait()
            App.running.remove(self)
