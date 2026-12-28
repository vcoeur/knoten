import type { Page } from "playwright-core";

/** The texts of a page that have less contrast than 4.5:1 with what is behind them, by WCAG. What is disabled does not count. */
export const poorContrast = (page: Page): Promise<string[]> =>
  page.evaluate(() => {
    type Colour = [red: number, green: number, blue: number, alpha: number];
    const canvas = document.createElement("canvas");
    canvas.width = canvas.height = 1;
    const pen = canvas.getContext("2d", { willReadFrequently: true }) as CanvasRenderingContext2D;
    const read = (colour: string): Colour => {
      pen.clearRect(0, 0, 1, 1);
      pen.fillStyle = colour;
      pen.fillRect(0, 0, 1, 1);
      const [red, green, blue, alpha] = pen.getImageData(0, 0, 1, 1).data;
      return [red, green, blue, alpha / 255];
    };
    const over = ([red, green, blue, alpha]: Colour, under: Colour): Colour => {
      const mix = (top: number, bottom: number) => top * alpha + bottom * (1 - alpha);
      return [mix(red, under[0]), mix(green, under[1]), mix(blue, under[2]), 1];
    };
    const lightOf = (colour: Colour) => {
      const [red, green, blue] = colour.map((part) => {
        const share = part / 255;
        return share <= 0.03928 ? share / 12.92 : ((share + 0.055) / 1.055) ** 2.4;
      });
      return 0.2126 * red + 0.7152 * green + 0.0722 * blue;
    };
    const behind = (element: Element) => {
      const layers: Colour[] = [];
      for (let at: Element | null = element; at; at = at.parentElement) {
        const colour = read(getComputedStyle(at).backgroundColor);
        if (colour[3] > 0) layers.push(colour);
        if (colour[3] === 1) break;
      }
      return layers.reduceRight((under, top) => over(top, under), [255, 255, 255, 1] as Colour);
    };
    const poor = new Set<string>();
    const check = (element: Element, text: string, colour: string) => {
      if (text.trim() === "" || element.closest(":disabled") || !element.checkVisibility()) return;
      let opacity = 1;
      for (let at: Element | null = element; at; at = at.parentElement) opacity *= Number(getComputedStyle(at).opacity);
      // In the graph, the box of a note is behind its title.
      const box = element instanceof SVGElement && element.closest("a")?.querySelector("rect");
      const back = box ? read(getComputedStyle(box).fill) : behind(element);
      const [red, green, blue, alpha] = read(colour);
      const [dark, light] = [lightOf(over([red, green, blue, alpha * opacity], back)), lightOf(back)].sort(
        (one, other) => one - other,
      );
      const ratio = (light + 0.05) / (dark + 0.05);
      if (ratio < 4.5) poor.add(`${ratio.toFixed(2)} ${text.trim().slice(0, 40)} (${element.getAttribute("class")})`);
    };
    const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
    while (walker.nextNode()) {
      const element = walker.currentNode.parentElement as Element;
      const { color, fill } = getComputedStyle(element);
      check(element, walker.currentNode.textContent ?? "", element instanceof SVGElement ? fill : color);
    }
    for (const field of document.querySelectorAll("input")) {
      check(field, field.placeholder, getComputedStyle(field, "::placeholder").color);
    }
    return [...poor];
  });
