/** A drawing as Excalidraw stores it. What is not used here stays as it was read. */
export interface Scene {
  elements: Record<string, unknown>[];
  appState: Record<string, unknown>;
  files: Record<string, unknown>;
  [other: string]: unknown;
}

// Not among them: "iframe" and "embeddable", which show other pages in the window for the drawing.
const knownTypes = new Set(["rectangle", "ellipse", "diamond", "line", "arrow", "freedraw", "text", "image", "frame"]);

/** Not SVG: the window paints it again at each step, and one of 2 kB whose parts use each other took minutes. */
export const plainImage = /^data:image\/(?:png|jpeg|gif|webp|avif|bmp|x-icon|jfif)[;,]/i;

const isObject = (value: unknown): value is Record<string, unknown> =>
  typeof value === "object" && value !== null && !Array.isArray(value);

/** The text of a drawing between its fences, as it is drawn. Its line ends say nothing about the drawing. */
export const sourceOf = (text: string) => text.replaceAll("\r\n", "\n").trim();

/** Reads a drawing. Null means that it is damaged, or could show or load something else. How large it is does not matter. */
export function readScene(text: string): Scene | null {
  if (text.trim() === "") return { elements: [], appState: {}, files: {} };
  let scene: unknown;
  try {
    scene = JSON.parse(text);
  } catch {
    return null;
  }
  if (!isObject(scene)) return null;
  const { elements, appState = {}, files = {} } = scene;
  if (!Array.isArray(elements) || !isObject(appState) || !isObject(files)) return null;
  if (!elements.every((element) => isObject(element) && knownTypes.has(element.type as string))) return null;
  const areImages = Object.values(files).every(
    (file) => isObject(file) && typeof file.dataURL === "string" && plainImage.test(file.dataURL),
  );
  return areImages ? ({ ...scene, elements, appState, files } as Scene) : null;
}

/** The elements that are not among those present. One without an id is left out: Excalidraw has given it a new one. */
export function missingFrom(elements: Scene["elements"], present: readonly { id: string }[]): Scene["elements"] {
  const ids = new Set<unknown>(present.map(({ id }) => id));
  return elements.filter(({ id }) => typeof id === "string" && id !== "" && !ids.has(id));
}

/** Writes a drawing with one element on each line, so that the history shows what has changed. */
export function writeScene(
  before: Scene,
  elements: readonly unknown[],
  appState: Record<string, unknown>,
  files: Record<string, unknown>,
): string {
  const used = new Set(elements.map((element) => (isObject(element) ? element.fileId : undefined)));
  const kept = Object.entries(files).filter(([id]) => used.has(id));
  // Only what belongs to the drawing. The rest of the state is about the window it is edited in.
  const { viewBackgroundColor, gridSize, gridStep, gridModeEnabled } = appState;
  const state = { ...before.appState, viewBackgroundColor, gridSize, gridStep, gridModeEnabled };
  const { elements: _elements, appState: _appState, files: _files, ...others } = before;
  const parts = Object.entries({ type: "excalidraw", version: 2, ...others }).map(
    ([name, value]) => `${JSON.stringify(name)}:${JSON.stringify(value)}`,
  );
  const lines = elements.map((element) => JSON.stringify(element));
  parts.push(`"elements":[${lines.length > 0 ? `\n${lines.join(",\n")}\n` : ""}]`);
  parts.push(`"appState":${JSON.stringify(state)}`, `"files":${JSON.stringify(Object.fromEntries(kept))}`);
  return `{${parts.join(",")}}`;
}
