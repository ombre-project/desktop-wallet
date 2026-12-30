/** The part of a screen with Ombre's programs: which ones there are, and whether they run. */
import type { Screen } from "./app";
import { h, put, write } from "./dom";
import { fold } from "./parts";
import type { Phase, Program, State } from "./protocol";

export const NODE = "ombred",
  WALLET = "ombre-wallet-rpc",
  TOOL = "ombre-wallet-cli"; // it runs for a moment, when there is something to do for it

const ABOUT: Record<string, string> = {
  [NODE]: "The node. It keeps Ombre's chain, if it is switched on.",
  [WALLET]: "The wallet program. It works with the open wallet, and runs as long as this window is open.",
  [TOOL]: "The tool for files with key images, which wallets that sign offline exchange.",
};

const PHASES: Record<Phase, string> = {
  "": "Looking for it…",
  missing: "Not found",
  stopped: "Not running",
  starting: "Starting…",
  running: "Running",
  stopping: "Stopping…",
};

/** What a program printed before it stopped, folded away. */
export class Said {
  private readonly lines = h("pre", { dir: "ltr" });
  readonly element = h("details", { hidden: true }, h("summary", {}, "What it said last"), this.lines);

  update(lines: string[]): void {
    write(this.lines, lines.join("\n"));
    this.element.hidden = !lines.length;
  }
}

/** One program. Its parts stay while the state changes, so that what somebody has unfolded stays open. */
class Row {
  private readonly phase = h("span", { class: "phase" });
  private readonly version = h("p", { class: "hint" });
  private readonly problem = h("p", { class: "problem" });
  readonly element: HTMLElement;

  constructor(name: string) {
    this.element = h(
      "li",
      {},
      h("div", { class: "head" }, h("strong", {}, name), " ", this.phase),
      h("p", { class: "hint" }, ABOUT[name] ?? ""),
      this.version,
      this.problem,
    );
  }

  update({ name, phase, version, problem }: Program): void {
    write(this.phase, name === TOOL && phase === "stopped" ? "Found" : PHASES[phase]);
    this.phase.classList.toggle("on", phase === "running");
    write(this.version, version && `Version ${version}`);
    write(this.problem, problem);
  }
}

export function programsPart(): Required<Screen> {
  const rows = new Map<string, Row>();
  const list = h("ul", { class: "programs" });
  const place = h("code", { dir: "ltr" });
  const offline = h("p", { class: "hint" });
  return {
    element: fold(
      "Ombre's programs",
      "They come with the wallet and do the work. The wallet starts and stops them.",
      list,
      h("p", { class: "hint" }, "They are in ", place),
      offline,
    ),
    update({ programs, folder, offline: isOffline }: State) {
      if (rows.size !== programs.length) {
        for (const { name } of programs) rows.set(name, new Row(name));
        put(list, ...[...rows.values()].map((row) => row.element));
      }
      for (const program of programs) rows.get(program.name)?.update(program);
      write(place, folder);
      write(offline, isOffline ? "The wallet was started with --offline: they connect to no other computer." : "");
    },
  };
}
