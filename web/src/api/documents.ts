// The JSON of the server, written by hand. `npm run test:server` compares these types with real answers.

export interface NoteSummary {
  id: string;
  title: string;
  kind: string;
  hidden: boolean;
  created: string;
  updated: string;
  deleted: string | null;
}

export interface TrashedSummary extends NoteSummary {
  revision: string;
}

/**
 * `conflict` keeps the version of `first` that sync could not merge. `first` is null if it was removed for good, or if the conflict is
 * about the schema: `conflict` then has the kind `schema`.
 */
export interface OpenConflict {
  conflict: NoteSummary;
  first: NoteSummary | null;
}

export interface SavedNote extends NoteSummary {
  revision: string;
  changed: boolean;
}

export interface NoteDocument extends NoteSummary {
  revision: string;
  body: string;
  aliases: string[];
  properties: Record<string, unknown>;
}

export interface Page<Item> {
  data: Item[];
  total: number;
}

export interface SearchResult extends NoteSummary {
  excerpt: string;
}

export interface NoteLink {
  target: string;
  heading: string;
  text: string;
  note: NoteSummary | null;
}

export interface ResolvedTitle {
  note: NoteSummary | null;
}

export interface KindCount {
  kind: string;
  notes: number;
}

export interface TagCount {
  tag: string;
  notes: number;
}

export interface GraphNode extends NoteSummary {
  distance: number;
}

export interface Graph {
  nodes: GraphNode[];
  edges: { from: string; to: string }[];
  /** They tell that a limit of the server has kept notes out, or links between these notes. */
  more_nodes: boolean;
  more_edges: boolean;
}

export interface RevisionSummary {
  id: string;
  revision: string;
  parent: string | null;
  created: string;
  author: string | null;
  title: string;
  hidden: boolean;
  deleted: boolean;
}

export interface RevisionDocument extends RevisionSummary {
  kind: string;
  body: string;
  aliases: string[];
  properties: Record<string, unknown>;
}

export interface Consulted {
  consulted: boolean;
}

/** Whether a page counts as open. */
export interface Presence {
  here: boolean;
}

export interface PurgedNote {
  purged_id: string;
}

export interface Attachment {
  hash: string;
  name: string;
  media_type: string;
  size: number;
  link: string;
}

export interface Caller {
  agent: string | null;
  access: string;
  expires: string | null;
}

export interface Session {
  id: string;
  login: string;
  created: string;
  expires: string;
  current: boolean;
}

export interface Ended {
  ended: boolean;
}

export interface Token {
  name: string;
  access: string;
  created: string;
  expires: string | null;
  revoked: string | null;
  last_used: string | null;
}

export interface NewToken extends Token {
  token: string;
}

export interface Device {
  id: string;
  name: string;
  created: string;
  removed: string | null;
  last_used: string | null;
}

export interface PairingCode {
  code: string;
  expires: string;
}

export interface Limits {
  body_bytes: number;
  body_different_words: number;
  body_lines: number;
  body_words: number;
  json_bytes: number;
  links_tags_aliases_attachments: number;
  name_bytes: number;
  page_results: number;
  title_aliases_properties_bytes: number;
  upload_bytes: number;
}

export interface Status {
  database: string;
  encrypted: boolean;
  notes: number;
  trash: number;
  inbox: number;
  agent: string | null;
  access: string;
}

/** A note or a file that a sync has left, and why. `error` is null if the reason has no kind. */
export interface SyncWaiting {
  id: string | null;
  file: string | null;
  to_server: boolean;
  error: string | null;
  message: string;
  needs_owner: boolean;
}

/** How this database syncs with another server. `waiting` is what the last sync that worked has left. */
export interface SyncState {
  state: string;
  error: string | null;
  message: string;
  last_success: string | null;
  /** A sync runs, or was asked for and has not begun. */
  syncing: boolean;
  waiting: SyncWaiting[];
  more_waiting: number;
  need_owner: number;
  connection: { address: string; name: string; device_id: string } | null;
  has_synced: boolean;
  notes_to_send: number;
  notes_to_hide: number;
  notes_to_receive: number;
  files_to_receive: number;
  problems: { id: string; to_server: boolean; message: string }[];
  more_problems: number;
}

export interface Health {
  ok: boolean;
  data: { note_id: string | null; detail: string; repairable: boolean }[];
  total: number;
}

/** Something that the schema does not allow. `reason` is a code, `value` is empty if something is missing, and `message` is for programs. */
export interface Problem {
  /** The name of a property, or `kind`. In a schema, it is `type` or `property` with a name after it, or `today`. */
  property: string;
  reason: string;
  value: string;
  message: string;
}

/** A note that does not fit the schema, with its first problems. */
export interface Misfit extends NoteSummary {
  problems: Problem[];
  more_problems: number;
}

export interface SchemaType {
  type: string;
  meant_for: string;
  requires: string[];
  suggests: string[];
  /** Null in an older version of the schema, and if counting takes too long. */
  notes: number | null;
}

export interface SchemaKind {
  kind: string;
  notes: number | null;
  requires: string[];
  suggests: string[];
  types: SchemaType[];
}

export interface SchemaProperty {
  form: string;
  several: boolean;
  /** Where its links may lead. Without types, every type of the kind is allowed, and null allows any note. */
  to: { kind: string; types: string[] } | null;
  /** knoten uses it itself, so it cannot be changed. */
  fixed: boolean;
}

export interface Schema {
  revision: string;
  /** The type of the note of the day. */
  today: string | null;
  kinds: SchemaKind[];
  properties: Record<string, SchemaProperty>;
}

export interface SchemaRevision extends RevisionSummary {
  schema: Schema;
}

export interface SavedSchema {
  revision: string;
  changed: boolean;
}

export interface RenamedInSchema extends SavedSchema {
  notes: number;
}

/** What a change of the schema would do. It can be saved if there are no problems. `data` has the notes that would get one. */
export interface SchemaCheck extends Page<Misfit> {
  problems: Problem[];
  more_problems: number;
}

export interface ErrorDocument {
  error: string;
  message: string;
  id?: string;
  current_revision?: string;
  taken_by?: string;
  /** What is wrong with a note or the schema. */
  problems?: Problem[];
}
