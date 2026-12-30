import { readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { gzipSync } from "node:zlib";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defaultAllowedOrigins, defineConfig, type Plugin } from "vite";
import { listLibraries } from "./libraries.ts";

const smallestToCompress = 1024;

/** Replaces the texts among the built files by compressed ones, so that the program that embeds them stays small. */
function compress(): Plugin {
  let output = "";
  return {
    name: "compress",
    apply: "build",
    configResolved(config) {
      output = resolve(config.root, config.build.outDir);
    },
    closeBundle() {
      for (const file of readdirSync(output, { recursive: true, withFileTypes: true })) {
        const path = join(file.parentPath, file.name);
        if (!file.isFile() || !/\.(js|css|svg|json)$/.test(file.name)) continue;
        const content = readFileSync(path);
        if (content.length < smallestToCompress) continue;
        writeFileSync(`${path}.gz`, gzipSync(content, { level: 9 }));
        rmSync(path);
      }
      writeFileSync(join(output, ".keep"), ""); // Git has this file, so that Go can embed the folder without a build.
    },
  };
}

/**
 * Makes Excalidraw load everything from this server. By itself, it gets fonts from another site if it does not find them.
 * The font for Chinese (13 MB) and the languages that these pages do not have are left out, and so is Liberation Sans, which no
 * menu offers: its version 1.05 is under the GPL, and whoever gives it to others must also give its source.
 */
function excalidrawFromHere(isBuild: boolean): Plugin {
  const noDiagrams = "\0no-diagrams-in-drawings";
  return {
    name: "excalidraw-from-here",
    enforce: "pre",
    resolveId(source, importer) {
      if (source === "@excalidraw/mermaid-to-excalidraw") return noDiagrams;
      const isOtherLanguage =
        /^\.\/locales\/(?!en-|fr-FR-)/.test(source) && importer?.includes("@excalidraw/excalidraw/");
      return isOtherLanguage ? noDiagrams : null;
    },
    load(id) {
      if (id !== noDiagrams) return null;
      return 'export default {}; export const parseMermaidToExcalidraw = async () => { throw new Error("left out"); };';
    },
    transform(code, id) {
      if (!id.includes("@excalidraw/excalidraw/dist/")) return null;
      // Browsers no longer allow "unload", and report it as an error.
      if (code.includes('"unload"')) return { code: code.replaceAll('"unload"', '"pagehide"'), map: null };
      if (!code.includes("https://esm.sh/")) return null;
      const fallback = /`https:\/\/esm\.sh\/.*?\/dist\/prod\/`/s;
      if (!fallback.test(code)) this.error("Excalidraw names its fonts in another way now");
      // biome-ignore lint/suspicious/noTemplateCurlyInString: this is code for the browser.
      const here = "`${location.origin}/node_modules/@excalidraw/excalidraw/dist/prod/`";
      const withoutFallback = code.replace(fallback, () => (isBuild ? '"about:invalid"' : here));
      if (!isBuild) return { code: withoutFallback, map: null };
      const imports: string[] = [];
      const withFonts = withoutFallback.replace(/"(\.\/fonts\/([^/"]+)\/[^"]+\.woff2)"/g, (_, file, family) => {
        // Another font instead of none: a text that has one font without a file gets none of its fonts.
        if (family === "Xiaolai" || family === "Liberation") return "new URL(font0, location.origin).href";
        imports.push(`import font${imports.length} from "${file}?url";`);
        return `new URL(font${imports.length - 1}, location.origin).href`;
      });
      if (imports.length === 0) this.error("Excalidraw has its fonts in another file now");
      return { code: imports.join("\n") + withFonts, map: null };
    },
  };
}

const knoten = process.env.KNOTEN_URL ?? "http://127.0.0.1:7979";

export default defineConfig(({ command }) => ({
  plugins: [
    excalidrawFromHere(command === "build"),
    tailwindcss(),
    react(),
    listLibraries("build/libraries.json"),
    compress(),
  ],
  optimizeDeps: { rolldownOptions: { plugins: [excalidrawFromHere(false)] } },
  build: {
    outDir: "../internal/web/dist",
    // The second page is the frame in which diagrams and drawings are drawn.
    rolldownOptions: { input: ["index.html", "static/frame.html"] },
    emptyOutDir: true,
    assetsInlineLimit: 0, // The server allows no fonts or scripts from data: addresses.
    chunkSizeWarningLimit: 2000,
  },
  // The frame has no origin, so it needs leave to load its files. In a build, the server gives it.
  server: { cors: { origin: [defaultAllowedOrigins, "null"] }, proxy: { "/api": knoten, "/login?": knoten } },
}));
