// @vitest-environment jsdom
import { setFlagsFromString } from "node:v8";
import { runInNewContext } from "node:vm";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { PictureRequest } from "./frame/messages";
import { PictureFailure, type PictureFrame } from "./pictureFrame";
import { Allowance, type Asker, cancelPicture, drawPicture, forgetPicture, mayTakeLong } from "./pictures";
import { aPicture, draw, frames } from "./testing/pictureFrame";

const real = await vi.importActual<{ PictureFrame: typeof PictureFrame }>("./pictureFrame");
vi.mock("./pictureFrame", async (original) => ({
  ...(await original<object>()),
  ...(await import("./testing/pictureFrame")).fake,
}));

let last = 0;
const ask = (more: Partial<PictureRequest> = {}): PictureRequest => ({
  kind: "diagram",
  source: `diagram ${++last}`,
  isDark: false,
  ...more,
});
const asker = (allowance = new Allowance()): Asker => ({ allowance, isWaiting: () => true });
const reasonOf = (picture: Promise<unknown>) =>
  picture.then(
    () => "drawn",
    (failure: PictureFailure) => failure.reason,
  );

beforeEach(() => void draw.mockClear());

describe("pictures", () => {
  it("are drawn one after the other, and once for each text and theme", async () => {
    let running = 0;
    draw.mockImplementation(async () => {
      expect(++running).toBe(1);
      await new Promise((resolve) => setTimeout(resolve, 5));
      running--;
      return aPicture();
    });
    const one = ask();
    await Promise.all(
      [one, ask(), { ...one }, { ...one, isDark: true }].map((request) => drawPicture(request, asker())),
    );
    await drawPicture(one, asker());
    expect(draw).toHaveBeenCalledTimes(3);
    draw.mockImplementation(async () => aPicture());
  });

  it("are not drawn if their place is gone, and are if it comes back", async () => {
    const request = ask();
    const gone = drawPicture(request, { ...asker(), isWaiting: () => false });
    expect(await reasonOf(gone)).toBe("left");
    expect(draw).not.toHaveBeenCalled();
    const left = drawPicture(request, { ...asker(), isWaiting: () => false });
    const again = drawPicture(request, asker()); // The same text elsewhere, before its turn has come.
    expect(await Promise.all([reasonOf(left), reasonOf(again)])).toEqual(["drawn", "drawn"]);
  });

  it("that failed are not tried again until the user asks", async () => {
    const request = ask();
    draw.mockRejectedValueOnce(new PictureFailure("time"));
    expect(await reasonOf(drawPicture(request, asker()))).toBe("time");
    expect(await reasonOf(drawPicture(request, asker()))).toBe("time");
    expect(draw).toHaveBeenCalledTimes(1);
    forgetPicture(request);
    expect(await reasonOf(drawPicture(request, asker()))).toBe("drawn");
  });

  it("are drawn again for another width, but not if they failed", async () => {
    const good = ask({ widest: 800 });
    await drawPicture(good, asker());
    await drawPicture({ ...good, widest: 300 }, asker());
    await drawPicture({ ...good, widest: 300 }, asker());
    expect(draw).toHaveBeenCalledTimes(2);
    const bad = ask({ widest: 800 });
    draw.mockRejectedValueOnce(new PictureFailure("time"));
    await reasonOf(drawPicture(bad, asker()));
    expect(await reasonOf(drawPicture({ ...bad, widest: 300 }, asker()))).toBe("time");
    expect(draw).toHaveBeenCalledTimes(3);
  });

  it("of one note stop after three that took too long or failed late, but not after slow ones", async () => {
    const allowance = new Allowance();
    for (let i = 0; i < 3; i++) {
      draw.mockRejectedValueOnce(new PictureFailure("time"));
      await reasonOf(drawPicture(ask(), asker(allowance)));
    }
    const next = ask();
    expect(await reasonOf(drawPicture(next, asker(allowance)))).toBe("paused");
    expect(await reasonOf(drawPicture(ask(), asker()))).toBe("drawn"); // Another note.
    allowance.renew();
    expect(await reasonOf(drawPicture(next, asker(allowance)))).toBe("drawn");
    const end = (time: number, failure?: PictureFailure) =>
      draw.mockImplementationOnce(async () => {
        const { length, [length - 1]: frame } = frames;
        frame.time = time;
        if (failure) throw failure;
        return aPicture();
      });
    for (let i = 0; i < 20; i++) {
      end(2_900);
      expect(await reasonOf(drawPicture(ask(), asker(allowance)))).toBe("drawn");
    }
    for (let i = 0; i < 4; i++) {
      end(2_900, new PictureFailure("refused"));
      expect(await reasonOf(drawPicture(ask(), asker(allowance)))).toBe("refused");
    }
    expect(await reasonOf(drawPicture(ask(), asker(allowance)))).toBe("paused");
  });

  it("get a new frame if the old one is busy with the picture before", async () => {
    const allowance = new Allowance();
    await drawPicture(ask(), asker(allowance));
    const before = frames.length;
    draw.mockRejectedValueOnce(new PictureFailure("busy"));
    expect(await reasonOf(drawPicture(ask(), asker(allowance)))).toBe("drawn");
    expect(frames).toHaveLength(before + 1);
  });

  it("of one note share a frame, and those of another note get a new one", async () => {
    const allowance = new Allowance();
    await drawPicture(ask(), asker(allowance));
    const before = frames.length;
    await drawPicture(ask(), asker(allowance));
    expect(frames).toHaveLength(before);
    await drawPicture(ask(), asker());
    expect(frames).toHaveLength(before + 1);
    expect(frames[before - 1].isRemoved).toBe(true);
  });

  it("have more time when the user asks, and then also later with the same text", async () => {
    const allowance = new Allowance();
    const request = ask();
    const patient = { ...asker(allowance), isPatient: true };
    draw.mockRejectedValueOnce(new PictureFailure("time"));
    await reasonOf(drawPicture(request, asker(allowance)));
    expect(draw.mock.lastCall?.[1]).toBe(3_000);
    expect(mayTakeLong(request)).toBe(false);
    for (let i = 0; i < 3; i++) allowance.countFailure(3_000, true); // It is drawn all the same.
    draw.mockImplementationOnce(async () => {
      const { length, [length - 1]: frame } = frames;
      frame.time = 9_000;
      return aPicture();
    });
    expect(await reasonOf(drawPicture(request, patient))).toBe("drawn");
    expect(draw.mock.lastCall?.[1]).toBe(20_000);
    expect(mayTakeLong({ ...request, isDark: true })).toBe(true);
    frames[frames.length - 1].time = 10;
    const quick = ask();
    await drawPicture(quick, patient);
    expect(mayTakeLong({ ...quick, isDark: true })).toBe(false);
    expect(mayTakeLong(quick)).toBe(false);
  });

  it("that needed longer are remembered, but only the last 30", async () => {
    const requests = Array.from({ length: 31 }, () => ask());
    for (const request of requests) {
      draw.mockImplementationOnce(async () => {
        frames[frames.length - 1].time = 9_000;
        return aPicture();
      });
      await drawPicture(request, { ...asker(), isPatient: true });
    }
    expect(requests.map(mayTakeLong)).toEqual([false, ...Array(30).fill(true)]);
  });

  it("can be stopped, while they are drawn and before", async () => {
    const [one, two] = [ask(), ask()];
    draw.mockReturnValueOnce(new Promise(() => {}));
    const allowance = new Allowance();
    const stopped = [one, two].map((request) => reasonOf(drawPicture(request, asker(allowance))));
    await vi.waitFor(() => expect(draw).toHaveBeenCalledTimes(1));
    cancelPicture(two);
    expect(await stopped[1]).toBe("cancelled");
    cancelPicture(one);
    expect(await stopped[0]).toBe("cancelled");
    expect(await reasonOf(drawPicture(ask(), asker(allowance)))).toBe("drawn");
    expect(draw).toHaveBeenCalledTimes(2);
    expect(await reasonOf(drawPicture(one, asker(allowance)))).toBe("cancelled"); // Not tried again by itself.
  });

  it("of another note do not wait for a long one that nobody sees any more", async () => {
    let isSeen = true;
    draw.mockReturnValueOnce(new Promise(() => {}));
    const long = reasonOf(drawPicture(ask(), { ...asker(), isPatient: true, isWaiting: () => isSeen }));
    await vi.waitFor(() => expect(draw).toHaveBeenCalledTimes(1));
    isSeen = false;
    expect(await reasonOf(drawPicture(ask(), asker()))).toBe("drawn");
    expect(await long).toBe("left");
  });

  it("do not hold on to who has asked once they are drawn", async () => {
    setFlagsFromString("--expose_gc");
    const collect = runInNewContext("gc") as () => void;
    const request = ask();
    await drawPicture(request, asker());
    const askAgain = async () => {
      const later = asker();
      await drawPicture(request, later);
      return new WeakRef(later);
    };
    const held = await askAgain();
    await new Promise((resolve) => setTimeout(resolve)); // A WeakRef holds its object until then.
    collect();
    expect(held.deref()).toBeUndefined();
  });

  it("are tried again after a while if the files could not be loaded, and an idle frame goes", async () => {
    vi.useFakeTimers();
    try {
      const request = ask();
      draw.mockRejectedValueOnce(new PictureFailure("loading"));
      expect(await reasonOf(drawPicture(request, asker()))).toBe("loading");
      await vi.advanceTimersByTimeAsync(29_000);
      expect(await reasonOf(drawPicture(request, asker()))).toBe("loading");
      await vi.advanceTimersByTimeAsync(2_000);
      expect(await reasonOf(drawPicture(request, asker()))).toBe("drawn");
      const { length, [length - 1]: frame } = frames;
      await vi.advanceTimersByTimeAsync(110_000);
      expect(frame.isRemoved).toBe(false);
      await vi.advanceTimersByTimeAsync(20_000);
      expect(frame.isRemoved).toBe(true);
    } finally {
      vi.useRealTimers();
    }
  });

  it("are forgotten, the oldest first, when they are large", async () => {
    const requests = [ask(), ask(), ask()];
    for (const request of requests) {
      draw.mockResolvedValueOnce({ ...aPicture(), picture: { size: 30_000_000 } as Blob });
      await drawPicture(request, asker());
    }
    draw.mockClear();
    await drawPicture(requests[1], asker());
    expect(draw).not.toHaveBeenCalled();
    await drawPicture(requests[0], asker());
    expect(draw).toHaveBeenCalledTimes(1);
  });

  it("are forgotten, the oldest first, when they are many", async () => {
    const requests = Array.from({ length: 102 }, () => ask());
    for (const request of requests) await drawPicture(request, asker());
    draw.mockClear();
    await drawPicture(requests[101], asker());
    expect(draw).not.toHaveBeenCalled();
    await drawPicture(requests[0], asker());
    expect(draw).toHaveBeenCalledTimes(1);
  });
});

