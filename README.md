# Ombre's desktop wallet

A small wallet for the desktop. It is one file, with Ombre's own programs beside it: `ombred` (the node),
`ombre-wallet-rpc` (which works with the wallet files) and `ombre-wallet-cli` (for files with key images). The wallet
starts and stops them, and shows its page in a window of the browser that is installed: Google Chrome, Chromium, Opera
or Firefox, of 2026 or later.

This is version 0.1.2. It opens the window, finds the three programs, and starts and stops them, on Linux, Windows and
macOS, and only with `--offline` so far. Wallets come with the next versions.

Its home is https://sourceforge.net/p/ombre/desktop-wallet/.

## Building it

It takes Go 1.27.5 exactly, Node.js 20 or newer with npm, and Python 3.15 or newer, whose command on Windows is
`py -3.15`. The wallet itself has only Go's standard library in it; TypeScript translates the page's scripts.

    python3.15 build.py          # build/ombre-wallet-gui, for this computer
    python3.15 build.py --all    # for Linux on x86_64 and arm64, Windows on x86_64 and macOS on arm64

The first run fetches TypeScript and the page's fonts, at the versions and with the checksums in `package-lock.json`.
Everything after that works without the internet. The same source gives the same files, byte for byte, on every
computer: compare `build/SHA256SUMS`.

## Trying it

    build/ombre-wallet-gui --network testnet --offline --programs <folder with Ombre's programs>

`python3.15 tests/ombre_release.py` fetches Ombre's published programs from SourceForge, and says which folder they
are in then. `build/ombre-wallet-gui --help` tells all options. What the wallet keeps is in
`~/.local/share/ombre-wallet-gui` (Linux), `~/Library/Application Support/Ombre Wallet` (macOS) or
`%LocalAppData%\Ombre Wallet` (Windows); testnet and stagenet have a folder of their own in it. `logs/wallet.log`
there says what happened.

On Windows, each of Ombre's programs needs the file `windows/utf-8.manifest` beside it, as `ombred.exe.manifest` and
so on. Without that it misreads every letter outside ASCII, and somebody whose folder is `C:\Users\José` could not use
the wallet: it says so then. The script above puts these files there. By hand, do it before the programs run for the
first time: Windows can remember that there was no such file. It also passes over the file if a program has a manifest
in it already, as some compilers put one there; then that one has to ask for UTF-8.

## How it works

    ombre-wallet-gui ── ombre-wallet-gui guard ──┬── ombred
      │                                          ├── ombre-wallet-rpc
      └── the page, on 127.0.0.1 ─────────────── └── the browser, with the window

* **The wallet's first process** serves the page and says what is to run. It starts a second one, the **guard**
  (`internal/guard`), which runs Ombre's programs and the browser. Whichever of the two ends, however it ends, the
  other one sees to it that everything stops: `ombre-wallet-rpc` stores the open wallet, and `ombred` closes its
  database. If both are killed at once, the Linux kernel asks the programs to stop, and Windows ends them. macOS does
  nothing of the kind: there they go on running, and the next start of the wallet asks them to stop before it begins.
  `ombred` is asked only once, whoever does it: that of 2.0.0-p1 crashes if it is asked again while it closes its
  database. Only a program that hangs is killed: `ombre-wallet-rpc` after two minutes, `ombred` after five, a browser
  after ten seconds.
* **Asking a program** is a signal on Linux and macOS. Windows has none, so there the guard presses Ctrl+Break in the
  program's own console, which nobody sees, and closes the browser's windows as their own button does. All processes are
  in a job: Windows ends what is left when the last of the wallet's two processes has ended.
* **The window** (`internal/browser`) belongs to a browser with a new, private profile, which is removed at the end.
  It reaches one address, the wallet's own: everything else, on this computer too, goes to a proxy that does not
  exist. What would go past that proxy, such as WebRTC and Chrome's tests of DNS over HTTPS, is switched off. Closing
  the window ends the wallet.
* **The bridge** (`internal/bridge`) is the wallet's server, on a free port of 127.0.0.1. It answers one window: the
  one that brings a code which works once, and which only this account can read. Every other request has to come from
  the page itself. On Linux, connections of other accounts are closed before anything is read. A wallet that is
  started a second time asks the one that runs for a new window, with a secret from the wallet's folder, and ends.
* **Ombre's programs** (`internal/programs`, `internal/rpc`) listen on free ports of 127.0.0.1 and answer only to a
  login that is new at every start. It never stands in a command line, where other accounts could read it: they get it
  through their environment, and through a file that is deleted at once.

## Where the browser's folder is

`~/.cache/ombre-wallet-gui`, or the like of it on macOS and Windows. A browser that is a Snap package cannot read
hidden folders of the home folder, so there it is `~/snap/<browser>/common/ombre-wallet-gui`. Only this account can
look into it.

## Tests

These run on Linux, Windows and macOS, after `build.py`. The last one starts the wallet with Ombre's real programs,
ends it in every way that there is, and opens it in each browser that is installed, if there is a desktop session:

    python3.15 tests/run-tests.py selftest
    python3.15 tests/run-tests.py unit
    python3.15 tests/ombre_release.py
    python3.15 tests/run-tests.py checks --ombre-bin build/ombre-release/<platform>

On Linux there is more: `tests/commit-1.1-check.py` looks at the page itself, in a network of its own. Nothing there
can reach another computer, and every packet that tries to is noted, the browsers' too. No window is shown. It needs
Chrome or Chromium, and Ombre's source folder with its programs built; Firefox is used too if it is there. Then
`checks` runs both:

    python3.15 tests/run-tests.py chain --ombre <Ombre source folder>
    python3.15 tests/run-tests.py checks --ombre <Ombre source folder>

`.github/workflows/build.yml` does all of this for every change, on GitHub's machines with Linux on x86_64 and arm64,
Windows on x86_64 and macOS on arm64. It also looks whether all four have built the same files.

## Licence

3-Clause BSD, see `LICENSE`. The licences of what is in the wallet's file are in `ui/licenses.txt`, and in the wallet
under "Licences".
