/** The screen with the nodes: where the wallet gets its blocks. */
import type { Screen } from "./app";
import { h, put, write } from "./dom";
import type { Host } from "./host";
import { Band, button, buttons, bytes, change, check, count, field, fold, form, number, plainInput, Wrong } from "./parts";
import { NODE, programsPart, Said, WALLET } from "./programs";
import type { Node, Report, State } from "./protocol";

type Part = Required<Screen>;

/** How far a node is, as the end of a sentence about it. */
function howFar({ blocks, of, ready }: Report): string {
  if (ready) return blocks === 1 ? "It has all blocks: there is only the first one so far." : `It has all ${number(blocks)} blocks.`;
  if (of > blocks) return `It has ${number(blocks)} of ${number(of)} blocks.`;
  return `It has ${count(blocks, "block")}, but has not heard from another node yet whether that is all.`;
}

/** What the wallet does now. */
function summary({ own, nodes, programs }: State): string {
  const used = nodes.find((node) => node.used);
  if (own.used)
    return own.ready
      ? "The wallet uses the node on this computer."
      : "The wallet uses the node on this computer, which does not have all blocks yet.";
  if (used) {
    const until = own.on ? " until the node on this computer has all blocks" : "";
    return used.ready
      ? `The wallet uses ${used.address}${until}.`
      : `The wallet uses ${used.address}, which does not have all blocks yet.`;
  }
  if (!own.on && !nodes.some((node) => node.on))
    return "The wallet has no node yet. Start one on this computer, or add one of somebody else.";
  const { phase, problem } = programs.find(({ name }) => name === NODE)!;
  if (nodes.some((node) => node.asking) || (own.on && phase !== "missing" && phase !== "running" && !problem))
    return "Looking for a node that the wallet can use…";
  return "No node can be used now.";
}

// --------------------------------------------------------------------------------------- on this computer

function ownPart(host: Host): Part {
  const phase = h("p", { class: "state", tabIndex: -1 }),
    more = h("p", { class: "hint" }),
    problem = h("p", { class: "problem", role: "alert" }),
    said = new Said(),
    band = new Band();
  const ask = async (on: boolean, again = false) => {
    try {
      if (again) await host.call("again", {});
      else await host.call("own", { on });
    } catch (error) {
      write(problem, (error as Error).message);
    }
  };
  const start = button("Start it", () => void ask(true), "main");
  const again = button("Start it again", () => void ask(true, true), "main");
  const stop = button("Stop it", () => void ask(false));
  const settings = chainSettings(host);
  return {
    element: h(
      "section",
      { class: "own" },
      h("h2", {}, "On this computer"),
      h(
        "p",
        {},
        "The most private way: your wallet asks nobody else. The node loads and checks the whole chain first, which can take hours and many gigabytes. It runs as long as the wallet is open, and goes on where it stopped.",
      ),
      band.element,
      phase,
      more,
      problem,
      said.element,
      buttons(start, again, stop),
      settings.element,
    ),
    update(state) {
      const { own, leaving, offline } = state;
      const program = state.programs.find(({ name }) => name === NODE)!;
      const runs = program.phase === "running",
        failed = program.phase === "stopped" && own.on && program.problem !== "";
      const phases = {
        "": "Looking for its program…",
        missing: `Its program, ${NODE}, cannot be used.`,
        stopped: failed ? "" : own.on ? "Starting…" : "It is switched off.",
        starting: "Starting…",
        running: own.known ? howFar(own) : "",
        stopping: "Stopping: it stores what it has. This can take a moment.",
      };
      write(phase, phases[program.phase]);
      band.element.hidden = !(runs && own.known && own.of > own.blocks);
      if (!band.element.hidden) band.show(own.blocks / own.of, "Part of the chain that the node on this computer has");
      const others = offline
        ? "It connects to no other node, because the wallet was started with --offline."
        : own.others
          ? `It is connected to ${count(own.others, "other node")}.`
          : own.ready
            ? "It has no connection to another node now."
            : `It has found no other node so far.${own.missing.length ? ` These names are unknown: ${own.missing.join(", ")}.` : ""}`;
      write(more, runs && own.known ? `${others} The chain takes ${bytes(own.size)}, and ${bytes(own.free)} are free there.` : "");
      write(problem, program.problem || own.problem);
      said.update(program.lines);
      change([start, again, stop], phase, () => {
        start.hidden = own.on;
        start.disabled = leaving || program.phase !== "stopped";
        again.hidden = !failed;
        again.disabled = leaving;
        stop.hidden = !own.on;
        stop.disabled = leaving;
      });
      settings.update(state);
    },
  };
}

