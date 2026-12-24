/** Pieces of the page that its screens share. */
import { Child, h } from "./dom";

export function button(label: string, act: () => void, kind = ""): HTMLButtonElement {
  return h("button", { type: "button", class: kind, onclick: act }, label);
}

export const buttons = (...inside: Child[]) => h("div", { class: "buttons" }, ...inside);

/** A screen that only says something. */
export const message = (title: string, text: string, ...more: Child[]) =>
  h("main", {}, h("h1", { tabIndex: -1 }, title), h("p", { class: "lead" }, text), ...more);

const CELLS = 48;

/** The band at the top: a strip dyed from pale to dark. */
export function band(): HTMLElement {
  return h(
    "div",
    { class: "band" },
    ...Array.from({ length: CELLS }, (_, i) => {
      const cell = h("i", { class: "dyed" });
      cell.style.setProperty("--shade", String(i / (CELLS - 1)));
      return cell;
    }),
  );
}
