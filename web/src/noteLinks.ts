import { api } from "./api/client";
import type { NoteSummary } from "./api/documents";

const mostPages = 5;

/** Tells where the links of one note lead, with one request for most of them. */
export class NoteLinks {
  private readonly known: Promise<Map<string, NoteSummary | null>>;

  constructor(id: string) {
    this.known = this.load(id).catch(() => new Map()); // Each link then asks by itself.
  }

  private async load(id: string): Promise<Map<string, NoteSummary | null>> {
    const found = new Map<string, NoteSummary | null>();
    for (let page = 0, seen = 0; page < mostPages; page++) {
      const { data, total } = await api.links(id, seen);
      for (const { target, note } of data) found.set(target, note);
      seen += data.length;
      if (data.length === 0 || seen >= total) break;
    }
    return found;
  }

  /**
   * With `mustAsk`, a note that was missing when this one was opened is looked for again. `ask` is for what the list of links does not
   * tell.
   */
  async resolve(
    title: string,
    mustAsk = false,
    ask: (title: string, mustAsk: boolean) => Promise<NoteSummary | null> = api.resolve,
  ): Promise<NoteSummary | null> {
    const note = (await this.known).get(title);
    return note || (note === null && !mustAsk) ? note : ask(title, mustAsk);
  }
}
