import { exportToCanvas } from "@excalidraw/excalidraw";
import { readScene, type Scene } from "../drawingScene";
import type { Drawn } from "./main";
import { type Job, mostPoints } from "./messages";

const largestPreview = 1600;
/** Of different signs in one font. */
const mostSigns = 2_000;

type Export = Parameters<typeof exportToCanvas>[0];

/** Excalidraw loads its fonts only while it draws. A tiny drawing with the same signs makes it load them before. */
async function loadFonts({ elements }: Scene): Promise<void> {
  const signs = new Map<unknown, Set<string>>();
  for (const { type, text, fontFamily } of elements) {
    if (type !== "text" || typeof text !== "string") continue;
    const known = signs.get(fontFamily) ?? new Set();
    signs.set(fontFamily, known);
    for (const sign of text) if (known.size < mostSigns) known.add(sign);
  }
  if (signs.size === 0) return;
  const texts = [...signs].map(([fontFamily, known], i) => {
    return {
      id: `${i}`,
      type: "text",
      x: 0,
      y: 0,
      width: 9,
      height: 9,
      fontSize: 9,
      fontFamily,
      text: [...known].join(""),
    };
  });
  await exportToCanvas({ elements: texts as unknown as Export["elements"], files: null }).catch(() => {});
}

/** Excalidraw is loaded with this file. */
export async function prepare({ source, isDark, sharpness }: Job): Promise<() => Promise<Drawn>> {
  const scene = readScene(source);
  if (scene) await loadFonts(scene);
  return async () => {
    if (!scene) throw new Error("This is not a drawing");
    const { viewBackgroundColor } = scene.appState;
    let shown = { width: 0, height: 0 };
    const canvas = await exportToCanvas({
      elements: scene.elements as unknown as Export["elements"],
      appState: {
        viewBackgroundColor: typeof viewBackgroundColor === "string" ? viewBackgroundColor : "#ffffff",
        exportBackground: true,
        exportWithDarkMode: isDark,
      },
      files: scene.files as Export["files"],
      getDimensions: (width: number, height: number) => {
        const size = Math.min(1, largestPreview / Math.max(width, height));
        shown = { width: width * size, height: height * size };
        const scale = Math.min(size * Math.max(1, sharpness), Math.sqrt(mostPoints / (width * height)));
        return { width: width * scale, height: height * scale, scale };
      },
      exportPadding: 16,
    });
    return { canvas, ...shown };
  };
}
