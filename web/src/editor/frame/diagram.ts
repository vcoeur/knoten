import mermaid from "mermaid";
import type { Drawn } from "./main";
import { type Job, longestSide, mostPoints } from "./messages";

/** An own frame and its time limit protect the page, so a diagram may be as large as can be drawn in that time. */
const noLimit = Number.MAX_SAFE_INTEGER;

/** Mermaid loads some of its parts only while it draws. A tiny diagram makes it load them before. */
const partsLoadedLate: [needsPart: RegExp, tiny: string][] = [
  [/^\s*(flowchart|graph|classDiagram|stateDiagram|erDiagram|requirement)/m, "flowchart LR\n a"],
  [/^\s*mindmap|cose-bilkent/m, "mindmap\n a"],
  [/swimlane/, "swimlane-beta\n a"],
  [/\$\$/, "sequenceDiagram\n A->>A: $$x$$"],
];
const loaded = new Set<string>();

/** Loads Mermaid and its parts for this diagram. */
export async function prepare({ source, isDark, sharpness, widest = longestSide }: Job): Promise<() => Promise<Drawn>> {
  mermaid.initialize({
    startOnLoad: false,
    securityLevel: "strict",
    htmlLabels: false, // Some browsers do not give out a picture that had HTML in it.
    flowchart: { htmlLabels: false },
    theme: isDark ? "dark" : "default",
    fontFamily: "sans-serif", // An image has only the fonts of the device.
    maxTextSize: noLimit,
    maxEdges: noLimit,
    suppressErrorRendering: true,
  });
  // The name of the kind alone is not a diagram, but Mermaid loads the part for it before it finds that out.
  await mermaid.parse(kindOf(source), { suppressErrors: true });
  for (const [needsPart, tiny] of partsLoadedLate) {
    if (loaded.has(tiny) || !needsPart.test(source)) continue;
    await mermaid.render("part", tiny, document.body).catch(() => {}); // The diagram itself then says what is wrong.
    loaded.add(tiny);
  }
  return async () => {
    const { svg } = await mermaid.render("diagram", source, document.body);
    return paint(svg, sharpness, widest);
  };
}

/** The first word behind the settings and comments. */
function kindOf(source: string): string {
  const withoutSettings = source.replace(/^\s*---\n[\s\S]*?\n---\n/, "");
  const line = withoutSettings.split("\n").find((line) => line.trim() !== "" && !line.trim().startsWith("%%"));
  return line?.trim().split(/[\s:;]/, 1)[0] ?? "";
}

/** Paints here and not in the page, because an SVG file can also take minutes to paint. */
async function paint(svg: string, sharpness: number, widest: number): Promise<Drawn> {
  const { documentElement } = new DOMParser().parseFromString(svg, "image/svg+xml");
  const [, , width, height] = (documentElement.getAttribute("viewBox") ?? "").split(/[\s,]+/).map(Number);
  if (!(width > 0 && height > 0)) throw new Error("The diagram has no size");
  if (Math.max(width, height) > longestSide) throw new Error("The diagram is too large");
  documentElement.setAttribute("width", String(width));
  documentElement.setAttribute("height", String(height));
  const image = new Image();
  image.src = `data:image/svg+xml;charset=utf-8,${encodeURIComponent(new XMLSerializer().serializeToString(documentElement))}`;
  await image.decode();
  // At least two, so that the text also stays sharp when it is printed or enlarged a little.
  const wanted = Math.max(2, sharpness) * Math.min(1, widest / width);
  const scale = Math.min(wanted, Math.sqrt(mostPoints / (width * height)));
  const canvas = document.createElement("canvas");
  canvas.width = Math.max(1, Math.floor(width * scale));
  canvas.height = Math.max(1, Math.floor(height * scale));
  canvas.getContext("2d")?.drawImage(image, 0, 0, canvas.width, canvas.height);
  return { canvas, width, height };
}
