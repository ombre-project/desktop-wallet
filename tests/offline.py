# A network of its own for the checks. What runs in it reaches this computer's own addresses (127.0.0.1) and nothing else:
# every packet for another computer ends up here, and is noted. So the checks are offline whatever a program tries, and
# they see it when one tries. Standard library only; for Linux, where an account may do this without being root.
#
# Browsers do in it what they would do on an ordinary computer that is online. It has a second interface, `out0`, which is
# up and has a default route, and a name server that browsers know: with such a one they try more by themselves. The rules
# that somebody may have set for the browsers of this computer (policies) are out of sight, because with some of them
# browsers try less.
#
#   net = offline.enter()       first of all: the script goes on in a child process, which has the network
#   if net: net.packets         what was noted, such as "udp to 8.8.8.8:53 (ombre.example)"
#
# enter() returns None where this does not work, and offline.why says why. Then the script goes on in the usual network.
import atexit, ctypes, fcntl, os, pwd, shutil, signal, socket, struct, subprocess, sys, tempfile, threading
from pathlib import Path

why = ""
NAME_SERVER = "8.8.8.8"  # Google's


def enter() -> Net | None:
    global why
    asks, tells = os.pipe(), os.pipe()
    if child := os.fork():
        os.close(asks[1])
        if os.read(asks[0], 1):  # it has a user namespace, whose user IDs only a process outside can set
            _map_ids(child)
            os.write(tells[1], b"1")
        while True:
            try:
                _, status = os.waitpid(child, 0)
                break
            except KeyboardInterrupt:
                pass  # the child got it too
        code = os.waitstatus_to_exitcode(status)
        sys.stdout.flush()
        if code < 0:  # end in the same way
            signal.signal(-code, signal.SIG_DFL)
            os.kill(os.getpid(), -code)
        os._exit(code)
    try:
        os.close(asks[0])
        os.unshare(os.CLONE_NEWUSER | os.CLONE_NEWNET | os.CLONE_NEWNS)
        os.write(asks[1], b"1")
        os.read(tells[0], 1)
        return Net()
    except OSError as error:
        why = f"this system gives the check no network of its own ({error})"
        return None
    finally:
        os.close(asks[1])


def _map_ids(pid: int) -> None:
    """Gives the namespace of a process this account's own IDs and, if the package uidmap is there, its further ones."""
    further, account = [], pwd.getpwuid(os.getuid()).pw_name
    for tool, table, own in (("newuidmap", "/etc/subuid", os.getuid()), ("newgidmap", "/etc/subgid", os.getgid())):
        entries = [line.strip().split(":") for line in (Path(table).read_text().splitlines() if Path(table).is_file() else [])]
        first = next((int(entry[1]) for entry in entries if entry[0] in (account, str(os.getuid()))), 0)
        if first and shutil.which(tool):
            further.append([tool, str(pid), str(own), str(own), "1", str(first), str(first), "1000"])
    if len(further) == 2 and all(subprocess.run(command, stderr=subprocess.DEVNULL).returncode == 0 for command in further):
        return
    with_own = {"setgroups": "deny", "uid_map": f"{os.getuid()} {os.getuid()} 1", "gid_map": f"{os.getgid()} {os.getgid()} 1"}
    for name, text in with_own.items():
        try:
            Path(f"/proc/{pid}/{name}").write_text(text)
        except OSError:
            pass  # one that a tool has set before the other failed


