import { createHash } from "node:crypto";
import type { Page } from "playwright-core";
import { newNoteId, newRevisionId } from "../src/notes/newIds";
import { pairDevice } from "./knoten";

const send = globalThis.fetch; // A test can put its own in the place of `fetch` later.

/** What a device keeps in a conflict note. */
interface Version {
  title: string;
  body: string;
  kind?: string;
  properties?: string;
  hidden?: boolean;
  aliases?: string[];
}

/** The hash of a revision, as docs/internals.md describes it. */
function hashOf(fields: string[]): string {
  const hash = createHash("sha256");
  for (const field of fields) {
    const bytes = Buffer.from(field, "utf8");
    const length = Buffer.alloc(8);
    length.writeBigUInt64BE(BigInt(bytes.length));
    hash.update(length).update(bytes);
  }
  return hash.digest("base64");
}

/** A device that has found with sync that the server has another version of a note, and sends its own as a conflict note. */
export class TestDevice {
  constructor(
    private readonly url: string,
    private readonly token: string,
    private readonly name: string,
  ) {}

  private async call(method: string, path: string, body?: unknown) {
    const headers = { Authorization: `Bearer ${this.token}`, "Content-Type": "application/json" };
    const answer = await send(`${this.url}/api/v2/sync/${path}`, { method, headers, body: JSON.stringify(body) });
    if (!answer.ok) throw new Error(await answer.text());
    return answer.json();
  }

  /** Returns the id and the title of the conflict note. */
  async sendConflict(firstId: string, version: Version): Promise<{ id: string; title: string }> {
    const { kind = "inbox", properties = "{}", hidden = false, aliases = [], body } = version;
    const title = `${version.title} (conflict, 2026-12-26, ${this.name})`;
    const [id, revision, now, author] = [newNoteId(), newRevisionId(), Date.now(), `conflict:${firstId}`];
    const dates = [String(now), String(now)];
    const content = [title, kind, body, properties, String(hidden), "false", String(aliases.length), ...aliases];
    const hash = hashOf(["knoten revision 1", revision, id, "", "", "false", ...dates, author, ...content]);
    const { newest } = await this.call("GET", "changes?after=0&proof=0&limit=1");
    const sent = {
      ...{ id, revision, parent: null, second_parent: null, created_ms: now, note_created_ms: now, author },
      ...{ title, kind, body, properties, hidden, deleted: false, aliases, hash },
    };
    const { data } = await this.call("POST", "push", {
      proof: newest,
      revisions: [sent],
      accept: [{ id, revision }],
    });
    if (!data[0].accepted) throw new Error(JSON.stringify(data[0]));
    return { id, title };
  }
}

/** Pairs a device with the login of the page. */
export async function connectDevice(page: Page, url: string, name: string): Promise<TestDevice> {
  const code = await page.evaluate(async () => {
    const answer = await fetch("/api/v2/devices/code", { method: "POST" });
    return (await answer.json()).code as string;
  });
  return new TestDevice(url, (await pairDevice(url, code, name)).token, name);
}
