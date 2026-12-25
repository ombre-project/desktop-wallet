#!/usr/bin/env python3.15
# /// script
# requires-python = ">=3.15"
# dependencies = []
# ///
# Fetches Ombre's published programs from SourceForge, for checks of the wallet with what people really use. Standard
# library only; needs Python 3.15 or newer.
#
#   python3.15 tests/ombre_release.py          those for this computer: build/ombre-release/<platform> has them then
#   python3.15 tests/ombre_release.py --all    those for all four platforms, about 120 MB
#
# This script has the files' SHA-256 hashes. A file with another one is refused, wherever it comes from; one that is there
# already is not fetched again. This is the only part of the tests that uses the internet.
import sys

if sys.version_info < (3, 15):
    sys.exit(f"This script needs Python 3.15 or newer; this is Python {sys.version.split()[0]}.")

import argparse, hashlib, html, http.client, io, platform, re, shutil, subprocess, tarfile, time, urllib.request, zipfile
from pathlib import Path

VERSION = "2.0.0-p1"
FILES = {
    "linux-x86_64": (f"ombre-linux-x86_64-v{VERSION}.tar.xz", "bfc2b5fa77df341dab4c7506108cff24a3e7580eb12b7a1764b825b2bd557610"),
    "linux-arm64": (f"ombre-linux-arm64-v{VERSION}.tar.xz", "a603527601e8c96c3e50521a2d8e2fb9da092f0c0c5cdff98c3c86111cb52394"),
    "windows-x86_64": (f"ombre-windows-x86_64-v{VERSION}.zip", "27c1d84a023c98b8f34e8a61e944230ff1957ac3dc1212ef97cddea4bec4c2e0"),
    "macos-arm64": (f"ombre-macos-arm64-v{VERSION}.tar.xz", "13ee13cffbfe8ab0f3c5fb3e0b0c6d7ba397ec29e40ce550698785a526fec7ba"),
}
PROGRAMS = ("ombred", "ombre-wallet-rpc", "ombre-wallet-cli")
# The last is a page for people, with a link to the file. For a file that SourceForge takes for suspicious, it is the only way.
ADDRESSES = (
    f"https://downloads.sourceforge.net/project/ombre/{VERSION}/{{}}",
    f"https://master.dl.sourceforge.net/project/ombre/{VERSION}/{{}}?viasf=1",
    f"https://sourceforge.net/projects/ombre/files/{VERSION}/{{}}/download",
)
AGENT = "ombre-desktop-wallet-tests (https://sourceforge.net/p/ombre/desktop-wallet)"
ERRORS = (OSError, ValueError, http.client.HTTPException)  # of a download. The last is, among others, for one that breaks off
FOLDER, MANIFEST = Path("build/ombre-release"), Path("windows/utf-8.manifest")


def here() -> str:
    """This computer's platform."""
    system = {"linux": "linux", "win32": "windows", "darwin": "macos"}.get(sys.platform, sys.platform)
    return f"{system}-{ {'amd64': 'x86_64', 'aarch64': 'arm64'}.get(platform.machine().lower(), platform.machine().lower()) }"


def fetch(address: str) -> bytes:
    """What an address has. Some servers turn Python away and not curl, which all four systems have."""
    try:
        with urllib.request.urlopen(urllib.request.Request(address, headers={"User-Agent": AGENT}), timeout=60) as answer:
            return answer.read()
    except ERRORS as error:
        if not (curl := shutil.which("curl")):
            raise
        done = subprocess.run([curl, "-fsSL", "--max-time", "600", "-A", AGENT, address], capture_output=True, stdin=subprocess.DEVNULL)
        if done.returncode:
            raise OSError(f"{error}; curl: {done.stderr.decode(errors='replace').strip()}") from None
        return done.stdout


