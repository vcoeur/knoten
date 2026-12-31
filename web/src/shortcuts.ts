import { useEffect, useRef, useSyncExternalStore } from "react";

export type Action = "save" | "search" | "today" | "insertDate" | "newNote";
type Shortcuts = Record<Action, string>;

const usualShortcuts: Shortcuts = {
  save: "ctrl+s",
  search: "ctrl+shift+f",
  today: "alt+n",
  insertDate: "ctrl+shift+d",
  newNote: "alt+c",
};
export const actions = Object.keys(usualShortcuts) as Action[];

const storageKey = "knoten-shortcuts";
const modifiers = ["control", "shift", "alt", "meta"];

/** Writes the keys of an event as a shortcut such as "ctrl+shift+f". Null if they cannot be one. */
export function shortcutOf(event: Pick<KeyboardEvent, "key" | "ctrlKey" | "shiftKey" | "altKey" | "metaKey">) {
  const key = event.key.toLowerCase();
  // Without one of these three, a shortcut would swallow ordinary typing.
  const canBeShortcut = event.ctrlKey || event.altKey || event.metaKey;
  if (!canBeShortcut || modifiers.includes(key) || key === "dead" || key === "+") return null;
  const names = [
    event.ctrlKey && "ctrl",
    event.shiftKey && "shift",
    event.altKey && "alt",
    event.metaKey && "meta",
    key,
  ];
  return names.filter(Boolean).join("+");
}

export const showShortcut = (shortcut: string) =>
  shortcut
    .split("+")
    .map((key) => (key === " " ? "Space" : key.charAt(0).toUpperCase() + key.slice(1)))
    .join("+");

function read(): Shortcuts {
  try {
    const stored = JSON.parse(localStorage.getItem(storageKey) ?? "{}") as Partial<Shortcuts>;
    const known = actions.filter((action) => /^(ctrl|alt|meta|shift\+(alt|meta))\+./.test(stored[action] ?? ""));
    return { ...usualShortcuts, ...Object.fromEntries(known.map((action) => [action, stored[action]])) };
  } catch {
    return usualShortcuts;
  }
}

let shortcuts = read();
const listeners = new Set<() => void>();
const handlers = new Map<Action, (() => void)[]>();

function update(): void {
  shortcuts = read();
  for (const listener of listeners) listener();
}

export function chooseShortcut(action: Action, shortcut: string): void {
  localStorage.setItem(storageKey, JSON.stringify({ ...shortcuts, [action]: shortcut }));
  update();
}

export function resetShortcuts(): void {
  localStorage.removeItem(storageKey);
  update();
}

export const useShortcuts = () =>
  useSyncExternalStore(
    (listener) => {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    () => shortcuts,
  );

window.addEventListener("keydown", (event) => {
  if (event.defaultPrevented) return; // The editor has done it already.
  const pressed = shortcutOf(event);
  const action = actions.find((name) => shortcuts[name] === pressed);
  // The page that came last answers, and none behind a window that is open.
  const handler = action && handlers.get(action)?.at(-1);
  if (!handler) return;
  event.preventDefault();
  if (!document.querySelector("dialog[open]") || action === "save") handler();
});

/** Runs something when the user presses the shortcut of an action. */
export function useAction(action: Action, run: () => void): void {
  const latest = useRef(run);
  useEffect(() => {
    latest.current = run;
  });
  useEffect(() => {
    const handler = () => latest.current();
    handlers.set(action, [...(handlers.get(action) ?? []), handler]);
    return () => {
      handlers.set(action, handlers.get(action)?.filter((other) => other !== handler) ?? []);
    };
  }, [action]);
}
