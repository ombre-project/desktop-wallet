/** The screen with Ombre's programs: which ones there are, and whether they run. */
import type { Screen } from "./app";
import { h, put, write } from "./dom";
import type { Host } from "./host";
import { button, buttons } from "./parts";
import type { Program, State } from "./protocol";

const TOOL = "ombre-wallet-cli"; // it runs for a moment, when there is something to do for it

const ABOUT: Record<string, string> = {
  ombred: "The node. It keeps Ombre's chain.",
  "ombre-wallet-rpc": "The wallet program. It works with the open wallet.",
  [TOOL]: "The tool for files with key images, which wallets that sign offline exchange.",
};

function phase({ name, phase }: Program): string {
  switch (phase) {
    case "":
      return "Looking for it…";
    case "missing":
      return "Not found";
    case "stopped":
      return name === TOOL ? "Found" : "Not running";
    case "starting":
      return "Starting…";
    case "running":
      return "Running";
    case "stopping":
      return "Stopping…";
  }
}

/** One program. Its parts stay while the state changes, so that what somebody has unfolded stays open. */
class Row {
  private readonly phase = h("span", { class: "phase" });
  private readonly version = h("p", { class: "hint" });
  private readonly problem = h("p", { class: "problem", role: "alert" });
  private readonly lines = h("pre", { dir: "ltr" });
  private readonly said = h("details", { hidden: true }, h("summary", {}, "What it said last"), this.lines);
  readonly element: HTMLElement;

  constructor(name: string) {
    this.element = h(
      "li",
      {},
      h("div", { class: "head", role: "status" }, h("strong", {}, name), " ", this.phase), // read out with the name
      h("p", { class: "hint" }, ABOUT[name] ?? ""),
      this.version,
      this.problem,
      this.said,
    );
  }

  update(program: Program): void {
    write(this.phase, phase(program));
    this.phase.classList.toggle("on", program.phase === "running");
    write(this.version, program.version && `Version ${program.version}`);
    write(this.problem, program.problem);
    write(this.lines, program.lines.join("\n"));
    this.said.hidden = !program.lines.length;
  }
}

export function programsScreen(host: Host): Screen {
  const rows = new Map<string, Row>();
  const list = h("ul", { class: "programs" });
  const place = h("code", { dir: "ltr" });
  const hint = h("p", { class: "hint" });
  const problem = h("p", { class: "problem", role: "alert" });
  const ask = (what: "start" | "stop") => async () => {
    write(problem, "");
    try {
      await host.call(what);
    } catch (error) {
      write(problem, (error as Error).message);
    }
  };
  const start = button("Start", ask("start"), "main");
  const stop = button("Stop", ask("stop"));
  return {
    element: h(
      "main",
      {},
      h("h1", { tabIndex: -1 }, "Ombre's programs"),
      h(
        "p",
        { class: "lead" },
        "The wallet works with three programs of Ombre. This first version starts and stops them. Wallets come with the next ones.",
      ),
      list,
      h("p", { class: "hint" }, "They are in ", place),
      hint,
      problem,
      buttons(start, stop),
    ),
    update({ programs, folder, offline, wanted, leaving }: State) {
      if (rows.size !== programs.length) {
        for (const { name } of programs) rows.set(name, new Row(name));
        put(list, ...[...rows.values()].map((row) => row.element));
      }
      for (const program of programs) rows.get(program.name)?.update(program);
      const servers = programs.filter(({ name }) => name !== TOOL);
      const still = servers.every((program) => program.phase === "stopped");
      write(place, folder);
      write(
        hint,
        offline
          ? "The wallet was started with --offline: they connect to no other computer."
          : "This version starts them only when the wallet was started with --offline.",
      );
      start.disabled = !offline || wanted || leaving || !still;
      stop.disabled = !wanted || leaving;
    },
  };
}
