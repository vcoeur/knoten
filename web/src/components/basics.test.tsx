// @vitest-environment jsdom
import { afterEach, expect, it, vi } from "vitest";
import { focusIfLost } from "./basics";

vi.hoisted(() => {
  Object.assign(window, { matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }) });
});

afterEach(() => document.body.replaceChildren());

it("gives a lost focus to a heading without a jump of the page, and to a button as usual", () => {
  for (const [name, options] of [
    ["h1", [{ preventScroll: true }]],
    ["button", []],
  ] as const) {
    const place = document.body.appendChild(document.createElement(name));
    place.tabIndex = -1;
    const focus = vi.spyOn(place, "focus");
    expect(focusIfLost(place)).toBe(true);
    expect(focus.mock.lastCall).toEqual(options);
    expect(document.activeElement).toBe(place);
    place.remove();
  }
});
