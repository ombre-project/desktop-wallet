/**
 * Building the page. All text goes in as text: nothing here, or anywhere else in the page, makes HTML out of strings.
 */

export type Child = Node | string | null | undefined | false;
type Props<K extends keyof HTMLElementTagNameMap> = {
  [P in keyof HTMLElementTagNameMap[K]]?: HTMLElementTagNameMap[K][P];
} & { class?: string; aria?: Record<string, string> };

/** An element with its properties (`class` for className, `aria` for aria- attributes) and children. */
export function h<K extends keyof HTMLElementTagNameMap>(
  tag: K,
  props: Props<K> = {},
  ...children: Child[]
): HTMLElementTagNameMap[K] {
  const element = document.createElement(tag);
  for (const [name, value] of Object.entries(props)) {
    if (name === "class") element.className = value as string;
    else if (name === "aria")
      for (const [part, text] of Object.entries(value as Record<string, string>))
        element.setAttribute(`aria-${part}`, text);
    else (element as unknown as Record<string, unknown>)[name] = value;
  }
  put(element, ...children);
  return element;
}

/** Replaces what an element holds. */
export function put(element: Element, ...children: Child[]): void {
  element.replaceChildren(
    ...children.filter((child): child is Node | string => child !== null && child !== undefined && child !== false),
  );
}

/** Writes a text only if it differs, so that a screen reader does not read it again. */
export function write(element: Element, text: string): void {
  if (element.textContent !== text) element.textContent = text;
}
