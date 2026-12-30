# The wallet under test, for checks that run on Linux, macOS and Windows alike: with Ombre's real programs, and with either
# a real browser or a stand-in for one. With the stand-in, this module does what the wallet's page would do. Standard
# library only.
#
#   wallet = Wallet(folder, programs)
#   page = wallet.start()                 the stand-in; or wallet.start("firefox"), which returns None
#   page.press("own", on=True); page.wait_for("running", "running")
#   wallet.rpc("ombred")("get_info")
#   page.press("quit"); wallet.ended()
import contextlib, hashlib, http.client, json, os, re, subprocess, sys, threading, time
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent.parent))
import build  # build.py
import computer as c
from computer import until
from desktop import Rpc

PROGRAM = Path("build/ombre-wallet-gui" + c.EXE)
STAND_IN = Path("build/stand-in" + c.EXE)
OMBRES = ("ombred", "ombre-wallet-rpc")  # the two programs that go on running
WRAPPED = c.MAC  # where nobody can count on reading the environment of a process: see Wallet.wrap


def make_stand_in() -> None:
    """Builds tests/stand-in, unless that is done. On Windows it is a program without a console, as browsers are."""
    if STAND_IN.is_file() and STAND_IN.stat().st_mtime > Path("tests/stand-in/main.go").stat().st_mtime:
        return
    flags = ["-ldflags", "-H=windowsgui"] if c.WINDOWS else []
    done = subprocess.run([build.find_go(), "build", *flags, "-o", str(STAND_IN), "./tests/stand-in"], env=build.go_env())
    if done.returncode:
        sys.exit("tests/stand-in cannot be built")


class Page:
    """What the wallet's page does: it brings the wallet the code of the start page, follows its state, and calls it."""

    def __init__(self, start: str):
        """`start` is the text of the start page, which the wallet gives to the browser."""
        self.address = re.search(r'action="http://([^/"]+)/enter"', start)[1]
        self.code = re.search(r'name="code" value="(\w+)"', start)[1]
        form = {"Origin": "null", "Sec-Fetch-Site": "cross-site", "Content-Type": "application/x-www-form-urlencoded"}
        status, headers, _ = self.ask("POST", "/enter", form, f"code={self.code}")
        if status != 200:
            raise RuntimeError(f"the wallet does not take the code: {status}")
        self.key = headers["Set-Cookie"].split(";")[0]
        self.own = {"Cookie": self.key, "Sec-Fetch-Site": "same-origin"}
        self.state, self.over = {}, ""  # what the wallet last said; "closed", "moved" or "lost" when its stream has ended
        self.stream = http.client.HTTPConnection(self.address, timeout=60)
        self.stream.request("GET", "/events", headers=self.own)
        self.lines = self.stream.getresponse()
        threading.Thread(target=self._follow, daemon=True).start()
        until(lambda: self.state, "state of the wallet")

    def _follow(self) -> None:
        event = ""
        with contextlib.suppress(OSError, ValueError, AttributeError, http.client.HTTPException):  # when the connection ends
            while line := self.lines.readline():
                match line.decode().rstrip("\n").partition(": "):
                    case "event", _, event:
                        pass
                    case "data", _, value if event == "end":
                        self.over = value
                    case "data", _, value:
                        self.state = json.loads(value)
        self.over = self.over or "lost"

    def ask(self, method: str, path: str, headers: dict, body: str = "") -> tuple[int, http.client.HTTPMessage, str]:
        connection = http.client.HTTPConnection(self.address, timeout=20)
        try:
            connection.request(method, path, body.encode(), {"Connection": "close"} | headers)
            answer = connection.getresponse()
            return answer.status, answer.headers, answer.read().decode()
        finally:
            connection.close()

    def press(self, button: str, **what) -> str:
        """Asks the wallet for what a button or a form of the page is for, such as "own" with on=True: the node on this
        computer (internal/app/app.go has them all). Returns what the wallet has against that."""
        headers = self.own | {"Origin": f"http://{self.address}", "Content-Type": "application/json"}
        status, _, answer = self.ask("POST", f"/call/{button}", headers, json.dumps(what))
        return json.loads(answer).get("problem", "") if status == 200 else f"status {status}"

    def phases(self) -> list[str]:
        """What ombred and ombre-wallet-rpc do: stopped, starting, running or stopping; missing, or "" at first."""
        return [p["phase"] for p in self.state["programs"][:2]]

    def wait_for(self, node: str, wallet: str, seconds: float = 90) -> None:
        end = time.monotonic() + seconds
        while self.phases() != [node, wallet]:
            if time.monotonic() > end or self.over:
                raise RuntimeError(f"no {node}, {wallet} but {self.state['programs']} {self.over}")
            time.sleep(0.02)

    def close(self) -> None:
        """The window is closed, and the browser runs on."""
        self.stream.sock.shutdown(2)


