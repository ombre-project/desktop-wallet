# The wallet's window, for the checks: looks into it and uses it as a person does, in Chromium (Chrome too) or Firefox.
# Standard library only.
#
# The wallet starts the browser itself. So a check gives it a small script in place of the browser, which becomes the
# real one, with the wallet's own options and a few more: no window on the screen, unless --show is given, and a way in
# for the check. For Chromium that is its remote debugging pipe, laid through two named pipes in the check's folder. For
# Firefox it is Marionette, on a port of 127.0.0.1 that it chooses itself.
#
#   browser = Browser("/usr/bin/chromium", folder)      the script is browser.script; the wallet is started with it
#   browser.connect(lambda: wallet.poll() is None)
#   window = browser.window(1)
#   window.wait_text("On this computer"); window.click("Start it")
#   window.fill("Address of a node", "192.168.1.10"); window.enter()
#
# A browser that runs already and is started again opens a second window, in the first process. Without windows on the
# screen neither browser does that, so there the check does it in their place.
import base64, errno, json, os, queue, re, shlex, socket, sys, threading, time, urllib.parse
from pathlib import Path

CHROMIUM = ("google-chrome-stable", "google-chrome", "chromium", "chromium-browser")  # names on PATH, as the wallet has them
FIREFOX = ("firefox", "firefox-esr")


class WindowError(Exception):
    pass


# ---------------------------------------------------------------------------------------- what the wallet starts
def stand_in(program: str, folder: str, show: str, *options: str) -> None:
    """Becomes the browser. It runs in place of it, with the options that the wallet gives."""
    while Path(folder, "wait").exists():  # as a browser that takes its time
        time.sleep(0.02)
    page = urllib.parse.urlsplit(options[-1].removeprefix("--app="))
    text = Path(urllib.parse.unquote(page.path)).read_text()
    number = 1
    while True:  # which start of the browser this is
        try:
            with open(os.open(f"{folder}/start-{number}.html", os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600), "w") as file:
                file.write(text)
            break
        except FileExistsError:
            number += 1
    Path(folder, f"options-{number}.json").write_text(json.dumps([os.getpid(), *options]))
    if number > 1:
        if show:
            os.execv(program, [program, *options])
        return
    if "--profile" in options:
        with open(Path(options[options.index("--profile") + 1], "user.js"), "a") as settings:
            settings.write('user_pref("marionette.port", 0);\n')
        # The last two let is_private() ask Firefox itself: newer versions want the second. The options come last, because
        # Firefox passes over what follows an option that it does not know.
        options += ("--marionette", *(() if show else ("--headless",)), "--remote-allow-system-access")
        os.environ["MOZ_REMOTE_ALLOW_SYSTEM_ACCESS"] = "1"
    else:
        commands = os.open(f"{folder}/commands", os.O_RDONLY)  # waits for connect()
        events = os.open(f"{folder}/events", os.O_WRONLY)
        for opened, number in ((commands, 3), (events, 4)):  # Chromium reads commands from 3 and writes to 4
            os.dup2(opened, number)
            os.set_inheritable(number, True)
        if (reach := Path(folder, "reach")).exists():  # an address that the wallet's window does not reach otherwise
            options = tuple(o + (";" + reach.read_text()) * o.startswith("--proxy-bypass-list=") for o in options)
        options += ("--remote-debugging-pipe", *(() if show else ("--headless=new",)))
    os.execv(program, [program, *options])


