#!/usr/bin/env python3.15
# /// script
# requires-python = ">=3.15"
# dependencies = []
# ///
# Builds Ombre's desktop wallet. Standard library only; needs Python 3.15 or newer, Node.js 20 or newer with npm, and
# exactly the version of Go below, which it takes from PATH or from the folder ~/go1.27.5.
#
#   python3.15 build.py         the wallet for this computer, build/ombre-wallet-gui
#   python3.15 build.py --all   the wallet for all four platforms, build/<platform>/ombre-wallet-gui
#
# It makes, in this order:
#   node_modules   TypeScript and the page's fonts, at the versions and with the checksums of package-lock.json. This is
#                  the only step that needs the internet, and it is left out when they are there already. Scripts of the
#                  packages are not run
#   ui/dist        the wallet's page: its scripts translated to JavaScript, one file each and not packed, the fonts, and
#                  the other files of ui/
#   build          the wallet: one file for each platform, which needs no other files and no libraries
#
# The wallet has no code of others in it except Go's own standard library: Go is not allowed to fetch anything here. The
# same source gives the same files, byte for byte, on every computer: build/SHA256SUMS can be compared.
import sys

if sys.version_info < (3, 15):
    sys.exit(f"build.py needs Python 3.15 or newer; this is Python {sys.version.split()[0]}.")

import argparse, hashlib, os, shutil, subprocess, time
from pathlib import Path

ROOT = Path(__file__).resolve().parent
GO = "go1.27.5"
PROGRAM = "ombre-wallet-gui"
PLATFORMS = {
    "linux-x86_64": ("linux", "amd64"),
    "linux-arm64": ("linux", "arm64"),
    "windows-x86_64": ("windows", "amd64"),
    "macos-arm64": ("darwin", "arm64"),
}
FONTS = {  # as the page calls them, and as their packages do
    "text.woff2": "atkinson-hyperlegible-next/files/atkinson-hyperlegible-next-latin-400-normal.woff2",
    "strong.woff2": "atkinson-hyperlegible-next/files/atkinson-hyperlegible-next-latin-600-normal.woff2",
    "code.woff2": "atkinson-hyperlegible-mono/files/atkinson-hyperlegible-mono-latin-400-normal.woff2",
}
PAGE = ("index.html", "style.css", "favicon.svg", "licenses.txt")


def run(*command: str | Path, env: dict[str, str] | None = None) -> None:
    done = subprocess.run([str(part) for part in command], cwd=ROOT, env=env, stdin=subprocess.DEVNULL)
    if done.returncode:
        sys.exit(f"build.py: {Path(command[0]).name} failed with exit code {done.returncode}")


def find_go() -> str:
    """The command `go` of the right version. Another one would make another file out of the same source."""
    found = []
    for command in (shutil.which("go"), shutil.which("go", path=str(Path.home() / GO / "bin"))):
        if command:
            env = dict(os.environ, GOTOOLCHAIN="local")
            version = subprocess.run([command, "env", "GOVERSION"], capture_output=True, text=True, env=env).stdout.strip()
            if version == GO:
                return command
            found.append(f"{command} is {version}")
    sys.exit(f"build.py needs {GO}, on PATH or in {Path.home() / GO}. " + ("; ".join(found) or "It found no Go."))


def packages(node: str, npm: str) -> None:
    """node_modules as package-lock.json has it."""
    wanted = hashlib.sha256((ROOT / "package-lock.json").read_bytes()).hexdigest()
    mark = ROOT / "node_modules" / ".lock-sha256"
    if mark.is_file() and mark.read_text() == wanted:
        return
    print("Fetching TypeScript and the fonts (npm)", flush=True)
    run(npm, "ci", "--ignore-scripts", "--no-audit", "--no-fund")
    mark.write_text(wanted)


def page(node: str) -> None:
    """ui/dist, from nothing."""
    dist = ROOT / "ui" / "dist"
    shutil.rmtree(dist, ignore_errors=True)
    run(node, ROOT / "node_modules/typescript/lib/tsc.js", "--project", ROOT / "ui")
    for name in PAGE:
        shutil.copyfile(ROOT / "ui" / name, dist / name)
    for name, source in FONTS.items():
        shutil.copyfile(ROOT / "node_modules/@fontsource" / source, dist / name)


def go_env(system: str = "", processor: str = "") -> dict[str, str]:
    """Settings for Go that are the same on every computer, whatever somebody has set there."""
    env = {name: value for name, value in os.environ.items() if not name.startswith(("GO", "CGO_"))}
    if "GOCACHE" in os.environ:
        env["GOCACHE"] = os.environ["GOCACHE"]
    env |= {
        "GOENV": "off",
        "GOTOOLCHAIN": "local",
        "GOPROXY": "off",  # nothing is fetched: the wallet needs no other modules
        "GOFLAGS": "-mod=readonly",
        "GOWORK": "off",
        "CGO_ENABLED": "0",
        "GOAMD64": "v1",
        "GOARM64": "v8.0",
    }
    if system:
        env |= {"GOOS": system, "GOARCH": processor}
    return env


def wallet(go: str, target: Path, system: str = "", processor: str = "") -> Path:
    windows = system == "windows" or not system and sys.platform == "win32"
    file = target / (PROGRAM + (".exe" if windows else ""))
    flags = "-s -w -buildid=" + (" -H=windowsgui" if windows else "")  # that is a program without a console window
    file.unlink(missing_ok=True)
    command = (go, "build", "-trimpath", "-buildvcs=false", "-ldflags", flags, "-o", file, ".")
    run(*command, env=go_env(system, processor))
    return file


def main() -> int:
    parser = argparse.ArgumentParser(description="Builds Ombre's desktop wallet.")
    parser.add_argument("--all", action="store_true", help="for all four platforms, not only for this computer")
    args = parser.parse_args()
    begun = time.monotonic()
    go, node, npm = find_go(), shutil.which("node"), shutil.which("npm")
    if not node or not npm:
        sys.exit("build.py needs Node.js and npm")
    packages(node, npm)
    page(node)
    run(go, "vet", "./...", env=go_env())
    build = ROOT / "build"
    files = [wallet(go, build)]
    if args.all:
        files += [wallet(go, build / name, *platform) for name, platform in PLATFORMS.items()]
    sums = [(hashlib.sha256(file.read_bytes()).hexdigest(), file) for file in files]
    lines = [f"{sum}  {file.relative_to(build).as_posix()}\n" for sum, file in sums]
    (build / "SHA256SUMS").write_text("".join(lines), newline="\n")
    for sum, file in sums:
        print(f"{sum}  {file.stat().st_size:>9,} bytes  {file.relative_to(ROOT).as_posix()}")
    print(f"BUILT {len(files)} file{'s' * (len(files) > 1)} in {time.monotonic() - begun:.0f} s")
    return 0


if __name__ == "__main__":
    sys.exit(main())
