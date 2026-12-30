const storageKey = "knoten-unanswered";

function read(): [string, string][] {
  try {
    return JSON.parse(sessionStorage.getItem(storageKey) ?? "[]") as [string, string][];
  } catch {
    return [];
  }
}

/**
 * The notes with a request to change them that has no answer, each with the revision that the request names. As long as the note has
 * this revision, the server can still accept the request. It is written before a request leaves, so that it lasts through a reload.
 */
export class Unanswered {
  private readonly revisions = new Map(read());

  has(id: string, revision: string): boolean {
    return this.revisions.get(id) === revision;
  }

  add(id: string, revision: string): void {
    this.revisions.set(id, revision);
    this.write();
  }

  remove(id: string): void {
    this.revisions.delete(id);
    this.write();
  }

  private write(): void {
    try {
      sessionStorage.setItem(storageKey, JSON.stringify([...this.revisions]));
    } catch {
      // It then only lasts as long as the page.
    }
  }
}