class Kin(threading.Thread):
    """Follows a wallet's processes from its start to its end: the first one, and all that they have started."""

    def __init__(self, first: int, mark: str):
        super().__init__(daemon=True)
        self.first, self.mark, self.over = first, mark, False
        self.known: dict[tuple[int, str], c.Process] = {}
        self.strange: set[str] = set()  # their sockets that have to do with other computers
        self.looks = self.lists = 0
        self.lock = threading.Lock()

    def run(self) -> None:
        while not self.over:
            self.look()
            if self.looks % 5 == 0:
                self.look_at_sockets()
            time.sleep(0.05)

    def look(self) -> list[c.Process]:
        """Those that run now."""
        with self.lock:
            now = c.processes()
            ours = {pid for pid, p in now.items() if p.key in self.known or pid == self.first or self.mark in p.command}
            while more := {pid for pid, p in now.items() if p.parent in ours} - ours:
                ours |= more
            ours.discard(os.getpid())
            self.known |= {now[pid].key: now[pid] for pid in ours}
            self.looks += 1
            return [now[pid] for pid in ours]

    def look_at_sockets(self) -> list[c.Socket]:
        names = {p.pid: p for p in self.look()}
        found = c.sockets(set(names)) if names else []
        self.strange |= {f"{names[s.pid].command[:60]}: {s.kind} {s.here} to {s.there}" for s in found if not s.stays}
        self.lists += 1
        return found

    def stop(self) -> None:
        self.over = True
        self.join()


