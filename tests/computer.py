# What the tests ask the system, on Linux, macOS and Windows: which processes run, what their environment is, which
# addresses they have open, which windows they show, and for a picture of the screen. Standard library only.
#
# On Linux and macOS the answers come from ps and lsof, which are the same there; on Windows from the system's own functions.
import contextlib, ipaddress, os, re, shutil, signal, socket, struct, subprocess, sys, time
from dataclasses import dataclass
from pathlib import Path

WINDOWS, MAC = sys.platform == "win32", sys.platform == "darwin"
EXE = ".exe" if WINDOWS else ""
KILL = 9  # SIGKILL. On Windows os.kill ends a process with any such number


@dataclass(frozen=True, slots=True)
class Process:
    pid: int
    parent: int
    begun: str  # when it was started
    command: str

    @property
    def key(self) -> tuple[int, str]:
        """This stays the same for as long as the process runs, and no other one ever has it. (Its parent can change.)"""
        return self.pid, self.begun


@dataclass(frozen=True, slots=True)
class Socket:
    pid: int
    kind: str  # tcp or udp
    here: str  # an address and a port, such as 127.0.0.1:25000 or [::1]:25000
    there: str  # or "" for none
    listens: bool

    @property
    def stays(self) -> bool:
        """Whether it has to do with this computer only."""
        return all(ipaddress.ip_address(a.rpartition(":")[0].strip("[]").partition("%")[0]).is_loopback for a in (self.here, self.there) if a)


def _run(*command: str) -> str:
    env = {name: value for name, value in os.environ.items() if name not in ("LC_ALL", "LANG", "LANGUAGE")}
    env |= {"LC_TIME": "C", "LC_CTYPE": "UTF-8" if MAC else "C.UTF-8", "TZ": "UTC"}
    done = subprocess.run(command, capture_output=True, encoding="utf-8", errors="replace", env=env, stdin=subprocess.DEVNULL, timeout=60)
    return done.stdout


# ---------------------------------------------------------------------------------------- Linux and macOS
if not WINDOWS:

    def _ps(columns: str, *options: str) -> list[str]:
        """What ps says, without a headline. (With one -o for all columns, macOS would take the second for the first one's title.)"""
        return _run("ps", "-ww", *options, *[part for column in columns.split() for part in ("-o", f"{column}=")]).splitlines()

    def _ended(stat: str) -> bool:
        """What ps says in its column `stat` of a process that has ended: Z until somebody collects it, and X in the moment in
        which that happens. With an l, only its first thread has ended, and others still run (on Linux)."""
        return stat[0] in "ZX" and "l" not in stat

    def processes() -> dict[int, Process]:
        """All processes of this account that have not ended."""
        found = {}
        for line in _ps("pid ppid stat lstart args", "-U", str(os.getuid())):
            if m := re.match(r"\s*(\d+)\s+(\d+)\s+(\S+)\s+(\w+ +\w+ +\d+ +[\d:]+ +\d+)(.*)", line):
                if not _ended(m[3]):
                    found[int(m[1])] = Process(int(m[1]), int(m[2]), m[4], m[5].strip())
        return found

    def environment(pid: int, name: str) -> str:
        """One variable of the environment that a process of this account was started with, or "". Not on macOS."""
        variables = Path(f"/proc/{pid}/environ").read_bytes().decode(errors="replace").split("\0")
        return dict(line.partition("=")[::2] for line in variables).get(name, "")

    def sockets(pids: set[int]) -> list[Socket]:
        """The internet sockets that these processes have open."""
        if not shutil.which("lsof"):  # Linux without it
            return _sockets(pids)
        found, pid, kind, name = [], 0, "", ""
        said = _run("lsof", "-nP", "-a", "-i", "-p", ",".join(map(str, pids)), "-F", "pfPnT")
        for line in [*said.splitlines(), "f"]:
            if line[:1] in "pf" and name:  # the lines before this one were about a socket
                here, _, there = name.partition("->")
                if not here.startswith("*:*"):
                    found.append(Socket(pid, kind.lower(), here.replace("*:", "0.0.0.0:"), there, state == "LISTEN"))
                name = ""
            match line[:1]:
                case "p":
                    pid = int(line[1:])
                case "f":
                    state = ""
                case "P":
                    kind = line[1:]
                case "n":
                    name = line[1:]
                case "T" if line.startswith("TST="):
                    state = line[4:]
        return found

    def _sockets(pids: set[int]) -> list[Socket]:
        import desktop

        owners = {number: pid for pid in pids for number in desktop.Process(pid, 0, 0, ()).sockets()}
        return [Socket(owners[s.number], s.kind[:3], s.here, s.there, s.listens) for s in desktop.sockets() if s.number in owners and (s.here or s.there)]

    class Group:
        """A program that is started, and with it all that it starts, in a session of its own."""

        def __init__(self, command: list, **more):
            self.process = subprocess.Popen(command, start_new_session=True, **more)
            self.largest = 0.0  # what the largest of its processes had in memory, in MB, once it has been collected

        def _signal(self, number: int) -> None:
            with contextlib.suppress(ProcessLookupError, PermissionError):
                os.killpg(self.process.pid, number)

        def ask(self) -> None:
            self._signal(signal.SIGTERM)

        def kill(self) -> None:
            self._signal(signal.SIGKILL)

        def runs(self) -> bool:
            """Whether something of it still runs."""
            found = [line.split() for line in _ps("pgid stat", "-ax")]
            return any(int(group) == self.process.pid and not _ended(stat) for group, stat in found)

        def collect(self) -> bool:
            """Takes the exit code once the program has ended; True when it has."""
            if self.process.returncode is None:
                pid, status, usage = os.wait4(self.process.pid, os.WNOHANG)
                if not pid:
                    return False
                self.process.returncode = os.waitstatus_to_exitcode(status)
                self.largest = usage.ru_maxrss / (2**20 if MAC else 2**10)
            return True

        def memory(self) -> float:
            """What it has in memory now, with all that it has started, in MB. The wallet runs its programs in groups of their own."""
            parents, groups, sizes = {}, {}, {}
            for line in _ps("pid ppid pgid rss", "-ax"):
                pid, parents[int(pid)], groups[int(pid)], sizes[int(pid)] = (part := [int(n) for n in line.split()])[0], *part[1:]
            total = 0
            for pid in sizes:
                above = pid
                while above in groups and groups[above] != self.process.pid:
                    above = parents[above]
                total += sizes[pid] if above in groups else 0
            return total / 2**10

    def picture(file: Path) -> bool:
        """Writes a picture of the screen into a .png file, if there is a way to."""
        for tool, *options in (("screencapture", "-x"),) if MAC else (("import", "-window", "root"), ("gnome-screenshot", "-f")):
            if shutil.which(tool):
                with contextlib.suppress(subprocess.SubprocessError, OSError):
                    subprocess.run([tool, *options, str(file)], capture_output=True, timeout=60)
        return file.is_file()