# ---------------------------------------------------------------------------------------- both browsers
class Window:
    """One window with the wallet's page. A browser's own class has run(), _press(), _type() and enter()."""

    def text(self) -> str:
        """What the page shows, as text."""
        return self.run("document.body.innerText") or ""

    def wait(self, condition: str, what: str, seconds: float = 30):
        """Waits until a JavaScript expression is true in the page, and returns its value."""
        end = time.monotonic() + seconds
        while True:
            if value := self.run(condition):
                return value
            if time.monotonic() > end:
                raise WindowError(f"after {seconds:g} s: no {what}. The page shows: {self.text()[:700]!r}")
            time.sleep(0.05)

    def wait_text(self, text: str, seconds: float = 30) -> None:
        self.wait(f"document.body.innerText.includes({json.dumps(text)})", f"text {text!r}", seconds)

    @staticmethod
    def _find(name: str, near: str) -> str:
        """JavaScript for the button that has this text and can be used, or for the line of a part that is folded away. With
        `near`, it is the one in the entry of a list that has this title."""
        entry = f"[...document.querySelectorAll('li')].find(li => li.querySelector('strong').textContent === {json.dumps(near)})"
        text = "(b.matches('summary') && b.firstElementChild || b).innerText.trim()"
        return f"[...({entry if near else 'document'})?.querySelectorAll('button, summary') ?? []].find(b => {text} === {json.dumps(name)} && b.checkVisibility() && !b.disabled)"

    def can_press(self, name: str, near: str = "") -> bool:
        return self.run(f"!!{self._find(name, near)}")

    def click(self, name: str, seconds: float = 30, near: str = "") -> None:
        """Clicks the button with this text, once it can be used. What a line unfolds is there afterwards, or away again."""
        self.wait(f"!!{self._find(name, near)}", f"button {name!r} that can be used", seconds)
        is_open = f"{self._find(name, near)}?.parentElement.open"  # only <details> has this
        before = self.run(f"{is_open} ?? null")
        self._press(self._find(name, near), name)
        if before is not None:
            self.wait(f"{is_open} === {json.dumps(not before)}", f"{name!r} that is {'folded' if before else 'unfolded'}", seconds)

    @staticmethod
    def _field(label: str) -> str:
        """JavaScript for the input whose label begins like this."""
        return f"[...document.querySelectorAll('label')].find(l => l.textContent.startsWith({json.dumps(label)}) && l.checkVisibility())?.control"

    def _in(self, label: str, what: str):
        """Does something with a field, once the page shows it. In `what`, which is JavaScript, it is `i`."""
        self.wait(f"!!{self._field(label)}", f"field {label!r}")
        return self.run(f"(i => {what})({self._field(label)})")

    def fill(self, label: str, text: str) -> None:
        """Types into a field, in place of what is in it."""
        self._in(label, "{ i.scrollIntoView({ block: 'center', behavior: 'instant' }); i.focus(); i.select(); }")
        self._type(text)

    def filled(self, label: str) -> str:
        """What is in a field."""
        return self._in(label, "i.value")

    def complaint(self, label: str) -> str:
        """What the page says is wrong with a field, or ""."""
        return self._in(label, "i.getAttribute('aria-invalid') ? document.getElementById(i.getAttribute('aria-describedby').split(' ').at(-1)).innerText : ''")


def Browser(program: str, folder: Path, show: bool = False):
    """The class for a browser, by the name of its program."""
    return (Firefox if "firefox" in Path(program).name else Chromium)(program, folder, show)


class _Browser:
    kind = ""

    def __init__(self, program: str, folder: Path, show: bool):
        self.program, self.folder, self.show = program, folder.resolve(), show
        self.folder.mkdir(parents=True)
        self.script = self.folder / self.kind  # the wallet goes by the name
        command = shlex.join([sys.executable, "-I", str(Path(__file__).resolve()), program, str(self.folder), "show" if show else ""])
        self.script.write_text(f'#!/bin/sh\nexec {command} "$@"\n')
        self.script.chmod(0o700)

    def code(self, number: int = 1) -> str:
        """The code that the wallet has given to a start of the browser."""
        return re.search(r'name="code" value="(\w+)"', (self.folder / f"start-{number}.html").read_text())[1]

    def options(self, number: int = 1) -> list:
        """The process ID and the options of a start of the browser."""
        return json.loads((self.folder / f"options-{number}.json").read_text())

    def starts(self) -> int:
        """How many times the wallet has started the browser."""
        return len(list(self.folder.glob("options-*.json")))

    def started(self, number: int, seconds: float = 30) -> None:
        end = time.monotonic() + seconds
        while not (self.folder / f"options-{number}.json").is_file():
            if time.monotonic() > end:
                raise WindowError(f"the browser was not started {number} times")
            time.sleep(0.02)


