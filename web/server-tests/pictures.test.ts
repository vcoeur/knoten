import type { Frame } from "playwright-core";
import { describe, expect, it } from "vitest";
import { box, hostileDiagrams } from "./hostilePictures";
import { countJobs, diagramOf, drawingOf, openNote, pause, pictureFrame, place, show, shown } from "./pictureSetting";
import { openSetting } from "./visitor";

const here = openSetting();

describe("a picture", () => {
  it("is a PNG from a frame that reaches nothing", async () => {
    const { foreign } = await openNote(here);
    const { page } = here;
    const text = `${diagramOf("flowchart LR\n a[One] --> b[Two]")}\n\n${drawingOf([box()])}`;
    expect(await show(here, text)).toEqual(["picture", "picture"]);
    const images = await page
      .locator(`:is(${place}) img`)
      .evaluateAll((all) =>
        (all as HTMLImageElement[]).map(({ src, naturalWidth, width }) => ({ src, naturalWidth, width })),
      );
    for (const { src, naturalWidth, width } of images) {
      expect(src).toMatch(/^blob:/);
      expect(naturalWidth).toBeGreaterThanOrEqual(width);
    }
    expect(images[0].naturalWidth / images[0].width).toBeCloseTo(2, 1);
    expect(await page.locator("iframe").count()).toBe(1);
    expect(await page.locator("iframe").getAttribute("sandbox")).toBe("allow-scripts");
    const reach = await (pictureFrame(here) as Frame).evaluate(async () => {
      const attempt = async (work: () => unknown) => {
        try {
          return String(await work());
        } catch (error) {
          return (error as Error).name;
        }
      };
      return {
        origin: self.origin,
        cookies: await attempt(() => document.cookie),
        storage: await attempt(() => localStorage.length),
        parent: await attempt(() => parent.document.title),
        notes: await attempt(() => fetch("/api/v1/notes")),
        image: await attempt(
          () =>
            new Promise((resolve, reject) => {
              const image = new Image();
              image.onload = () => resolve("loaded");
              image.onerror = () => reject(new Error());
              image.src = "/static/icon.svg";
            }),
        ),
        code: await attempt(() => new Function("return 1")()),
        worker: await attempt(
          () =>
            new Promise((resolve, reject) => {
              const worker = new Worker(URL.createObjectURL(new Blob(["postMessage(1)"])));
              worker.onmessage = () => resolve("runs");
              worker.onerror = () => reject(new Error());
            }),
        ),
        top: await attempt(() => {
          (top as Window).location.href = "https://evil.example/top";
          return "moved";
        }),
        window: await attempt(() => window.open("https://evil.example/window")),
      };
    });
    expect(reach).toMatchObject({
      origin: "null",
      cookies: "SecurityError",
      storage: "SecurityError",
      parent: "SecurityError",
      notes: "TypeError",
      image: "Error",
      code: "EvalError",
      worker: "Error",
      top: "SecurityError",
      window: "null",
    });
    await pause(200);
    expect(page.url()).toContain("/notes/");
    expect(foreign).toEqual([]);
  });

  it("is drawn once for each text and theme, without a word in the console", async () => {
    const jobs = await countJobs(here);
    const { page } = here;
    const drawings = Array.from({ length: 12 }, (_, i) => drawingOf([box({ width: 200 + i, height: 150 })]));
    const { title } = await openNote(here, ["start", ...drawings, "end"].join("\n\n"));
    const scroll = async () => {
      for (let y = 0; y <= 6_000; y += 400) {
        await page.evaluate((y) => window.scrollTo(0, y), y);
        await pause(30);
        await shown(here);
      }
    };
    await scroll();
    expect(await jobs()).toBe(12);
    for (let i = 0; i < 3; i++) await scroll();
    expect(await jobs()).toBe(12);
    await page.evaluate(() => window.scrollTo(0, 0));
    await page.getByRole("button", { name: /dark|theme/i }).click();
    await pause(300);
    await shown(here);
    expect(await jobs()).toBeGreaterThan(12);
    expect(here.read(title).body).toContain('"width":211');
    expect(here.problems).toEqual([]);
  });

  it("is drawn as fast in a frame that has been there for a while, which is not in the way", async () => {
    const { page } = here;
    await openNote(here);
    await show(here, diagramOf("flowchart LR\n warm --> up"));
    const frame = page.locator("iframe");
    expect(await frame.boundingBox()).toMatchObject({ x: 0, y: 0 });
    expect(
      await frame.evaluate((one) => {
        const { innerWidth, innerHeight } = window;
        const isInFront = [10, 200, 500].some((at) => document.elementFromPoint(at, at) === one);
        const { opacity } = getComputedStyle(one);
        const isWide = Math.max(document.documentElement.scrollWidth - innerWidth, 0);
        return { isInFront, opacity, isWide, isInert: (one as HTMLElement).inert, innerHeight };
      }),
    ).toMatchObject({ isInFront: false, opacity: "0", isWide: 0, isInert: true });
    await pause(16_000); // Chrome slows down a frame that nobody sees after about ten seconds.
    const start = Date.now();
    for (let i = 0; i < 8; i++) {
      expect(await show(here, diagramOf(`flowchart LR\n old --> n${i}`))).toEqual(["picture"]);
    }
    expect(Date.now() - start).toBeLessThan(6_000); // With one second more for each, at least eight.
  });

  it("is drawn in another frame than those of another note", async () => {
    const { page } = here;
    await openNote(here);
    await show(here, diagramOf("flowchart LR\n one --> note"));
    await (pictureFrame(here) as Frame).evaluate(() => Object.assign(window, { isOld: true }));
    const isOld = () => pictureFrame(here)?.evaluate(() => "isOld" in window);
    await show(here, diagramOf("flowchart LR\n same --> note"));
    expect(await isOld()).toBe(true);
    here.create("Another note", diagramOf("flowchart LR\n secret --> plan"));
    await page.evaluate(
      (address) => {
        history.pushState({}, "", address);
        dispatchEvent(new PopStateEvent("popstate", { state: {} }));
      },
      `/notes/${here.read("Another note").id}`,
    );
    await page.getByText("same --> note").waitFor({ state: "detached" });
    expect(await shown(here)).toEqual(["picture"]);
    expect(await isOld()).toBe(false);
    expect(await page.locator("iframe").count()).toBe(1);
  });

  it("loads everything before its time begins", async () => {
    const { page } = here;
    let step = "";
    const late: string[] = [];
    await page.exposeFunction("tellStep", (now: string) => {
      step = now;
    });
    await page.addInitScript(() => {
      if (window !== top) return;
      window.addEventListener("message", ({ data }) =>
        (window as never as { tellStep(s: string): void }).tellStep(data.step),
      );
    });
    page.on("request", (request) => {
      if (step === "drawing" && request.url().includes("/assets/")) late.push(`${kind} ${request.url()}`);
    });
    let kind = "";
    const text = { id: "t", type: "text", text: "Größe", originalText: "Größe", fontSize: 36 };
    const pictures = {
      flowchart: diagramOf("flowchart LR\n a --> b"),
      mindmap: diagramOf("mindmap\n  root((a))\n    b\n    c"),
      swimlanes: diagramOf("swimlane-beta\n a --> b"),
      formula: diagramOf('flowchart LR\n a["$$x^2$$"] --> b'),
      "formula in a sequence": diagramOf("sequenceDiagram\n A->>B: $$x^2$$"),
      class: diagramOf("classDiagram\n A <|-- B"),
      state: diagramOf("stateDiagram-v2\n [*] --> a"),
      entities: diagramOf("erDiagram\n A ||--o{ B : has"),
      requirement: diagramOf("requirementDiagram\n requirement a {\n id: 1\n text: b\n }"),
      sequence: diagramOf("sequenceDiagram\n A->>B: hi"),
      block: diagramOf("block-beta\n a b"),
      kanban: diagramOf("kanban\n  a[A]\n    b[B]"),
      architecture: diagramOf("architecture-beta\n group g(cloud)[x]\n service s(server)[s] in g"),
      pie: diagramOf('pie\n "a": 1'),
      gantt: diagramOf("gantt\n dateFormat YYYY-MM-DD\n a :2024-01-01, 3d"),
      git: diagramOf("gitGraph\n commit"),
      drawing: drawingOf([box({ ...text, fontFamily: 5 })]),
      "another font": drawingOf([box({ ...text, fontFamily: 6 }), box({ ...text, id: "c", fontFamily: 8 })]),
    };
    await openNote(here);
    for (const [name, picture] of Object.entries(pictures)) {
      kind = name;
      here.create(`Loading ${name}`, `x\n\n${picture}\n\nend\n`);
      await page.goto(`/notes/${here.read(`Loading ${name}`).id}`); // With a new frame.
      expect(await shown(here), name).toEqual(["picture"]);
      step = "";
    }
    expect(late).toEqual([]);
  });

  it("is sharp on a dense screen, also a drawing", async () => {
    const context = await here.browser.newContext({ baseURL: here.knoten.url, deviceScaleFactor: 2, locale: "en-GB" });
    try {
      const page = await context.newPage();
      const dense = { ...here, context, page };
      await openNote(dense, `${drawingOf([box({ width: 300 })])}\n\n${drawingOf([box({ width: 3_000 })])}\n\nend`);
      await shown(dense);
      const sizes = await page
        .locator(".cm-drawing img")
        .evaluateAll((all) =>
          (all as HTMLImageElement[]).map((one) => [one.width, one.naturalWidth, one.getAttribute("width")]),
        );
      expect(sizes[0]).toEqual([332, 664, "332"]);
      expect(sizes[1].slice(1)).toEqual([3_200, "1600"]);
    } finally {
      await context.close();
    }
  });

  it("keeps the thin lines of a wide diagram, also in a narrow window", async () => {
    const boxes = Array.from({ length: 9 }, (_, i) => `n${i}[Knoten number ${i}]`).join(" --> ");
    await openNote(here);
    for (const width of [1280, 700]) {
      await here.page.setViewportSize({ width, height: 700 });
      expect(await show(here, diagramOf(`flowchart LR\n ${boxes} --> w${width}`))).toEqual(["picture"]);
      const [natural, seen] = await here.page
        .locator(".cm-diagram img")
        .evaluate((image) => [(image as HTMLImageElement).naturalWidth, (image as HTMLImageElement).clientWidth]);
      expect(natural / seen, String(width)).toBeGreaterThan(1.5);
      expect(natural / seen, String(width)).toBeLessThanOrEqual(2); // Chrome drops lines beyond that.
    }
  });

  it("has the font of the drawings beside signs that it does not have", async () => {
    await openNote(here);
    const text = { id: "t", type: "text", text: "Größe 日本", originalText: "Größe 日本", fontSize: 36, fontFamily: 5 };
    expect(await show(here, drawingOf([box(text)]))).toEqual(["picture"]);
    const fonts = await (pictureFrame(here) as Frame).evaluate(() =>
      [...document.fonts].filter(({ status }) => status === "loaded").map(({ family }) => family),
    );
    expect(fonts).toContain("Excalifont");
    expect(here.problems).toEqual([]);
  });

  it("does not depend on how large it is, if it is drawn in time", async () => {
    await openNote(here);
    const boxes = (count: number, more: object) =>
      Array.from({ length: count }, (_, i) =>
        box({ id: `b${i}`, x: (i % 25) * 240, y: Math.floor(i / 25) * 140, backgroundColor: "#ffc9c9", ...more }),
      );
    const letters = boxes(500, {}).flatMap((one, i) => [
      one,
      { ...one, id: `t${i}`, type: "text", text: "A sentence of about fifty letters stands in here.", fontSize: 8 },
    ]);
    for (const elements of [
      boxes(500, { fillStyle: "hachure", strokeWidth: 1 }),
      boxes(250, { fillStyle: "cross-hatch", strokeWidth: 1 }),
      letters,
    ]) {
      expect(await show(here, drawingOf(elements))).toEqual(["picture"]);
    }
    await here.page.locator(".cm-drawing").click();
    await here.page.locator(".note-drawing-canvas canvas.interactive").waitFor();
  });
});

