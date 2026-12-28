import { vi } from "vitest";
import type { PictureRequest } from "../frame/messages";
import type { Picture } from "../pictureFrame";

/**
 * Stands in for the frame, which needs a real browser. `draw` says what becomes of each picture. Use it with
 * `vi.mock("./pictureFrame", async (original) => ({ ...(await original<object>()), ...(await import("./testing/pictureFrame")).fake }))`.
 */
export const draw = vi.fn(async (_request: PictureRequest, _time?: number, started = () => {}): Promise<Picture> => {
  started();
  return aPicture();
});

export const aPicture = (): Picture => ({ picture: new Blob(["x"], { type: "image/png" }), width: 10, height: 20 });

/** The frames that were made, the last one at the end. */
export const frames: { isRemoved: boolean; time: number }[] = [];

class PictureFrame {
  isRemoved = false;
  time = 10;
  private give = (_: Error) => {};
  constructor() {
    frames.push(this);
  }
  draw(request: PictureRequest, time: number, started: () => void) {
    return new Promise<Picture>((resolve, reject) => {
      this.give = reject;
      draw(request, time, started).then(resolve, reject);
    });
  }
  remove(failure?: Error) {
    this.isRemoved = true;
    if (failure) this.give(failure);
  }
}

export const fake = { PictureFrame };

URL.createObjectURL = () => "blob:picture"; // jsdom has none.
URL.revokeObjectURL = () => {};