# ---------------------------------------------------------------------------------------- Chromium
class Chromium(_Browser):
    kind = "chromium"

    def __init__(self, program: str, folder: Path, show: bool = False):
        super().__init__(program, folder, show)
        for name in ("commands", "events"):
            os.mkfifo(self.folder / name, 0o600)
        self.number, self.lock = 0, threading.Lock()
        self.answers: dict[int, queue.SimpleQueue] = {}
        self.windows: list[ChromiumWindow] = []
        self.by_session: dict[str, ChromiumWindow] = {}

    def connect(self, wanted, seconds: float = 30) -> None:
        """Waits for the browser. `wanted` says whether it can still come."""
        end = time.monotonic() + seconds
        while True:
            try:
                self.commands = os.open(self.folder / "commands", os.O_WRONLY | os.O_NONBLOCK)
                break
            except OSError as error:
                if error.errno != errno.ENXIO or time.monotonic() > end or not wanted():
                    raise WindowError("the wallet has not started the browser") from None
                time.sleep(0.01)
        os.set_blocking(self.commands, True)
        self.events = os.open(self.folder / "events", os.O_RDONLY)
        threading.Thread(target=self._read, daemon=True).start()
        self.version = self.send("Browser.getVersion", timeout=60)["product"]
        attach = {"autoAttach": True, "waitForDebuggerOnStart": True, "flatten": True, "filter": [{"type": "page"}]}
        self.send("Target.setAutoAttach", attach)

    def close(self) -> None:
        """Gives the pipes back. The browser has ended by then."""
        os.close(self.commands)

    def _read(self) -> None:
        rest = b""
        while chunk := os.read(self.events, 1 << 20):
            *messages, rest = (rest + chunk).split(b"\0")
            for raw in messages:
                message = json.loads(raw)
                if "id" in message:
                    if box := self.answers.pop(message["id"], None):
                        box.put(message)
                elif message["method"] == "Target.attachedToTarget":
                    window = ChromiumWindow(self, message["params"]["sessionId"], message["params"]["targetInfo"])
                    self.by_session[window.session] = window
                    self.windows.append(window)
                elif window := self.by_session.get(message.get("sessionId", "")):
                    window.event(message["method"], message["params"])
        os.close(self.events)
        for box in list(self.answers.values()):
            box.put({"error": {"message": "the browser has ended"}})

    def post(self, method: str, params: dict | None = None, session: str = "") -> queue.SimpleQueue:
        with self.lock:
            self.number += 1
            message = {"id": self.number, "method": method, "params": params or {}}
            if session:
                message["sessionId"] = session
            box = self.answers[self.number] = queue.SimpleQueue()
            try:
                os.write(self.commands, json.dumps(message).encode() + b"\0")
            except BrokenPipeError:
                box.put({"error": {"message": "the browser has ended"}})
        return box

    def send(self, method: str, params: dict | None = None, session: str = "", timeout: float = 30) -> dict:
        try:
            answer = self.post(method, params, session).get(timeout=timeout)
        except queue.Empty:
            raise WindowError(f"{method}: no answer in {timeout:g} s") from None
        if "error" in answer:
            raise WindowError(f"{method}: {answer['error']['message']}")
        return answer["result"]

    def window(self, number: int, seconds: float = 30) -> ChromiumWindow:
        """The first, second, ... window that was opened, once the wallet's page is in it."""
        self.started(number)
        end = time.monotonic() + seconds
        if number > 1 and not self.show and len(self.windows) < number:
            window = self._beside(self.windows[0], "about:blank")
            window.send("Page.navigate", {"url": self.options(number)[-1].removeprefix("--app=")})
        while len(self.windows) < number:
            if time.monotonic() > end:
                raise WindowError(f"no window {number} after {seconds:g} s")
            time.sleep(0.02)
        window = self.windows[number - 1]
        window.wait("document.querySelector('main h1')?.innerText", "page of the wallet", seconds)
        return window

    def cookies(self) -> list[dict]:
        """The cookies of the window's browser profile."""
        return self.windows[0].send("Network.getAllCookies")["cookies"]

    def is_private(self) -> bool:
        """Whether the wallet's window is a private one: such windows are apart from the browser's ordinary ones."""
        return self.windows[0].info["browserContextId"] != self.send("Target.getBrowserContexts")["defaultBrowserContextId"]

    def _beside(self, window: ChromiumWindow, url: str) -> ChromiumWindow:
        """Opens another window that shares its cookies with this one."""
        count, end = len(self.windows), time.monotonic() + 30
        window.run(f"void window.open({json.dumps(url)})")
        while len(self.windows) == count:
            if time.monotonic() > end:
                raise WindowError(f"{url} was not opened")
            time.sleep(0.02)
        return self.windows[-1]

    def visit(self, window: ChromiumWindow, url: str) -> ChromiumWindow:
        """Another web page, in the same private browser profile as the wallet's window."""
        self.windows.remove(other := self._beside(window, url))
        return other

    def quit(self) -> None:
        """Ends the browser, as closing its last window does."""
        self.post("Browser.close")