describe("the frame", () => {
  let frame: PictureFrame;
  afterEach(() => frame.remove());
  const element = () => document.querySelector("iframe.note-picture-frame") as HTMLIFrameElement;
  const say = (data: unknown, more: MessageEventInit = {}) =>
    window.dispatchEvent(
      new MessageEvent("message", { data, origin: "null", source: element().contentWindow, ...more }),
    );

  it("has no origin, and is not listened to if it is another window that speaks", async () => {
    frame = new real.PictureFrame();
    expect(element().getAttribute("sandbox")).toBe("allow-scripts");
    say("anything", { source: window });
    expect(frame.isRemoved).toBe(false);
  });

  it("is removed at the first thing that it should not say", async () => {
    for (const [data, more] of [
      ["ready", {}],
      [{ step: "ready", number: 0 }, { origin: "https://example.org" }],
      [{ step: "ready", number: 1 }, {}],
      [{ step: "drawn", number: 0 }, {}],
      [null, {}],
    ] as const) {
      frame = new real.PictureFrame();
      const drawn = reasonOf(frame.draw(ask()));
      say(data, more);
      expect(frame.isRemoved, JSON.stringify(data)).toBe(true);
      expect(await drawn).toBe("refused");
      expect(document.querySelector("iframe")).toBeNull();
    }
    frame = new real.PictureFrame();
    say({ step: "ready", number: 0 });
    expect(frame.isRemoved).toBe(false);
    say({ step: "ready", number: 0 }); // Nobody waits for a second one.
    expect(frame.isRemoved).toBe(true);
  });

  it("must send a PNG that is not too large", async () => {
    const png = (width: number, height: number, first = 0x89504e47) => {
      const start = new DataView(new ArrayBuffer(24));
      [first, 0x0d0a1a0a, 13, 0x49484452, width, height].forEach((word, i) => void start.setUint32(4 * i, word));
      return new Blob([start]);
    };
    for (const [picture, wanted] of [
      [png(4096, 4096), "drawn"],
      [png(4097, 4096), "refused"],
      [png(100_000, 100_000), "refused"],
      [png(9, 9, 0x47494638), "refused"],
      [new Blob(["<svg xmlns='http://www.w3.org/2000/svg'/>"], { type: "image/png" }), "refused"],
      [new Blob([]), "refused"],
      [new Blob([png(9, 9), new Uint8Array(30_000_000)]), "refused"],
    ] as const) {
      frame = new real.PictureFrame();
      const drawn = reasonOf(frame.draw(ask()));
      say({ step: "ready", number: 0 });
      for (const step of ["received", "drawing", "drawn"]) {
        await Promise.resolve().then(() => {});
        await new Promise((resolve) => setTimeout(resolve));
        say({ step, number: 1, picture, width: 9, height: 9 });
      }
      expect(await drawn).toBe(wanted);
      expect(frame.isRemoved).toBe(wanted === "refused");
      frame.remove();
    }
  });

  it("is removed when it takes the focus, which goes back", () => {
    const field = document.body.appendChild(document.createElement("textarea"));
    field.focus();
    frame = new real.PictureFrame();
    window.dispatchEvent(new Event("blur")); // Another window.
    expect(frame.isRemoved).toBe(false);
    element().inert = false;
    element().focus();
    expect(document.activeElement).toBe(element());
    window.dispatchEvent(new Event("blur"));
    expect(frame.isRemoved).toBe(true);
    expect(document.activeElement).toBe(field);
    field.remove();
  });

  it("has 3 seconds for a picture, and more for its files", async () => {
    vi.useFakeTimers();
    try {
      frame = new real.PictureFrame();
      const drawn = reasonOf(frame.draw(ask()));
      await vi.advanceTimersByTimeAsync(15_000);
      say({ step: "ready", number: 0 });
      await vi.advanceTimersByTimeAsync(1_000);
      say({ step: "received", number: 1 });
      await vi.advanceTimersByTimeAsync(15_000);
      say({ step: "drawing", number: 1 });
      await vi.advanceTimersByTimeAsync(2_900);
      expect(frame.isRemoved).toBe(false);
      await vi.advanceTimersByTimeAsync(200);
      expect(await drawn).toBe("time");
      expect(frame.isRemoved).toBe(true);
    } finally {
      vi.useRealTimers();
    }
  });
});
