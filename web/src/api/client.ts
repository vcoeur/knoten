import type { NoteChanges, NoteContent } from "../notes/content";
import { encodeChanges, encodeContent } from "../notes/content";
import type {
  Attachment,
  Caller,
  Consulted,
  Device,
  Ended,
  ErrorDocument,
  Graph,
  Health,
  KindCount,
  Limits,
  Misfit,
  NewToken,
  NoteDocument,
  NoteLink,
  NoteSummary,
  OpenConflict,
  Page,
  PairingCode,
  Presence,
  PurgedNote,
  RenamedInSchema,
  ResolvedTitle,
  RevisionDocument,
  RevisionSummary,
  SavedNote,
  SavedSchema,
  Schema,
  SchemaCheck,
  SchemaRevision,
  SearchResult,
  Session,
  Status,
  SyncState,
  TagCount,
  Token,
  TrashedSummary,
} from "./documents";
import { loginGate } from "./loginGate";
import { rawFields } from "./rawJson";

/** The server has answered with an error. */
export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly document: ErrorDocument,
    readonly retryAfter: number,
  ) {
    super(document.message);
  }

  get kind(): string {
    return this.document.error;
  }
}

/** No answer came, or none that can be read. A change may have been saved. */
export class NoAnswer extends Error {}

/** A note with its content in the form that the pages edit. */
export interface LoadedNote {
  summary: NoteSummary;
  revision: string;
  content: NoteContent;
}

const longestRequest = 150_000; // The server ends its own work after two minutes.
const pauseBeforeSecondTry = 300;

interface Options {
  json?: string;
  form?: FormData;
  signal?: AbortSignal | undefined;
  mayTakeLong?: boolean;
  isLogin?: boolean;
  /** For what the user did not ask for: without a login it fails, and leaves the page as it is. */
  neverOpensLogin?: boolean;
}

/** How the pages ask for something that they show, perhaps without the user. */
export type Asking = Pick<Options, "signal" | "neverOpensLogin">;

let hasBeenLoggedIn = false;

async function send(method: string, path: string, options: Options): Promise<Response> {
  const signals = [options.signal, options.mayTakeLong ? null : AbortSignal.timeout(longestRequest)];
  const init: RequestInit = {
    method,
    signal: AbortSignal.any(signals.filter((signal) => signal instanceof AbortSignal)),
  };
  if (options.json !== undefined) {
    init.headers = { "Content-Type": "application/json" };
    init.body = options.json;
  } else if (options.form) {
    init.body = options.form;
  }
  try {
    return await fetch(path, init);
  } catch (error) {
    options.signal?.throwIfAborted();
    throw new NoAnswer(String(error));
  }
}

async function readError(response: Response): Promise<ApiError | NoAnswer> {
  try {
    const document = (await response.json()) as ErrorDocument;
    if (typeof document.error === "string") {
      return new ApiError(response.status, document, Number(response.headers.get("Retry-After")));
    }
  } catch {
    // A proxy in front of the server answers with a page of its own.
  }
  return new NoAnswer(`status ${response.status}`);
}

async function request(method: string, path: string, options: Options = {}): Promise<string> {
  for (let attempt = 1; ; attempt++) {
    const response = await send(method, path, options);
    if (response.ok) {
      hasBeenLoggedIn = true;
      try {
        return await response.text();
      } catch (error) {
        options.signal?.throwIfAborted();
        throw new NoAnswer(String(error));
      }
    }
    const error = await readError(response);
    const needsLogin = error instanceof ApiError && error.status === 401 && !options.isLogin;
    if (!needsLogin) throw error;
    // The first page after a click on the login link in a web mail can come before its cookie counts.
    if (attempt === 1 && !hasBeenLoggedIn) await new Promise((resolve) => setTimeout(resolve, pauseBeforeSecondTry));
    else if (options.neverOpensLogin) throw error;
    else await loginGate.waitForLogin(hasBeenLoggedIn);
    options.signal?.throwIfAborted();
  }
}