class ChromiumWindow(Window):
    def __init__(self, browser: Chromium, session: str, info: dict):
        self.browser, self.session, self.info = browser, session, info
        self.requests: list[str] = []  # their addresses
        self.console: list[str] = []  # what the page complains of
        for method, params in (
            ("Page.enable", {}),
            ("Runtime.enable", {}),
            ("Log.enable", {}),
            ("Network.enable", {}),
            ("Audits.enable", {}),
            ("Emulation.setFocusEmulationEnabled", {"enabled": True}),
            ("Runtime.runIfWaitingForDebugger", {}),
        ):
            browser.post(method, params, session)

    def send(self, method: str, params: dict | None = None, timeout: float = 30) -> dict:
        return self.browser.send(method, params, self.session, timeout)

    def event(self, method: str, p: dict) -> None:
        match method:
            case "Network.requestWillBeSent":
                self.requests.append(p["request"]["url"])
            case "Runtime.consoleAPICalled":
                self.console.append(f"{p['type']}: " + " ".join(str(a.get("value", a.get("description", ""))) for a in p["args"]))
            case "Runtime.exceptionThrown":
                d = p["exceptionDetails"]
                self.console.append(f"exception: {d['text']} {d.get('exception', {}).get('description', '')}")
            case "Log.entryAdded":
                self.console.append(f"{p['entry']['level']}: {p['entry']['text']} {p['entry'].get('url', '')}")
            case "Audits.issueAdded":
                if d := p["issue"]["details"].get("contentSecurityPolicyIssueDetails"):
                    self.console.append(f"refused by the page's policy: {d['violatedDirective']} {d.get('blockedURL', '')}")

    def run(self, expression: str, timeout: float = 30):
        """The value of a JavaScript expression in the page; a promise is waited for. None while the page changes."""
        end = time.monotonic() + timeout
        while True:
            try:
                how = {"awaitPromise": True, "returnByValue": True, "userGesture": True, "allowUnsafeEvalBlockedByCSP": False}
                answer = self.send("Runtime.evaluate", {"expression": expression, **how}, timeout)
                break
            except WindowError as error:  # the page went away while it was asked
                if "context" not in str(error) and "navigated" not in str(error) or time.monotonic() > end:
                    raise
        if d := answer.get("exceptionDetails"):
            raise WindowError(f"{expression[:100]}: {d.get('exception', {}).get('description', d['text'])}")
        return answer["result"].get("value")

    def _press(self, find: str, name: str) -> None:
        place = f"""(async () => {{
          const e = {find};
          if (!e) return null;
          e.scrollIntoView({{ block: "center", behavior: "instant" }});
          await new Promise((next) => setTimeout(next, 30));
          const r = e.getBoundingClientRect(), x = r.x + r.width / 2, y = r.y + r.height / 2;
          return e.contains(document.elementFromPoint(x, y)) ? [x, y] : null;
        }})()"""
        end = time.monotonic() + 10
        while not (at := self.run(place)):
            if time.monotonic() > end:
                raise WindowError(f"the button {name!r} cannot be reached with the mouse")
            time.sleep(0.05)
        for step, button, count in (("mouseMoved", "none", 0), ("mousePressed", "left", 1), ("mouseReleased", "left", 1)):
            self.browser.post("Input.dispatchMouseEvent", {"type": step, "x": at[0], "y": at[1], "button": button, "clickCount": count}, self.session)

    def _type(self, text: str) -> None:
        if text:
            self.send("Input.insertText", {"text": text})
        else:
            self._key("Delete", 46)

    def _key(self, key: str, code: int, text: str = "") -> None:
        for step in ("keyDown", "keyUp"):
            self.send("Input.dispatchKeyEvent", {"type": step, "key": key, "code": key, "windowsVirtualKeyCode": code, "text": text if step == "keyDown" else ""})

    def enter(self) -> None:
        """Presses the Enter key."""
        self._key("Enter", 13, "\r")

    def picture(self, file: Path, width: int = 900, dark: bool = False) -> None:
        """Writes a picture of the whole page into a .png file."""
        self.send("Emulation.setEmulatedMedia", {"features": [{"name": "prefers-color-scheme", "value": "dark" if dark else "light"}]})
        self.send("Emulation.setDeviceMetricsOverride", {"width": width, "height": 900, "deviceScaleFactor": 1, "mobile": False})
        self.run("new Promise(next => requestAnimationFrame(() => requestAnimationFrame(next)))")
        height = self.send("Page.getLayoutMetrics")["cssContentSize"]["height"]
        clip = {"x": 0, "y": 0, "width": width, "height": height, "scale": 1}
        data = self.send("Page.captureScreenshot", {"format": "png", "captureBeyondViewport": True, "clip": clip})["data"]
        file.write_bytes(base64.b64decode(data))
        self.send("Emulation.clearDeviceMetricsOverride")
        self.send("Emulation.setEmulatedMedia", {"features": []})

    def reload(self) -> None:
        self.run("window.beforeReload = true")
        self.browser.post("Page.reload", {}, self.session)
        self.wait("!window.beforeReload && document.querySelector('main h1')?.innerText", "page after loading it again")

    def goes_to(self, url: str) -> bool:
        """Leaves the wallet's page for another address, and says whether the browser gets there."""
        return "errorText" not in self.send("Page.navigate", {"url": url})

    def close(self) -> None:
        self.browser.post("Target.closeTarget", {"targetId": self.info["targetId"]})


