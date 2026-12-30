/**
 * The page of Ombre's desktop wallet. It shows what the wallet program tells it, and asks it for what somebody presses.
 * It talks to nobody else: its window cannot reach anything but the wallet.
 */
import { h, put, write } from "./dom";
import { Ending, Host } from "./host";
import { nodesScreen } from "./nodes";
import { Band, button, buttons, message } from "./parts";
import type { State } from "./protocol";

export interface Screen {
  element: HTMLElement;
  update?(state: State): void; // called with every state of the wallet
}

const ENDINGS: Record<Ending, [title: string, text: string]> = {
  closed: ["The wallet is closed", "You can close this window."],
  moved: [
    "The wallet is in another window",
    "It was started again, and the newer window has it now. You can close this one.",
  ],
  lost: [
    "The wallet has stopped",
    "Ombre's programs were asked to store what they have, and to stop. Close this window and start the wallet again.",
  ],
};

class App {
  private state?: State;
  private shown?: Screen;
  private readonly testnet = h("p", { class: "testnet", hidden: true });
  private readonly notice = h("p", { class: "notice", role: "status" });
  private readonly version = h("span");
  private readonly quit = button("Quit", () => void this.leave(), "lock");
  private readonly licences = button("Licences", () => void this.showLicences(), "quiet");
  private readonly place = h("div");
  private readonly host = new Host(
    (state) => this.changed(state),
    (how) => this.ended(how),
  );

  constructor(root: HTMLElement) {
    put(
      root,
      h("header", {}, new Band().element, h("div", { class: "top" }, h("p", { class: "brand" }, "Ombre wallet"), this.quit)),
      this.testnet,
      this.notice,
      this.place,
      h("footer", {}, h("p", {}, this.version, "Source code: sourceforge.net/p/ombre/desktop-wallet. ", this.licences)),
    );
  }

  private home(): void {
    this.show(nodesScreen(this.host));
  }

  private show(screen: Screen): void {
    this.shown = screen;
    if (this.state) screen.update?.(this.state);
    put(this.place, screen.element);
    scrollTo(0, 0);
    screen.element.querySelector<HTMLElement>("h1")?.focus({ preventScroll: true });
  }

  private changed(state: State): void {
    this.state = state;
    write(this.version, `Version ${state.version}. `);
    this.testnet.hidden = state.network === "mainnet";
    write(this.testnet, `This is Ombre's ${state.network}: its coins are for trying things out and have no value.`);
    this.quit.disabled = state.leaving;
    write(this.quit, state.leaving ? "Closing…" : "Quit");
    write(this.notice, state.leaving ? "The wallet is closing. Ombre's programs store what they have." : state.notice);
    if (this.shown) this.shown.update?.(state);
    else this.home();
  }

  private async leave(): Promise<void> {
    try {
      await this.host.call("quit", {});
    } catch (error) {
      write(this.notice, (error as Error).message);
    }
  }

  private async showLicences(): Promise<void> {
    const back = button("Back", () => this.home());
    const text = await fetch("/licenses.txt").then((got) => got.text());
    this.show({ element: message("Licences", "Of this wallet and of what is in it.", buttons(back), h("pre", { class: "small" }, text)) });
  }

  private ended(how: Ending): void {
    this.quit.hidden = this.licences.hidden = true;
    write(this.notice, "");
    this.show({ element: message(...ENDINGS[how]) });
  }
}

const root = document.getElementById("page")!;
if (!("fromBase64" in Uint8Array) || !CSS.supports("color", "light-dark(red, red)"))
  put(
    root,
    message("Ombre wallet", "This browser is too old for the wallet. Use a current Chrome, Firefox or Opera, of 2026 or later."),
  );
else new App(root);