function chainSettings(host: Host): Part {
  const folder = field(
    "Folder for the chain",
    plainInput(),
    "Its whole path. In another folder the node begins again with the first block, unless there is a chain in it already.",
  );
  const prune = check(
    "Keep only what wallets need",
    "That takes about a third of the space. A chain that is in the folder already is shortened too, and only loading it again brings the rest back.",
  );
  const peers = field(
    "Other nodes to begin with",
    plainInput(),
    "Only if it finds none by itself. One looks like node.example.org, and several stand with spaces between them. Wallets ask another address.",
  );
  let drawn = "",
    usual = "";
  const note = h("p", { class: "hint", role: "status" });
  const element = fold(
    "Its settings",
    "Where the chain is, how much of it the node keeps, and which other nodes it knows.",
    form([folder.row, prune.row, peers.row, note], "Save", "Saving…", async () => {
      write(note, "");
      const path = folder.input.value.trim();
      try {
        await host.call("chain", {
          folder: path === usual ? "" : path,
          prune: prune.input.checked,
          peers: peers.input.value.split(/[\s,]+/).filter(Boolean),
        });
      } catch (error) {
        const text = (error as Error).message;
        throw text.includes("address of another node") || text.includes("more than") ? new Wrong(peers, text) : new Wrong(folder, text);
      }
      drawn = "";
      write(note, "The settings are saved. A node that runs starts again with them.");
    }),
  );
  return {
    element,
    update({ own }) {
      const now = JSON.stringify([own.folder, own.usual, own.prune, own.peers]);
      if (now === drawn) return; // as long as nothing has changed, what somebody writes there stays
      drawn = now;
      usual = own.usual;
      folder.input.value = own.folder || own.usual;
      prune.input.checked = own.prune;
      peers.input.value = own.peers.join(" ");
    },
  };
}

// --------------------------------------------------------------------------------------- of others

const PLACES: Record<Node["place"], string> = {
  here: "On this computer.",
  near: "In your own network.",
  onion: "Through Tor.",
  internet: "On the internet, with https.",
};

/** One node of the list. Its parts stay while the state changes: a button keeps the focus, and an address that somebody
 *  is changing is not touched. */
class Row {
  private readonly used = h("em", {}, " in use");
  private readonly hint = h("span", { class: "hint" });
  private readonly problem = h("span", { class: "problem" });
  private readonly first = button("Use it first", () => this.ask("first"));
  private readonly toggle = button("", () => this.ask("switch"));
  private readonly edits = button("Change", () => this.edit());
  private readonly place = h("div");
  private readonly acts = buttons(this.first, this.toggle, this.edits, button("Remove", () => this.ask("remove")));
  readonly name: HTMLElement;
  readonly element: HTMLElement;
  private on = true;

  constructor(
    private readonly host: Host,
    private readonly address: string,
    private readonly complain: (problem: string) => void,
  ) {
    this.name = h("strong", { dir: "ltr", tabIndex: -1 }, address);
    this.element = h("li", {}, this.name, this.used, this.hint, this.problem, this.place);
    put(this.place, this.acts);
  }

  private async ask(what: "first" | "switch" | "remove"): Promise<void> {
    const { address } = this;
    try {
      this.complain("");
      if (what === "switch") await this.host.call("switch", { address, on: !this.on });
      else await this.host.call(what, { address });
    } catch (error) {
      this.complain((error as Error).message);
    }
  }

  private edit(): void {
    const { address } = this;
    const to = field("Address of the node", plainInput(address));
    const close = () => {
      put(this.place, this.acts);
      this.edits.focus();
    };
    const all = form(
      [to.row],
      "Save the address",
      "Saving…",
      async () => {
        try {
          await this.host.call("change", { address, to: to.input.value });
          close(); // if it is another one, this row goes and one with the new address comes
        } catch (error) {
          throw new Wrong(to, (error as Error).message);
        }
      },
      button("Cancel", close),
    );
    put(this.place, all);
    to.input.focus();
  }

  update(node: Node, isFirst: boolean): void {
    this.on = node.on;
    this.used.hidden = !node.used;
    change([this.first, this.toggle], this.name, () => (this.first.hidden = isFirst && node.on));
    write(this.toggle, node.on ? "Switch off" : "Switch on");
    const said = !node.on
      ? "Switched off."
      : node.known
        ? howFar(node)
        : node.asking
          ? "Asking it…"
          : node.problem
            ? ""
            : "Not asked: the wallet does not need it now.";
    write(this.hint, `${PLACES[node.place]} ${said}`.trim());
    write(this.problem, node.on ? node.problem : "");
  }
}