async function ask<Answer>(method: string, path: string, options?: Options): Promise<Answer> {
  const text = await request(method, path, options);
  try {
    return JSON.parse(text) as Answer;
  } catch {
    throw new NoAnswer("the answer is not JSON");
  }
}

const changeListeners = new Set<() => void>();

/** Calls `listener` after each request of this page that can have changed a note. Returns what ends that. */
export function onNoteChange(listener: () => void): () => void {
  changeListeners.add(listener);
  return () => void changeListeners.delete(listener);
}

async function askToChange<Answer>(method: string, path: string, options?: Options): Promise<Answer> {
  try {
    return await ask<Answer>(method, path, options);
  } finally {
    for (const listener of changeListeners) listener(); // Also after an error: the change may have been saved.
  }
}

/** A list gives its parameter several times. */
function withQuery(path: string, parameters: Record<string, string | number | string[] | undefined>): string {
  const query = new URLSearchParams();
  for (const [name, value] of Object.entries(parameters)) {
    for (const one of Array.isArray(value) ? value : [value]) {
      if (one !== undefined && one !== "") query.append(name, String(one));
    }
  }
  return query.size > 0 ? `${path}?${query}` : path;
}

/** Reads a note or a revision, with its properties as they are written. */
function readContent<Document extends NoteDocument | RevisionDocument>(json: string) {
  const { body, aliases, properties: _parsed, ...summary } = JSON.parse(json) as Document;
  const properties = rawFields(json).find(([name]) => name === "properties")?.[1] ?? "{}";
  const { title, kind, hidden } = summary;
  const content: NoteContent = { title, kind, body, aliases, hidden, properties: rawFields(properties) };
  return { summary, content };
}

export interface NoteChoice {
  kind?: string | undefined;
  type?: string | undefined;
  tag?: string | undefined;
  /** Each is `NAME=VALUE`, and a note must have them all. */
  property?: string[] | undefined;
  order?: "updated" | "created";
  limit?: number;
  offset?: number;
}

const notePath = (id: string) => `/api/v2/notes/${encodeURIComponent(id)}`;
const revisionBody = (from: string | undefined) => JSON.stringify(from ? { from } : {});