class Net:
    def __init__(self):
        self.packets: list[str] = []
        self.other = self._other_account()
        self._link(socket.if_nametoindex("lo"))
        self.device = os.open("/dev/net/tun", os.O_RDWR)
        fcntl.ioctl(self.device, 0x400454CA, struct.pack("16sH22x", b"out0", 0x1001))  # TUNSETIFF, IFF_TUN | IFF_NO_PI
        index = socket.if_nametoindex("out0")
        self._link(index)
        for family, address, bits in ((socket.AF_INET, "10.99.0.2", 24), (socket.AF_INET6, "fd99::2", 64)):
            raw = socket.inet_pton(family, address)
            try:
                self._ask(20, struct.pack("=BBBBI", family, bits, 0x02, 0, index), {1: raw, 2: raw})  # RTM_NEWADDR
                self._ask(24, struct.pack("=BBBBBBBBI", family, 0, 0, 0, 254, 3, 253, 1, 0), {4: struct.pack("=I", index)})  # RTM_NEWROUTE
            except OSError:
                if family == socket.AF_INET:
                    raise  # but a system may have no IPv6
        self._files()
        threading.Thread(target=self._read, daemon=True).start()

    @staticmethod
    def _ask(kind: int, body: bytes, parts: dict[int, bytes] = {}) -> None:
        """Asks the kernel to change the network (rtnetlink)."""
        for number, data in parts.items():
            body += struct.pack("=HH", 4 + len(data), number) + data + bytes(-len(data) % 4)
        with socket.socket(socket.AF_NETLINK, socket.SOCK_RAW, 0) as kernel:
            kernel.send(struct.pack("=IHHII", 16 + len(body), kind, 0x405, 1, 0) + body)  # REQUEST | ACK | CREATE
            if error := struct.unpack("=i", kernel.recv(4096)[16:20])[0]:
                raise OSError(-error, os.strerror(-error))

    def _link(self, index: int) -> None:
        self._ask(16, struct.pack("=BBHiII", 0, 0, 0, index, 1, 1))  # RTM_NEWLINK: IFF_UP

    @staticmethod
    def _files() -> None:
        """Has programs ask the name server above, and not a service of the system, which is not in this network. And hides
        the rules for browsers. All that is so only for what runs in this network."""

        def put(this: str, path: Path) -> None:
            if path.exists() and ctypes.CDLL(None, use_errno=True).mount(this.encode(), str(path).encode(), None, 4096, None):  # MS_BIND
                raise OSError(ctypes.get_errno(), f"{path} cannot be replaced")

        for name, text in (
            ("resolv.conf", f"nameserver {NAME_SERVER}\noptions timeout:1 attempts:1\n"),
            ("nsswitch.conf", "passwd: files\ngroup: files\nhosts: files dns\n"),
        ):
            with tempfile.NamedTemporaryFile("w") as file:
                file.write(text)
                file.flush()
                os.chmod(file.name, 0o644)
                put(file.name, Path("/etc", name))
        with tempfile.TemporaryDirectory() as empty:
            for pattern in ("opt/*/policies", "chromium*/policies", "firefox*/policies"):
                for folder in Path("/etc").glob(pattern):
                    put(empty, folder)

    def _read(self) -> None:
        while packet := os.read(self.device, 1 << 16):
            if text := _told(packet):
                self.packets.append(text)

    @staticmethod
    def _other_account() -> socket.socket | None:
        """Starts a process of another account, if there are user IDs for one. ask_as_another() speaks to it."""
        others = [int(line.split()[0]) for line in Path("/proc/self/uid_map").read_text().splitlines() if int(line.split()[0]) != os.getuid()]
        if not others:
            return None
        here, there = socket.socketpair(socket.AF_UNIX, socket.SOCK_SEQPACKET)
        if child := os.fork():
            there.close()
            atexit.register(lambda: (here.close(), os.waitpid(child, 0)))  # it ends with this process
            return here
        here.close()
        os.setgroups([])
        os.setresgid(*[os.getgid()] * 3)
        os.setresuid(*[others[0]] * 3)
        while message := there.recv(1 << 16):
            answer = b""
            try:
                with socket.create_connection(("127.0.0.1", int.from_bytes(message[:2])), 10) as c:
                    c.sendall(message[2:])
                    c.shutdown(socket.SHUT_WR)
                    while part := c.recv(1 << 16):
                        answer += part
            except OSError:
                pass  # what came before counts
            there.send(b"%d|%s" % (os.getuid(), answer[:1000]))
        os._exit(0)

    def ask_as_another(self, port: int, data: bytes) -> tuple[int, bytes]:
        """Sends something to a port of 127.0.0.1 as another account. Returns the account's ID, and what came back."""
        self.other.send(port.to_bytes(2) + data)
        account, answer = self.other.recv(1 << 16).split(b"|", 1)
        return int(account), answer


def _told(packet: bytes) -> str:
    """What to say of a packet, or "" for one that the kernel itself sends to set up the interface."""
    if packet[0] >> 4 == 4:
        protocol, there, rest = packet[9], socket.inet_ntop(socket.AF_INET, packet[16:20]), packet[(packet[0] & 15) * 4 :]
    else:
        protocol, there, rest = packet[6], f"[{socket.inet_ntop(socket.AF_INET6, packet[24:40])}]", packet[40:]
        if there.startswith("[ff02:") and protocol in (0, 58):
            return ""
    name = {6: "tcp", 17: "udp"}.get(protocol)
    if not name:
        return f"protocol {protocol} to {there}"
    port, asked = int.from_bytes(rest[2:4]), ""
    if name == "udp" and port == 53:
        labels, at = [], 20  # after the headers of UDP and DNS
        while at < len(rest) and 0 < rest[at] < 64:
            labels.append(rest[at + 1 : at + 1 + rest[at]].decode(errors="replace"))
            at += 1 + rest[at]
        asked = f" ({'.'.join(labels)})"
    return f"{name} to {there}:{port}{asked}"
