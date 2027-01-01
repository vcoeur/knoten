/**
 * For what the page does when a field loses the focus. A press of the mouse takes the focus away before the click: if something above a
 * button went away in between, the button would move from under the pointer, and the browser would make no click.
 */
let isPressed = false;
let waiting: (() => void)[] = [];

function release(): void {
  isPressed = false;
  const actions = waiting;
  waiting = [];
  for (const action of actions) action();
}

window.addEventListener(
  "mousedown",
  ({ button }) => {
    isPressed = button === 0;
  },
  true,
);
// The click comes right after the release, and its own changes go first.
for (const end of ["mouseup", "dragend", "keydown"]) {
  window.addEventListener(end, () => isPressed && setTimeout(release), true);
}

/** Runs the action now, or once the click that is being made has ended. */
export function afterPress(action: () => void): void {
  if (isPressed) waiting.push(action);
  else action();
}