function listPart(host: Host): Part {
  const rows = new Map<string, Row>();
  const list = h("ul", { class: "nodes" });
  const problem = h("p", { class: "problem", role: "alert" });
  const complain = (text: string) => write(problem, text);
  let asked = false;
  const ask = button("Ask them all", async () => {
    asked = true; // until all have answered
    write(ask, "Asking them…");
    complain("");
    await host.call("ask", {}).catch((error: Error) => complain(error.message));
  });
  const address = field(
    "Address of a node",
    plainInput(),
    "On the internet https://node.example.org, or in your own network an address like 192.168.1.10.",
  );
  const add = form([address.row], "Add this node", "Adding it…", async () => {
    try {
      await host.call("add", { address: address.input.value });
    } catch (error) {
      throw new Wrong(address, (error as Error).message);
    }
    address.input.value = "";
  });
  return {
    element: h(
      "section",
      {},
      h("h2", {}, "Nodes of others"),
      h(
        "p",
        {},
        "The wallet uses the first one that has all blocks, from the top. A node sees your internet address and when you pay, but not your balance or your addresses.",
      ),
      list,
      problem,
      buttons(ask),
      add,
    ),
    update({ nodes, leaving }) {
      const order: HTMLElement[] = [];
      const gone = new Set(rows.keys());
      nodes.forEach((node, i) => {
        let row = rows.get(node.address);
        if (!row) rows.set(node.address, (row = new Row(host, node.address, complain)));
        gone.delete(node.address);
        row.update(node, i === 0);
        order.push(row.element);
      });
      for (const one of gone) rows.delete(one);
      if (order.length !== list.children.length || order.some((element, i) => list.children[i] !== element)) {
        const at = document.activeElement as HTMLElement | null;
        const place = [...list.children].findIndex((element) => element.contains(at));
        put(list, ...order); // that takes the focus away, also from a button that is still there
        if (place >= 0 && list.contains(at)) at!.focus();
        else if (place >= 0) (list.children[Math.min(place, order.length - 1)]?.querySelector("strong") ?? address.input).focus();
      }
      const waits = nodes.some((node) => node.asking);
      asked &&= waits;
      write(ask, asked ? "Asking them…" : "Ask them all");
      change([ask], address.input, () => {
        ask.disabled = leaving;
        ask.hidden = !nodes.some((node) => node.on);
      });
    },
  };
}

function proxyPart(host: Host): Part {
  let drawn: string | undefined;
  const address = field(
    "Address of a SOCKS5 proxy",
    plainInput(),
    "That of Tor is 127.0.0.1:9050, and that of the Tor Browser 127.0.0.1:9150.",
  );
  const use = async (to: string) => {
    try {
      await host.call("proxy", { address: to });
    } catch (error) {
      throw new Wrong(address, (error as Error).message);
    }
  };
  const none: HTMLButtonElement = button("Use no proxy", () => {
    address.complain("");
    void use("").catch((error: Error) => address.complain(error.message));
  });
  const now = h("p", { class: "hint", role: "status" });
  return {
    element: fold(
      "Tor or another proxy",
      "Then the nodes of others do not see your internet address.",
      h(
        "p",
        {},
        "The wallet asks the nodes of others through the proxy, except those in your own network. The node on this computer does not use it: it connects to other nodes directly.",
      ),
      form(
        [address.row, now],
        "Use this proxy",
        "Saving…",
        async () => {
          if (!address.input.value.trim()) throw new Wrong(address, "Enter the address of the proxy.");
          await use(address.input.value);
        },
        none,
      ),
    ),
    update({ proxy, leaving }) {
      change([none], address.input, () => {
        none.hidden = !proxy;
        none.disabled = leaving;
      });
      write(now, proxy ? `In use: ${proxy}` : "");
      if (proxy === drawn) return;
      drawn = proxy;
      address.input.value = proxy;
    },
  };
}

// --------------------------------------------------------------------------------------- all of them

export function nodesScreen(host: Host): Screen {
  const now = h("p", { class: "lead", role: "status" });
  const why = h("p", { class: "problem", role: "alert", tabIndex: -1 }),
    said = new Said();
  const again = button("Start it again", () => void host.call("again", {}).catch((error: Error) => write(why, error.message)), "main");
  const trouble = h("div", { hidden: true }, why, said.element, buttons(again)); // nothing works without the wallet program
  const parts = [ownPart(host), listPart(host), proxyPart(host), programsPart()];
  return {
    element: h("main", {}, h("h1", { tabIndex: -1 }, "Nodes"), now, trouble, ...parts.map((part) => part.element)),
    update(state) {
      write(now, summary(state));
      const { phase, problem, lines } = state.programs.find(({ name }) => name === WALLET)!;
      trouble.hidden = !problem;
      write(why, problem && `The wallet program does not work. ${problem}`);
      said.update(lines);
      change([again], why, () => {
        again.hidden = phase !== "stopped";
        again.disabled = state.leaving;
      });
      for (const part of parts) part.update(state);
    },
  };
}
