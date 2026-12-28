import type { Page } from "playwright-core";

/** What the tests use of the editor. The built program gives no other way to it. */
export interface View {
  state: { doc: { length: number }; sliceDoc(): string };
  dispatch(change: object): void;
  focus(): void;
}

/** Runs in the page. */
export const inEditor = <Value, Result>(
  page: Page,
  work: (view: View, value: Value) => Result,
  value: Value,
): Promise<Result> =>
  page.evaluate(
    ([source, given]) => {
      const content = document.querySelector(".cm-content") as unknown as { cmTile: { root: { view: View } } };
      return new Function(`return (${source})`)()(content.cmTile.root.view, given);
    },
    [work.toString(), value] as const,
  ) as Promise<Result>;

export const write = (page: Page, text: string) =>
  inEditor(
    page,
    (view, insert) => {
      view.dispatch({ changes: { from: 0, to: view.state.doc.length, insert }, filter: false });
    },
    text,
  );