# ---------------------------------------------------------------------------------------- Firefox
class Firefox(_Browser):
    kind = "firefox"

    def connect(self, wanted, seconds: float = 60) -> None:
        """Waits for the browser. `wanted` says whether it can still come."""
        end = time.monotonic() + seconds
        self.started(1, seconds)
        options = self.options()
        port = Path(options[options.index("--profile") + 1], "MarionetteActivePort")
        while not port.is_file() or not port.read_text():
            if time.monotonic() > end or not wanted():
                raise WindowError("Firefox does not take part")
            time.sleep(0.05)
        self.socket = socket.create_connection(("127.0.0.1", int(port.read_text())), timeout=60)
        self.input, self.number, self.lock = self.socket.makefile("rb"), 0, threading.RLock()
        self._message()
        self.version = "Firefox/" + self.send("WebDriver:NewSession", {"capabilities": {}})["capabilities"]["browserVersion"]
        self.handles: list[str] = []

    def close(self) -> None:
        self.socket.close()

    def _message(self):
        size = b""
        while (byte := self.input.read(1)) != b":":
            if not byte:
                raise WindowError("the browser has ended")
            size += byte
        if len(data := self.input.read(int(size))) < int(size):
            raise WindowError("the browser has ended")
        return json.loads(data)

    def send(self, command: str, params: dict | None = None):
        with self.lock:
            self.number += 1
            data = json.dumps([0, self.number, command, params or {}]).encode()
            try:
                self.socket.sendall(b"%d:%s" % (len(data), data))
                _, _, error, result = self._message()
            except OSError as problem:
                raise WindowError(f"the browser has ended: {problem}") from None
        if error:
            raise WindowError(f"{command}: {error['message']}")
        return result.get("value", result) if isinstance(result, dict) else result

    def window(self, number: int, seconds: float = 30) -> FirefoxWindow:
        """The first, second, ... window that was opened, once the wallet's page is in it."""
        self.started(number)
        end = time.monotonic() + seconds
        if number > 1 and not self.show and len(self.handles) < number:
            self.send("WebDriver:SwitchToWindow", {"handle": self.send("WebDriver:NewWindow", {"type": "window"})["handle"]})
            self.send("WebDriver:Navigate", {"url": self.options(number)[-1]})
        while len(self.handles) < number:
            if time.monotonic() > end:
                raise WindowError(f"no window {number} after {seconds:g} s")
            for handle in self.send("WebDriver:GetWindowHandles"):  # there may be others, such as an empty tab
                if handle not in self.handles:
                    self.send("WebDriver:SwitchToWindow", {"handle": handle})
                    if self.send("WebDriver:GetCurrentURL").startswith("http://127.0.0.1:"):
                        self.handles.append(handle)
            time.sleep(0.05)
        window = FirefoxWindow(self, self.handles[number - 1])
        window.wait("document.querySelector('main h1')?.innerText", "page of the wallet", seconds)
        return window

    def is_private(self) -> bool:
        """Whether the current window is a private one."""
        self.send("Marionette:SetContext", {"value": "chrome"})
        try:
            utils = 'ChromeUtils.importESModule("resource://gre/modules/PrivateBrowsingUtils.sys.mjs").PrivateBrowsingUtils'
            return self.send("WebDriver:ExecuteScript", {"script": f"return {utils}.isWindowPrivate(window)", "args": []})
        finally:
            self.send("Marionette:SetContext", {"value": "content"})

    def quit(self) -> None:
        """Ends the browser, as closing its last window does."""
        try:
            self.send("Marionette:Quit", {"flags": ["eAttemptQuit"]})
        except WindowError:
            pass