def archive(name: str, wanted: str) -> bytes:
    """The file with this name and hash, fetched if it is not there."""
    file = FOLDER / name
    if file.is_file() and hashlib.sha256(file.read_bytes()).hexdigest() == wanted:
        print(f"{name} is there already", flush=True)
        return file.read_bytes()
    failed = []
    for round_ in range(3):
        waiting = [address.format(name) for address in ADDRESSES]
        while waiting:
            address = waiting.pop(0)
            begun = time.monotonic()
            try:
                data = fetch(address)
            except ERRORS as error:
                failed.append(f"{address}: {type(error).__name__}: {error}")
                continue
            if hashlib.sha256(data).hexdigest() == wanted:
                print(f"{name}: {len(data):,} bytes in {time.monotonic() - begun:.0f} s, with the right hash, from {address.partition('?')[0]}", flush=True)
                FOLDER.mkdir(parents=True, exist_ok=True)
                file.write_bytes(data)
                return data
            page = data.decode(errors="replace") if len(data) < 2**21 else ""
            links = re.findall(rf"https://downloads\.sourceforge\.net/project/ombre/[^\"'<>\s]*{re.escape(name)}\?[^\"'<>\s]+", html.unescape(page))
            waiting += [link for link in dict.fromkeys(links) if link not in waiting and "?" not in address][:2]
            title = re.search(r"<title>\s*(.*?)\s*</title>", page, re.S)
            failed.append(f"{address}: {len(data):,} bytes with another hash{f', a page called {title[1]!r}' if title else ''}")
        time.sleep(5 * (round_ + 1))
    sys.exit(f"{name} could not be fetched:\n  " + "\n  ".join(failed))


def unpack(name: str, data: bytes, folder: Path) -> None:
    """Takes Ombre's three programs out of an archive, and nothing else. On Windows each gets the file that it needs beside it."""
    wanted = {f"{program}{'.exe' if name.endswith('.zip') else ''}" for program in PROGRAMS}
    shutil.rmtree(folder, ignore_errors=True)
    folder.mkdir(parents=True)
    if name.endswith(".zip"):
        with zipfile.ZipFile(io.BytesIO(data)) as z:
            found = {Path(member).name: z.read(member) for member in z.namelist() if Path(member).name in wanted}
    else:
        with tarfile.open(fileobj=io.BytesIO(data)) as t:
            found = {Path(member.name).name: t.extractfile(member).read() for member in t if member.isfile() and Path(member.name).name in wanted}
    if set(found) != wanted:
        sys.exit(f"{name} has only {sorted(found)} of {sorted(wanted)}")
    for program, content in found.items():
        (folder / program).write_bytes(content)
        (folder / program).chmod(0o755)
        if program.endswith(".exe"):
            shutil.copyfile(MANIFEST, folder / f"{program}.manifest")


def main() -> int:
    p = argparse.ArgumentParser(description="Fetches Ombre's published programs from SourceForge.")
    p.add_argument("--all", action="store_true", help="for all four platforms, not only for this one")
    args = p.parse_args()
    if not MANIFEST.is_file():
        sys.exit("Run this from the desktop wallet's source folder.")
    if (mine := here()) not in FILES and not args.all:
        sys.exit(f"Ombre publishes no programs for {mine}.")
    for one in FILES if args.all else (mine,):
        unpack(FILES[one][0], archive(*FILES[one]), FOLDER / one)
    if mine not in FILES:
        return 0
    works = True
    for program in PROGRAMS:
        path = FOLDER / mine / (program + (".exe" if sys.platform == "win32" else ""))
        done = subprocess.run([path.resolve(), "--version"], capture_output=True, encoding="utf-8", errors="replace", stdin=subprocess.DEVNULL, timeout=120)
        print(f"{path.as_posix()}: {(done.stdout + done.stderr).strip()[-300:]}{f', exit code {done.returncode}' if done.returncode else ''}", flush=True)
        works = works and done.returncode == 0
        if sys.platform == "darwin" and done.returncode:  # a program for Macs may need libraries that this one does not have
            print(subprocess.run(["otool", "-L", path], capture_output=True, encoding="utf-8").stdout, flush=True)
    print(f"READY {(FOLDER / mine).as_posix()}" if works else "They do not run here.", flush=True)
    return 0 if works else 1


if __name__ == "__main__":
    sys.exit(main())