describe("a hostile diagram", () => {
  for (const isWithPolicy of [true, false]) {
    it(`runs and loads nothing ${isWithPolicy ? "with" : "without"} the policy of the page`, async () => {
      if (!isWithPolicy) {
        await here.page.route("**/notes/*", async (route) => {
          const response = await route.fetch();
          const { "content-security-policy": _policy, ...headers } = response.headers();
          await route.fulfill({ response, headers });
        });
      }
      const { foreign } = await openNote(here);
      const asked: string[] = [];
      here.page.on("response", (response) => {
        if (response.frame() !== here.page.mainFrame()) asked.push(new URL(response.url()).pathname);
      });
      for (const [name, source] of Object.entries(hostileDiagrams)) {
        const [state] = await show(here, diagramOf(source));
        if (state.includes("took too long") || state.includes("could not be loaded"))
          throw new Error(`${name}: ${state}`);
        const parts = await here.page
          .locator(".cm-diagram")
          .evaluate((one) => [...one.querySelectorAll("*")].map((part) => part.tagName.toLowerCase()).join(" "));
        expect(parts, name).toMatch(/^(img|pre small|pre small button)$/);
        const hacked = async (frame?: Frame) =>
          frame?.evaluate(() => (window as { hacked?: number }).hacked === undefined);
        expect(await hacked(here.page.mainFrame()), name).toBe(true);
        expect(await hacked(pictureFrame(here)), name).not.toBe(false);
      }
      expect(foreign).toEqual([]);
      expect(asked.filter((path) => !path.startsWith("/assets/") && !path.startsWith("/static/frame"))).toEqual([]);
      expect(here.problems.filter((problem) => problem.startsWith("dialog"))).toEqual([]);
    });
  }
});
