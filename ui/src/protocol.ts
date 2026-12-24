/** What the page and the wallet program say to each other: internal/app/app.go has the other side. */

export type Phase = "" | "missing" | "stopped" | "starting" | "running" | "stopping"; // "": the wallet still looks for it

export interface Program {
  name: string;
  version: string;
  phase: Phase;
  problem: string; // what went wrong, or ""
  lines: string[]; // the last that it printed before that
}

export interface State {
  version: string; // of the wallet
  network: "mainnet" | "testnet" | "stagenet";
  offline: boolean; // Ombre's programs connect to no other computer
  folder: string; // where Ombre's programs are
  wanted: boolean; // they are to run
  leaving: boolean; // the wallet is being closed
  programs: Program[];
}

/** What the page can ask for. */
export type Call = "start" | "stop" | "quit";
