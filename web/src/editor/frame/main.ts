import type { Answer, Job } from "./messages";

/*
 * The page of the frame in which diagrams and drawings are drawn. It has no access to the page around it, its policy lets
 * it load nothing but the files of the program, and the page removes it if a picture takes too long.
 */

export interface Drawn {
  canvas: HTMLCanvasElement;
  width: number;
  height: number;
}

// The address of this page has the origin of the page around it, although the frame itself has none.
const tell = (answer: Answer) => parent.postMessage(answer, location.origin);

/** Lets the browser send a message, which it does only once the script has paused. */
function giveWay(): Promise<void> {
  return new Promise((resolve) => {
    const { port1, port2 } = new MessageChannel();
    port1.onmessage = () => resolve();
    port2.postMessage(null);
  });
}

/** Not with `toBlob`, which waits for a quiet moment. */
function pictureOf(canvas: HTMLCanvasElement): Blob {
  const [, content] = canvas.toDataURL("image/png").split(",");
  if (!content) throw new Error("The picture is too large");
  return new Blob([Uint8Array.from(atob(content), (sign) => sign.charCodeAt(0))], { type: "image/png" });
}

/** Nothing here may wait for a timer or a quiet moment: in a frame that nobody sees, Chrome makes each of them a second long. */
async function draw(job: Job): Promise<void> {
  const { number } = job;
  tell({ step: "received", number });
  try {
    const { prepare } = await (job.kind === "diagram" ? import("./diagram") : import("./drawing"));
    const drawNow = await prepare(job);
    tell({ step: "drawing", number });
    await giveWay();
    const { canvas, width, height } = await drawNow();
    tell({ step: "drawn", number, picture: pictureOf(canvas), width, height });
  } catch (error) {
    tell({ step: "failed", number, reason: error instanceof Error ? error.message : String(error) });
  }
  document.body.replaceChildren();
}

window.addEventListener("message", (event: MessageEvent<Job>) => {
  if (event.source === parent) void draw(event.data);
});
tell({ step: "ready", number: 0 });