export const api = {
  /** Never opens the login: it tells whether one is needed. */
  isLoggedIn: async (): Promise<boolean> => {
    try {
      await request("GET", "/api/v2/me", { isLogin: true });
      return true;
    } catch (error) {
      if (error instanceof ApiError && error.status === 401) return false;
      throw error;
    }
  },
  logIn: (password: string) =>
    ask<Session>("POST", "/api/v2/login", { json: JSON.stringify({ password }), isLogin: true }),
  me: () => ask<Caller>("GET", "/api/v2/me"),
  limits: () => ask<Limits>("GET", "/api/v2/limits"),
  status: () => ask<Status>("GET", "/api/v2/status"),
  /** The pages repeat this question by themselves. */
  connection: (signal?: AbortSignal) => ask<SyncState>("GET", "/api/v2/connection", { signal, neverOpensLogin: true }),
  syncNow: () => ask<SyncState>("POST", "/api/v2/connection/sync"),
  /** Tells that a page is open. `page` is a name that it makes up. */
  pageIsHere: (page: string) =>
    ask<Presence>("POST", "/api/v2/pages/here", { json: JSON.stringify({ page }), neverOpensLogin: true }),
  /** Tells that a page goes away. The browser can send a beacon while the page closes. */
  pageIsGone: (page: string): void => {
    navigator.sendBeacon("/api/v2/pages/gone", new Blob([JSON.stringify({ page })], { type: "application/json" }));
  },
  check: (signal: AbortSignal) => ask<Health>("GET", "/api/v2/check", { signal, mayTakeLong: true }),

  list: (choice: NoteChoice, asking?: Asking) =>
    ask<Page<NoteSummary>>("GET", withQuery("/api/v2/notes", { ...choice }), asking),
  search: (query: string, choice: NoteChoice, signal?: AbortSignal) =>
    ask<Page<SearchResult>>("GET", withQuery("/api/v2/search", { q: query, ...choice }), { signal }),
  kinds: () => ask<Page<KindCount>>("GET", "/api/v2/kinds?limit=200"),
  tags: (offset: number) => ask<Page<TagCount>>("GET", withQuery("/api/v2/tags", { limit: 200, offset })),
  trash: (offset: number, limit: number) =>
    ask<Page<TrashedSummary>>("GET", withQuery("/api/v2/trash", { offset, limit })),
  /** With `note`, only the conflicts of this note. The one that it was made for comes first. */
  conflicts: (offset: number, limit: number, note?: string, signal?: AbortSignal) =>
    ask<Page<OpenConflict>>("GET", withQuery("/api/v2/conflicts", { offset, limit, note }), { signal }),
  inbox: (offset: number, limit: number) =>
    ask<Page<NoteSummary>>("GET", withQuery("/api/v2/inbox", { offset, limit })),
  consulted: (offset: number, limit: number, asking?: Asking) =>
    ask<Page<NoteSummary>>("GET", withQuery("/api/v2/consulted", { offset, limit }), asking),
  /** Tells that the user has opened a note. */
  consult: (id: string) => ask<Consulted>("POST", `${notePath(id)}/consulted`, { neverOpensLogin: true }),
  /** With the same `id` and text again, it makes nothing new. */
  capture: (text: string, id: string) =>
    askToChange<SavedNote>("POST", "/api/v2/inbox", { json: JSON.stringify({ text, id }) }),
  resolve: async (title: string) =>
    title === "" ? null : (await ask<ResolvedTitle>("GET", withQuery("/api/v2/resolve", { title }))).note,

  create: (content: Partial<NoteContent> & { title: string }) =>
    askToChange<SavedNote>("POST", "/api/v2/notes", { json: encodeContent(content) }),
  read: async (id: string, signal?: AbortSignal): Promise<LoadedNote> => {
    const { summary, content } = readContent<NoteDocument>(await request("GET", notePath(id), { signal }));
    const { revision, ...note } = summary;
    return { summary: note, revision, content };
  },
  /**
   * With `newRevision`, the note gets a revision with this id, even if nothing differs. An earlier request with the same `from` that
   * is still on its way is then refused when it arrives.
   */
  change: (id: string, from: string, changes: NoteChanges, newRevision?: string) =>
    askToChange<SavedNote>("PATCH", notePath(id), { json: encodeChanges(from, changes, newRevision) }),
  remove: (id: string, from?: string) => askToChange<SavedNote>("DELETE", withQuery(notePath(id), { from })),
  restore: (id: string, options: { from?: string; title?: string } = {}) =>
    askToChange<SavedNote>("POST", `${notePath(id)}/restore`, { json: JSON.stringify(options) }),
  revert: (id: string, revision: string, from: string) =>
    askToChange<SavedNote>("POST", `${notePath(id)}/revert`, { json: JSON.stringify({ revision, from }) }),
  purge: (id: string, from?: string) =>
    askToChange<PurgedNote>("POST", `${notePath(id)}/purge`, { json: revisionBody(from) }),
  links: (id: string, offset: number) =>
    ask<Page<NoteLink>>("GET", withQuery(`${notePath(id)}/links`, { limit: 200, offset })),
  backlinks: (id: string, offset: number, signal?: AbortSignal) =>
    ask<Page<NoteSummary>>("GET", withQuery(`${notePath(id)}/backlinks`, { limit: 50, offset }), { signal }),
  graph: (id: string, depth: number, signal?: AbortSignal) =>
    ask<Graph>("GET", withQuery(`${notePath(id)}/graph`, { depth }), { signal }),
  revisions: (id: string, offset: number) =>
    ask<Page<RevisionSummary>>("GET", withQuery(`${notePath(id)}/revisions`, { limit: 50, offset })),
  revision: async (revision: string): Promise<{ summary: RevisionSummary; content: NoteContent }> =>
    readContent<RevisionDocument>(await request("GET", `/api/v2/revisions/${encodeURIComponent(revision)}`)),

  schema: (asking?: Asking) => ask<Schema>("GET", "/api/v2/schema", asking),

  saveSchema: (from: string, schema: Schema) =>
    askToChange<SavedSchema>("PUT", "/api/v2/schema", { json: JSON.stringify({ from, schema }) }),
  checkSchema: (schema: Schema, offset: number, limit: number, signal?: AbortSignal) =>
    ask<SchemaCheck>("POST", withQuery("/api/v2/schema/check", { offset, limit }), {
      json: JSON.stringify({ schema }),
      signal,
    }),
  /** Changes every note that has the type or the property, so it can take minutes. */
  renameInSchema: (entry: "type" | "property", from: string, name: string, newName: string) =>
    askToChange<RenamedInSchema>("POST", `/api/v2/schema/${entry === "type" ? "types" : "properties"}/rename`, {
      json: JSON.stringify({ from, name, new_name: newName }),
      mayTakeLong: true,
    }),
  schemaRevisions: (offset: number) =>
    ask<Page<RevisionSummary>>("GET", withQuery("/api/v2/schema/revisions", { limit: 50, offset })),
  /** Also reads the version that a conflict of the schema keeps. */
  schemaRevision: (revision: string) =>
    ask<SchemaRevision>("GET", `/api/v2/schema/revisions/${encodeURIComponent(revision)}`),
  misfits: (offset: number, limit: number) =>
    ask<Page<Misfit>>("GET", withQuery("/api/v2/problems", { offset, limit })),
  /** Finds the note of a day, or makes it. */
  today: (day: string) => askToChange<SavedNote>("POST", "/api/v2/today", { json: JSON.stringify({ day }) }),

  upload: (file: File) => {
    const form = new FormData();
    form.set("file", file);
    return ask<Attachment>("POST", "/api/v2/attachments", { form, mayTakeLong: true });
  },
  attachment: async (hash: string): Promise<Attachment | null> => {
    try {
      return await ask<Attachment>("GET", `/api/v2/attachments/${encodeURIComponent(hash)}`);
    } catch (error) {
      // The content of a file can still come from a device: until then it is missing here.
      if (error instanceof ApiError && ["not_found", "content_missing"].includes(error.kind)) return null;
      throw error;
    }
  },

  sessions: (offset = 0) => ask<Page<Session>>("GET", withQuery("/api/v2/sessions", { limit: 200, offset })),
  endSession: (id: string) => ask<Ended>("DELETE", `/api/v2/sessions/${encodeURIComponent(id)}`),
  endAllSessions: () => ask<Ended>("DELETE", "/api/v2/sessions"),
  tokens: (offset = 0) => ask<Page<Token>>("GET", withQuery("/api/v2/tokens", { limit: 200, offset })),
  createToken: (token: { name: string; access: string; expires?: string }) =>
    ask<NewToken>("POST", "/api/v2/tokens", { json: JSON.stringify(token) }),
  revokeToken: (name: string) => ask<Token>("POST", "/api/v2/tokens/revoke", { json: JSON.stringify({ name }) }),
  devices: (offset = 0) => ask<Page<Device>>("GET", withQuery("/api/v2/devices", { limit: 200, offset })),
  /** The code is only in this answer, and the one from before no longer works. */
  createPairingCode: () => ask<PairingCode>("POST", "/api/v2/devices/code"),
  removeDevice: (id: string) => ask<Device>("DELETE", `/api/v2/devices/${encodeURIComponent(id)}`),
};

/** Asks for all pages of a list that is short as a rule. */
export async function everyPage<Item>(ask: (offset: number) => Promise<Page<Item>>): Promise<Item[]> {
  const items: Item[] = [];
  for (;;) {
    const { data, total } = await ask(items.length);
    items.push(...data);
    if (data.length === 0 || items.length >= total) return items;
  }
}

export const attachmentAddress = (hash: string) => `/api/v2/attachments/${encodeURIComponent(hash)}/content`;
