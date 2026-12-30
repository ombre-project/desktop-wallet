/** What the page and the wallet program say to each other: internal/app/app.go and nodes.go have the other side. */

export type Phase = "" | "missing" | "stopped" | "starting" | "running" | "stopping"; // "": the wallet still looks for it

/** One of Ombre's programs. */
export interface Program {
  name: string;
  version: string;
  phase: Phase;
  problem: string; // what went wrong, or ""
  lines: string[]; // the last that it printed before that
}

/** How far a node is, once it has said so (`known`). */
export interface Report {
  known: boolean;
  blocks: number; // that it has
  of: number; // that there are, while it loads them and knows how many
  ready: boolean; // it has compared its chain with that of others, and has all blocks
  problem: string; // why it gives no answer, or ""
  used: boolean; // the wallet gets its blocks from it
}

/** The node on this computer. The program is among `programs`, as ombred. */
export interface Own extends Report {
  on: boolean;
  folder: string; // for the chain, or "" for the usual one
  usual: string;
  prune: boolean; // it keeps only what wallets need
  peers: string[]; // nodes that it connects to besides those that it finds
  others: number; // nodes that it is connected to
  missing: string[]; // of the peers: their names were not found
  size: number; // bytes
  free: number;
}

/** A node of the list. */
export interface Node extends Report {
  address: string;
  place: "here" | "near" | "onion" | "internet";
  on: boolean;
  asking: boolean;
}

export interface State {
  version: string; // of the wallet
  network: "mainnet" | "testnet" | "stagenet";
  offline: boolean; // the wallet and Ombre's programs connect to no other computer
  notice: string; // something that a person has to know, or ""
  leaving: boolean; // the wallet is being closed
  own: Own;
  nodes: Node[]; // in the order in which the wallet tries them
  proxy: string; // for those that are not near, or ""
  folder: string; // where Ombre's programs are
  programs: Program[];
}

/** What the page can ask for, and what goes with it. */
export interface Calls {
  quit: {};
  again: {}; // what has failed is to start again
  own: { on: boolean };
  chain: { folder: string; prune: boolean; peers: string[] };
  add: { address: string };
  change: { address: string; to: string };
  remove: { address: string };
  switch: { address: string; on: boolean };
  first: { address: string };
  ask: {}; // all nodes of the list, at once
  proxy: { address: string };
}
