/**
 * The page's connection to the wallet program on this computer, which serves the page and runs Ombre's programs
 * (internal/bridge). It answers this window only. While the connection is open, the wallet knows that its window is.
 */
import type { Calls, State } from "./protocol";

/** A sentence for the person who uses the page. */
export class Problem extends Error {}

/** Why there is no connection any more: the wallet was closed, a newer window has it, or it is gone. */
export type Ending = "closed" | "moved" | "lost";

const PATIENCE = 4_000; // ms without a connection, until it counts as lost

export class Host {
  constructor(changed: (state: State) => void, ended: (how: Ending) => void) {
    const events = new EventSource("/events");
    let waiting = 0,
      over = false;
    const end = (how: Ending) => {
      if (over) return;
      over = true;
      clearTimeout(waiting);
      events.close();
      ended(how);
    };
    events.onopen = () => clearTimeout(waiting);
    events.onmessage = ({ data }: MessageEvent<string>) => {
      const state = JSON.parse(data) as State | null;
      if (state) changed(state);
    };
    events.addEventListener("end", ({ data }: MessageEvent<string>) => end(data === "moved" ? "moved" : "closed"));
    events.onerror = () => {
      if (events.readyState === EventSource.CLOSED) return end("lost"); // it was refused
      clearTimeout(waiting); // the browser connects again by itself
      waiting = window.setTimeout(() => end("lost"), PATIENCE);
    };
  }

  /** Asks the wallet for something. What comes of it is in the next states. */
  async call<Name extends keyof Calls>(name: Name, what: Calls[Name]): Promise<void> {
    let answer: { problem?: string };
    try {
      const got = await fetch(`/call/${name}`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(what),
      });
      if (!got.ok) throw new Error(String(got.status));
      answer = await got.json();
    } catch {
      throw new Problem("The wallet does not answer.");
    }
    if (answer.problem) throw new Problem(answer.problem);
  }
}