# ---------------------------------------------------------------------------------------- Windows
else:
    import ctypes
    from ctypes import wintypes as w

    _kernel, _user = ctypes.WinDLL("kernel32", use_last_error=True), ctypes.WinDLL("user32", use_last_error=True)
    _nt, _net = ctypes.WinDLL("ntdll"), ctypes.WinDLL("iphlpapi")
    _LITTLE, _MUCH = 0x1000, 0x0410  # PROCESS_QUERY_LIMITED_INFORMATION; PROCESS_QUERY_INFORMATION | PROCESS_VM_READ

    class _Entry(ctypes.Structure):
        _fields_ = [("size", w.DWORD), ("usage", w.DWORD), ("pid", w.DWORD), ("heap", ctypes.c_size_t), ("module", w.DWORD)]
        _fields_ += [("threads", w.DWORD), ("parent", w.DWORD), ("priority", w.LONG), ("flags", w.DWORD), ("name", w.WCHAR * 260)]

    def _is(function, answer, *arguments):
        function.restype, function.argtypes = answer, arguments
        return function

    _open = _is(_kernel.OpenProcess, w.HANDLE, w.DWORD, w.BOOL, w.DWORD)
    _close = _is(_kernel.CloseHandle, w.BOOL, w.HANDLE)
    _snapshot = _is(_kernel.CreateToolhelp32Snapshot, w.HANDLE, w.DWORD, w.DWORD)
    _first = _is(_kernel.Process32FirstW, w.BOOL, w.HANDLE, ctypes.POINTER(_Entry))
    _next = _is(_kernel.Process32NextW, w.BOOL, w.HANDLE, ctypes.POINTER(_Entry))
    _times = _is(_kernel.GetProcessTimes, w.BOOL, w.HANDLE, *[ctypes.POINTER(ctypes.c_uint64)] * 4)
    _read = _is(_kernel.ReadProcessMemory, w.BOOL, w.HANDLE, ctypes.c_void_p, ctypes.c_void_p, ctypes.c_size_t, ctypes.c_void_p)
    _about = _is(_nt.NtQueryInformationProcess, w.LONG, w.HANDLE, w.ULONG, ctypes.c_void_p, w.ULONG, ctypes.c_void_p)
    _job = _is(_kernel.CreateJobObjectW, w.HANDLE, ctypes.c_void_p, w.LPCWSTR)
    _join = _is(_kernel.AssignProcessToJobObject, w.BOOL, w.HANDLE, w.HANDLE)
    _end = _is(_kernel.TerminateJobObject, w.BOOL, w.HANDLE, w.UINT)
    _look = _is(_kernel.QueryInformationJobObject, w.BOOL, w.HANDLE, ctypes.c_int, ctypes.c_void_p, w.DWORD, ctypes.c_void_p)
    _each = ctypes.WINFUNCTYPE(w.BOOL, w.HWND, w.LPARAM)

    @contextlib.contextmanager
    def _opened(pid: int, rights: int):
        handle = _open(rights, False, pid)
        try:
            yield handle
        finally:
            if handle:
                _close(handle)

    def _memory(handle, address: int, size: int) -> bytes:
        room = ctypes.create_string_buffer(size)
        return room.raw if _read(handle, address, room, size, None) else bytes(size)

    def _pointer(handle, address: int) -> int:
        return int.from_bytes(_memory(handle, address, 8), "little")

    def _parameters(handle) -> int:
        """Where a process has what it was started with (RTL_USER_PROCESS_PARAMETERS)."""
        basic = (ctypes.c_size_t * 6)()  # PROCESS_BASIC_INFORMATION; the second is the address of the PEB
        _about(handle, 0, basic, ctypes.sizeof(basic), None)
        return _pointer(handle, basic[1] + 0x20)

    _commands: dict[tuple[int, int], str] = {}  # of processes that are no longer being set up, by number and start

    def _command(pid: int) -> str:
        with _opened(pid, _MUCH) as handle:
            if not handle:
                return ""
            at = _parameters(handle) + 0x70
            length = int.from_bytes(_memory(handle, at, 2), "little")
            return _memory(handle, _pointer(handle, at + 8), length).decode("utf-16-le", "replace") if length else ""

    def processes() -> dict[int, Process]:
        """All processes that this account can look at."""
        found, entry, all_of_them = {}, _Entry(), _snapshot(2, 0)  # TH32CS_SNAPPROCESS
        entry.size = ctypes.sizeof(entry)
        more = _first(all_of_them, entry)
        while more:
            with _opened(entry.pid, _LITTLE) as handle:
                begun, ended, _, _ = times = [ctypes.c_uint64() for _ in range(4)]
                if handle and _times(handle, *times) and not ended.value:
                    if not (command := _commands.get(key := (entry.pid, begun.value))):
                        command = _command(entry.pid)
                        if time.time() - (begun.value / 1e7 - 11644473600) > 2:  # Windows counts from 1601
                            _commands[key] = command
                    found[entry.pid] = Process(entry.pid, entry.parent, str(begun.value), command or entry.name)
            more = _next(all_of_them, entry)
        _close(all_of_them)
        # The number of a parent that has ended can belong to another process by now, which is younger than its supposed child.
        for p in list(found.values()):
            if (parent := found.get(p.parent)) and int(parent.begun) > int(p.begun):
                found[p.pid] = Process(p.pid, 0, p.begun, p.command)
        return found

    def environment(pid: int, name: str) -> str:
        """One variable of the environment that a process of this account was started with, or ""."""
        with _opened(pid, _MUCH) as handle:
            at = _parameters(handle)
            text = _memory(handle, _pointer(handle, at + 0x80), _pointer(handle, at + 0x3F0)).decode("utf-16-le", "replace")
        variables = dict(line.partition("=")[::2] for line in text.split("\0\0")[0].split("\0") if "=" in line[1:])
        return variables.get(name, "")

    def sockets(pids: set[int]) -> list[Socket]:
        """The internet sockets that these processes have open."""
        found = []
        for kind, ask, table, listening in (("tcp", _net.GetExtendedTcpTable, 5, 2), ("udp", _net.GetExtendedUdpTable, 1, 0)):
            for family, six in ((socket.AF_INET, False), (socket.AF_INET6, True)):
                size, room = w.DWORD(0), None
                while ask(room, ctypes.byref(size), False, int(family), table, 0) == 122:  # ERROR_INSUFFICIENT_BUFFER
                    size.value += 4096
                    room = ctypes.create_string_buffer(size.value)
                if room is None:
                    continue
                address = "16s4x4s" if six else "4s4s"  # an address, for IPv6 with the number of a network card, and a port
                line = {("tcp", False): f"<L{address}{address}L", ("tcp", True): f"<{address}{address}LL"}.get((kind, six), f"<{address}L")
                for at in range(int.from_bytes(room.raw[:4], "little")):
                    values = struct.unpack_from(line, room.raw, 4 + at * struct.calcsize(line))
                    state = {("tcp", False): values[0], ("tcp", True): values[-2]}.get((kind, six), 0)
                    parts = [v for v in values if isinstance(v, bytes)]
                    ends = [f"[{ipaddress.ip_address(a)}]" if six else str(ipaddress.ip_address(a)) for a in parts[::2]]
                    ends = [f"{a}:{int.from_bytes(p[:2])}" for a, p in zip(ends, parts[1::2])]
                    listens = kind == "tcp" and state == listening
                    if values[-1] in pids:
                        found.append(Socket(values[-1], kind, ends[0], "" if listens or len(ends) == 1 else ends[1], listens))
        return found

    def windows(pids: set[int]) -> dict[int, str]:
        """The windows that these processes show, with their titles."""
        found = {}

        @_each
        def one(window, _):
            pid = w.DWORD()
            _user.GetWindowThreadProcessId(w.HWND(window), ctypes.byref(pid))
            if pid.value in pids and _user.IsWindowVisible(w.HWND(window)):
                title = ctypes.create_unicode_buffer(500)
                _user.GetWindowTextW(w.HWND(window), title, 500)
                found[window] = title.value
            return True

        _user.EnumWindows(one, 0)
        return found

    def close_windows(pids: set[int]) -> int:
        """Closes the windows that these processes show, as somebody does with the button on them. Returns how many."""
        return sum(bool(_user.PostMessageW(w.HWND(window), 0x0010, 0, 0)) for window in windows(pids))  # WM_CLOSE

    class Group:
        """A program that is started, and with it all that it starts, in a job of its own."""

        def __init__(self, command: list, **more):
            self.process = subprocess.Popen(command, creationflags=subprocess.CREATE_NEW_PROCESS_GROUP, **more)
            self.job, self.largest = _job(None, None), 0.0
            _join(self.job, w.HANDLE(int(self.process._handle)))

        def ask(self) -> None:
            with contextlib.suppress(OSError):
                self.process.send_signal(signal.CTRL_BREAK_EVENT)

        def kill(self) -> None:
            _end(self.job, 1)

        def runs(self) -> bool:
            """Whether something of it still runs."""
            room = (ctypes.c_uint32 * 12)()  # JOBOBJECT_BASIC_ACCOUNTING_INFORMATION, with the number of its processes that run
            return bool(_look(self.job, 1, room, ctypes.sizeof(room), None)) and room[10] > 0

        def collect(self) -> bool:
            return self.process.poll() is not None

        def memory(self) -> float:
            """The most memory that it has had so far, with all that it has started, in MB."""
            room = (ctypes.c_uint64 * 18)()  # JOBOBJECT_EXTENDED_LIMIT_INFORMATION; the last is PeakJobMemoryUsed
            return room[17] / 2**20 if _look(self.job, 9, room, ctypes.sizeof(room), None) else 0.0

    def picture(file: Path) -> bool:
        """Writes a picture of the screen into a .png file, if there is a way to."""
        code = f"""Add-Type -AssemblyName System.Windows.Forms, System.Drawing
$all = [System.Windows.Forms.SystemInformation]::VirtualScreen
$image = New-Object System.Drawing.Bitmap $all.Width, $all.Height
[System.Drawing.Graphics]::FromImage($image).CopyFromScreen($all.Location, [System.Drawing.Point]::Empty, $all.Size)
$image.Save('{file.resolve()}')"""
        if shell := shutil.which("powershell"):
            with contextlib.suppress(subprocess.SubprocessError, OSError):
                subprocess.run([shell, "-NoProfile", "-Command", code], capture_output=True, timeout=120)
        return file.is_file()


# ---------------------------------------------------------------------------------------- all of them
def end(p: Process) -> None:
    """Ends a process at once."""
    with contextlib.suppress(OSError):
        os.kill(p.pid, KILL)


def until(true, what: str, seconds: float = 30):
    """Waits until a function returns something true, and returns that."""
    last = time.monotonic() + seconds
    while not (value := true()):
        if time.monotonic() > last:
            raise RuntimeError(f"after {seconds:g} s: no {what}")
        time.sleep(0.02)
    return value