class Wallet:
    """The wallet, started --offline on the testnet, with a folder of its own. It can be started there several times."""

    running: list[Wallet] = []

    def __init__(self, work: Path, programs: Path):
        self.work, self.programs = work.resolve(), programs.resolve()
        (self.work / "home").mkdir(parents=True)
        self.home = self.work / "Ombre Wället"  # names that need care: a space, and a letter that is not in ASCII
        self.folder = self.home / "testnet"
        self.given = self.wrap() if WRAPPED else self.programs  # the folder that the wallet is told
        self.starts = 0
        self.secrets: set[str] = set()  # all that no command line and no log may have
        self.kin: list[Kin] = []
        self.shown: Page | None = None  # the last one

    def wrap(self) -> Path:
        """Scripts in place of Ombre's programs: each notes the login that it is given, and becomes the program."""
        folder = self.work / "programs"
        folder.mkdir()
        for name in (*OMBRES, "ombre-wallet-cli"):
            note = f"[ -z \"$RPC_LOGIN\" ] || printf %s \"$RPC_LOGIN\" > '{self.work / name}.login'"
            (folder / name).write_text(f"#!/bin/sh\n{note}\nexec '{self.programs / name}' \"$@\"\n")
            (folder / name).chmod(0o700)
        return folder

    def command(self, *options: str) -> list[str]:
        return [str(PROGRAM.resolve()), "--network", "testnet", "--offline", "--programs", str(self.given), "--folder", str(self.home), *options]

    def start(self, browser: str = "", helper: str = "", options: tuple[str, ...] = ()) -> Page | None:
        """Starts the wallet with a browser, or with the stand-in, and then returns the page. For `helper` see tests/stand-in."""
        self.starts += 1
        self.helper = helper
        self.browser = browser or str(STAND_IN.resolve())
        self.stage = self.work / f"start-{self.starts}"  # where the stand-in writes
        self.stage.mkdir()
        self.log_before = len(self.log())
        with open(self.stage / "output.txt", "w") as output:
            self.process = subprocess.Popen(
                self.command("--browser", self.browser, *options), env=self.environment(), stdin=subprocess.DEVNULL, stdout=output, stderr=output
            )
        if self not in Wallet.running:
            Wallet.running.append(self)
        self.kin.append(Kin(self.process.pid, str(self.home)))
        self.kin[-1].start()
        return None if browser else self.page()

    def environment(self) -> dict[str, str]:
        """Browsers on Linux get a home folder of their own; those on macOS and Windows need the real one."""
        env = {name: value for name, value in os.environ.items() if name != "RPC_LOGIN"}
        if sys.platform == "linux":
            env = {name: value for name, value in env.items() if name not in ("XDG_CACHE_HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME")}
            env.setdefault("XAUTHORITY", str(Path.home() / ".Xauthority"))
            env["HOME"] = str(self.work / "home")
        return env | {"STAND_IN": str(self.stage), "HELPER": self.helper}

    def again(self) -> tuple[int, str]:
        """Starts the wallet once more, while it runs. Returns the exit code and what it said."""
        command = self.command("--browser", self.browser)
        done = subprocess.run(command, env=self.environment(), stdin=subprocess.DEVNULL, capture_output=True, encoding="utf-8", timeout=90)
        return done.returncode, done.stdout + done.stderr

    def started(self, number: int = 1) -> dict:
        """The process and the options of a start of the stand-in."""

        def read():
            if self.process.poll() is not None:
                raise RuntimeError(f"the wallet has ended, code {self.process.returncode}: {self.output()}")
            try:
                return json.loads((self.stage / f"start-{number}.json").read_text())
            except (OSError, ValueError):
                return None  # it is not there, or not complete

        return until(read, f"start {number} of the browser", 60)

    def page(self, number: int = 1) -> Page:
        """The page of a start of the stand-in."""
        self.started(number)
        self.shown = page = Page((self.profile / "start.html").read_text())
        self.secrets |= {page.code, page.key.partition("=")[2], self.knock()}
        return page

    @property
    def profile(self) -> Path:
        """The browser's profile folder."""
        if c.WINDOWS:
            caches = Path(os.environ["LOCALAPPDATA"])
        else:
            caches = Path.home() / "Library/Caches" if c.MAC else self.work / "home/.cache"
        return caches / "ombre-wallet-gui" / f"window-{hashlib.sha256(str(self.folder).encode()).hexdigest()[:12]}"

    def output(self) -> str:
        return (self.stage / "output.txt").read_text(errors="replace")

    def log(self, name: str = "wallet") -> str:
        file = self.folder / f"logs/{name}.log"
        return file.read_text(errors="replace") if file.is_file() else ""

    def knock(self) -> str:
        """The secret with which another start of the wallet asks for a window."""
        return json.loads((self.folder / "run/wallet.json").read_text())["secret"]

    def processes(self) -> list[c.Process]:
        return self.kin[-1].look()

    def guard(self) -> c.Process:
        ours = lambda p: p.parent == self.process.pid and p.command.endswith(" guard")
        return until(lambda: next(filter(ours, self.processes()), None), "second process of the wallet", 10)

    def ombres(self) -> dict[str, c.Process]:
        """Ombre's programs that run, by name."""
        names = {name: str(self.programs / (name + c.EXE)) for name in OMBRES}
        return {name: p for p in self.processes() for name, path in names.items() if path in p.command and "--rpc-bind-port" in p.command}

    def ombre(self, name: str) -> c.Process:
        """One of Ombre's programs that is known to run. The system may need a moment to say what a new process is."""
        return until(lambda: self.ombres().get(name), f"process of {name}", 10)

    def rpc(self, name: str) -> Rpc:
        """Calls to one of the programs, with the login that the wallet has given it."""
        p = self.ombre(name)
        login = Path(f"{self.work / name}.login").read_text() if WRAPPED else c.environment(p.pid, "RPC_LOGIN")
        self.secrets.add(login.partition(":")[2])
        return Rpc(int(re.search(r"--rpc-bind-port (\d+)", p.command)[1]), login)

    def run_programs(self, page: Page) -> tuple[Rpc, Rpc]:
        """Switches the node on this computer on, unless it is, and waits until both programs run. The wallet program starts
        by itself."""
        until(lambda: page.phases()[0] not in ("", "missing"), "node that can be started")
        if problem := page.press("own", on=True):
            raise RuntimeError(problem)
        page.wait_for("running", "running")
        return self.rpc("ombred"), self.rpc("ombre-wallet-rpc")

    def ended(self, seconds: float = 60) -> tuple[int | None, float, list[c.Process]]:
        """Waits until the wallet and all that belongs to it have ended. Returns its exit code, or None if it did not end,
        how long that took, and the processes that were left. Those are ended by force: what comes next begins afresh."""
        begun = time.monotonic()
        while (left := self.processes()) and time.monotonic() - begun < seconds:
            self.process.poll()
            time.sleep(0.02)
        code, took = self.process.poll(), time.monotonic() - begun
        for p in left:
            c.end(p)
        self.kin[-1].stop()
        self.process.wait()
        if self in Wallet.running:
            Wallet.running.remove(self)
        return self.process.returncode if not left else code, took, left

    def end(self) -> None:
        """Ends what a part of a check that stopped has left behind."""
        self.process.kill()
        self.ended(30)