class FirefoxWindow(Window):
    def __init__(self, browser: Firefox, handle: str):
        self.browser, self.handle = browser, handle

    def send(self, command: str, params: dict | None = None):
        with self.browser.lock:
            self.browser.send("WebDriver:SwitchToWindow", {"handle": self.handle})
            return self.browser.send(command, params)

    def run(self, expression: str, timeout: float = 30):
        """The value of a JavaScript expression in the page; a promise is waited for. None while the page changes."""
        end = time.monotonic() + timeout
        while True:
            try:
                return self.send("WebDriver:ExecuteScript", {"script": f"return ({expression})", "args": []})
            except WindowError as error:
                if "ocument" not in str(error) and "unload" not in str(error) or time.monotonic() > end:
                    raise
                time.sleep(0.05)

    def _press(self, find: str, name: str) -> None:
        with self.browser.lock:
            [element] = self.run(find).values()
            try:
                self.send("WebDriver:ElementClick", {"id": element})
            except WindowError:
                if name != "Quit":  # the wallet may have closed the browser before it answers. The checks look at that
                    raise

    def _type(self, text: str) -> None:
        with self.browser.lock:
            [element] = self.run("document.activeElement").values()
            self.send("WebDriver:ElementClear", {"id": element})
            if text:
                self.send("WebDriver:ElementSendKeys", {"id": element, "text": text})

    def enter(self) -> None:
        """Presses the Enter key."""
        with self.browser.lock:
            [element] = self.run("document.activeElement").values()
            self.send("WebDriver:ElementSendKeys", {"id": element, "text": "\ue007"})

    def reload(self) -> None:
        self.send("WebDriver:Refresh")
        self.wait("document.querySelector('main h1')?.innerText", "page after loading it again")

    def goes_to(self, url: str) -> bool:
        """Leaves the wallet's page for another address, and says whether the browser gets there."""
        try:
            self.send("WebDriver:Navigate", {"url": url})
        except WindowError as error:
            return "neterror" not in str(error)
        return True

    def close(self) -> None:
        self.send("WebDriver:CloseWindow")


if __name__ == "__main__":
    stand_in(*sys.argv[1:])
