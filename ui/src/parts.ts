/** Pieces of the page that its screens share, most of them as in the web wallet (site/src/parts.ts there). */
import { Child, h, write } from "./dom";
import { Problem } from "./host";

export const number = (n: number) => n.toLocaleString("en-US");
export const count = (n: number, one: string, many = `${one}s`) => `${number(n)} ${n === 1 ? one : many}`;

/** A number of bytes, as disks are sold. */
export function bytes(n: number): string {
  let unit = "MB",
    size = n / 1e6;
  for (const next of ["GB", "TB"])
    if (size >= 1000) {
      size /= 1000;
      unit = next;
    }
  return size < 1 ? "less than 1 MB" : `${size.toLocaleString("en-US", { maximumFractionDigits: size < 10 ? 1 : 0 })} ${unit}`;
}

// --------------------------------------------------------------------------------------- buttons

export function button(label: string, act: () => void, kind = ""): HTMLButtonElement {
  return h("button", { type: "button", class: kind, onclick: act }, label);
}

export const buttons = (...inside: Child[]) => h("div", { class: "buttons" }, ...inside);

/** Changes which of some buttons there are, or which can be pressed. If one of them has the focus and loses it that way, the
 *  first of the others gets it, or else the text `instead`: people who use the keyboard keep their place. */
export function change(some: HTMLButtonElement[], instead: HTMLElement, how: () => void): void {
  const held = some.some((one) => one === document.activeElement);
  how();
  const good = (one: HTMLButtonElement) => !one.hidden && !one.disabled;
  if (held && !some.some((one) => one === document.activeElement && good(one))) (some.find(good) ?? instead).focus();
}

/** A screen that only says something. */
export const message = (title: string, text: string, ...more: Child[]) =>
  h("main", {}, h("h1", { tabIndex: -1 }, title), h("p", { class: "lead" }, text), ...more);

// --------------------------------------------------------------------------------------- forms

type Input = HTMLInputElement | HTMLTextAreaElement;

export interface Field<I extends Input = HTMLInputElement> {
  row: HTMLElement;
  input: I;
  complain(problem: string): void;
}

let fields = 0;

/** A labelled input with an explanation above it and a place for what is wrong with it. */
export function field<I extends Input>(label: string, input: I, hint: Child = null): Field<I> {
  const id = `field-${++fields}`;
  const explanation = hint ? h("p", { class: "hint", id: `${id}-hint` }, hint) : null;
  const problem = h("p", { class: "problem", id: `${id}-problem` });
  input.id = id;
  input.setAttribute("aria-describedby", `${hint ? `${id}-hint ` : ""}${id}-problem`);
  const complain = (text: string) => {
    write(problem, text);
    if (text) input.setAttribute("aria-invalid", "true");
    else input.removeAttribute("aria-invalid");
  };
  input.addEventListener("input", () => complain(""));
  return {
    row: h("div", { class: "field" }, h("label", { htmlFor: id }, label), explanation, input, problem),
    input,
    complain,
  };
}

/** An input for an address or a path: text that no program should correct, complete or translate. */
export const plainInput = (value = "") =>
  h("input", {
    ...{ type: "text", value, dir: "ltr", translate: false },
    ...{ spellcheck: false, autocapitalize: "none", autocomplete: "off" },
  });

/** A box to tick, with an explanation. */
export function check(label: string, hint: string): { row: HTMLElement; input: HTMLInputElement } {
  const input = h("input", { type: "checkbox" });
  return { row: h("label", { class: "check" }, input, h("span", {}, label, h("span", { class: "hint" }, hint))), input };
}

/** What is wrong with one field of a form. */
export class Wrong extends Problem {
  constructor(
    readonly at: Field<any>,
    text: string,
  ) {
    super(text);
  }
}

/** A form that does one thing. While it runs, the form waits and its button says what is going on; a problem is said at its
 *  field, or above the button. */
export function form(rows: Child[], send: string, busy: string, act: () => Promise<void>, ...others: Child[]): HTMLFormElement {
  const problem = h("p", { class: "problem", role: "alert" });
  const go = h("button", { type: "submit" }, send);
  const all = h("fieldset", {}, ...rows, problem, h("div", { class: "buttons" }, go, ...others));
  const whole = h("form", { noValidate: true, autocomplete: "off" }, all);
  whole.addEventListener("submit", async (event) => {
    event.preventDefault();
    if (all.disabled) return;
    const at = document.activeElement as HTMLElement | null;
    write(problem, "");
    all.disabled = true; // that takes the focus away
    go.textContent = busy;
    let wrong: Field<any> | undefined;
    try {
      await act();
    } catch (error) {
      if (error instanceof Wrong) (wrong = error.at).complain(error.message);
      else write(problem, error instanceof Error ? error.message : String(error));
    } finally {
      all.disabled = false;
      go.textContent = send;
      if (wrong) wrong.input.focus();
      else if (at && whole.contains(at) && document.activeElement === document.body) at.focus();
    }
  });
  return whole;
}

/** A part of a screen that is folded away until somebody opens it; `hint` says what it is for. */
export function fold(title: string, hint: string, ...inside: Child[]): HTMLDetailsElement {
  const about = hint ? h("span", { class: "hint" }, hint) : null;
  return h("details", { class: "fold" }, h("summary", {}, h("span", {}, title), about), h("div", {}, ...inside));
}

// --------------------------------------------------------------------------------------- the band

const CELLS = 48;

/** A strip dyed from pale to dark. The one at the top is an ornament; another one shows how far something is: that part of
 *  it is dyed. */
export class Band {
  private readonly cells = Array.from({ length: CELLS }, (_, i) => {
    const cell = h("i", { class: "dyed" });
    cell.style.setProperty("--shade", String(i / (CELLS - 1)));
    return cell;
  });
  readonly element = h("div", { class: "band" }, ...this.cells);

  /** `part` is from 0 to 1; `label` says of what. */
  show(part: number, label: string): void {
    const dyed = part >= 1 ? CELLS : Math.min(CELLS - 1, Math.floor(part * CELLS));
    this.cells.forEach((cell, i) => {
      cell.className = i < dyed ? "dyed" : "";
    });
    this.element.setAttribute("role", "progressbar");
    this.element.setAttribute("aria-label", label);
    this.element.setAttribute("aria-valuenow", String(Math.floor(part * 100)));
  }
}
