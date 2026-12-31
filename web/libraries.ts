import { existsSync, mkdirSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import type { Plugin } from "vite";

/** The bundler adds a few lines of these to every build, or to the styles, and does not name them as modules. */
const helpers = ["vite", "rolldown", "tailwindcss"];

/** Finds names such as LICENSE-MIT, COPYRIGHT and THIRD-PARTY-LICENSES.txt, but no code. release/notices has the same two patterns. */
const licenseFile = /licen[sc]e|copying|copyright|notice|patents|third.?party/i;
const codeFile = /\.(c|css|go|h|jsx?|cjs|mjs|map|py|s|sh|svg|tsx?|cts|mts)$/i;

/**
 * Packages that others name as needed, but whose code is not in the pages: types, tools for a command line or a build, and what
 * vite.config.ts leaves out. Every other package that was never loaded counts as copied into the one that needs it.
 */
const notInPages = [
  /^@types\//,
  /^@iconify\/types$/,
  /^@antfu\/install-pkg$/,
  /^import-meta-resolve$/,
  /^commander$/,
  /^cross-env$/,
  /^sass$/,
  /^pwacompat$/,
  /^strictdom$/,
  /^@excalidraw\/mermaid-to-excalidraw$/,
];

/** Returns the folder of the npm package that a module comes from, or none for a module of these pages. */
function packageFolder(module: string): string | undefined {
  return /^(.*\/node_modules\/(?:@[^/]+\/)?[^/]+)\//.exec(module)?.[1];
}

/** Returns the names of packages whose code was copied into a built module: its comments or its source map still name their folders. */
function copiedInto(module: string): string[] {
  const texts = [module, `${module}.map`].filter((path) => existsSync(path)).map((path) => readFileSync(path, "utf8"));
  const folders = /node_modules\/(?:\.pnpm\/[^/"]+\/node_modules\/)?((?:@[\w.-]+\/)?[\w][\w.-]*)\//g;
  return texts.flatMap((text) => [...text.matchAll(folders)].map((match) => match[1]));
}

/** Finds a package as Node does, from the folder of the one that needs it. */
function findPackage(name: string, from: string): string | undefined {
  for (let folder = from; ; folder = dirname(folder)) {
    const found = join(folder, "node_modules", name);
    if (existsSync(join(found, "package.json"))) return found;
    if (folder === dirname(folder)) return undefined;
  }
}

/** Returns the name and the version of a package, and the texts of its files about licenses. */
export function describe(folder: string) {
  const about = JSON.parse(readFileSync(join(folder, "package.json"), "utf8"));
  // Rolldown lists the licenses of what is in its program, which is not in the pages.
  const wanted = helpers.includes(about.name) ? /^licen[sc]e/i : licenseFile;
  const texts = readdirSync(folder, { withFileTypes: true })
    .filter((file) => file.isFile() && wanted.test(file.name) && !codeFile.test(file.name))
    .map((file) => file.name)
    .sort()
    .map((file) => readFileSync(join(folder, file), "utf8"));
  return { name: about.name as string, version: about.version as string, license: String(about.license ?? ""), texts };
}

/** Writes which npm packages and fonts are in the built pages, with their license texts, for release/notices. */
export function listLibraries(file: string): Plugin {
  let root = "";
  return {
    name: "list-libraries",
    apply: "build",
    configResolved(config) {
      root = config.root;
    },
    generateBundle(_, bundle) {
      const outputs = Object.values(bundle);
      const loaded = new Set([...this.getModuleIds()].map(packageFolder));
      const inPages = new Set<string>();
      const copied = new Map<string, string>();
      const add = (folder: string | undefined) => {
        if (!folder || inPages.has(folder)) return;
        inPages.add(folder);
        const { dependencies = {} } = JSON.parse(readFileSync(join(folder, "package.json"), "utf8"));
        for (const name of Object.keys(dependencies)) {
          const needed = findPackage(name, folder);
          if (needed && !loaded.has(needed) && !notInPages.some((pattern) => pattern.test(name))) add(needed);
        }
      };
      for (const output of outputs) {
        const sources = output.type === "asset" ? output.originalFileNames : Object.keys(output.modules);
        for (const source of sources) {
          const module = resolve(root, source);
          const folder = packageFolder(module);
          add(folder);
          if (folder) for (const name of copiedInto(module)) copied.set(name, describe(folder).name);
        }
      }
      for (const name of helpers) inPages.add(join(root, "node_modules", name));
      // The same version can be installed in two folders.
      const libraries = new Map([...inPages].map(describe).map((found) => [`${found.name} ${found.version}`, found]));
      const list = {
        libraries: [...libraries.keys()].sort().map((key) => libraries.get(key)),
        // Their versions are unknown, and mostly they are not installed. The notices need a text for each.
        copied: [...copied]
          .filter(([name]) => ![...libraries.values()].some((library) => library.name === name))
          .map(([name, into]) => ({ name, into }))
          .sort((a, b) => a.name.localeCompare(b.name, "en")),
        fonts: outputs
          .map((output) => output.fileName)
          .filter((name) => /\.(woff2?|ttf|otf)$/.test(name))
          .sort(),
      };
      const path = resolve(root, file);
      mkdirSync(dirname(path), { recursive: true });
      writeFileSync(path, `${JSON.stringify(list, null, 1)}\n`);
    },
  };
}
