import { beforeEach, expect, it, vi } from "vitest";
import { type LoadedNote, NoAnswer } from "../api/client";
import type { SavedNote } from "../api/documents";
import { Capture } from "./capture";
import { applyChanges, changesBetween, isAlreadyIn, isUnchanged, type NoteChanges, type NoteContent } from "./content";
import { isReadOnly, type NoteEditing } from "./editing";
import { FakeStore, refusal, savedContent } from "./fakes";
import { OpenNotes } from "./openNotes";
import { type UnsavedText, withTimeLimit } from "./unsaved";

// Random short sequences against a server that answers when the test says so. Each rule has a name; a run counts the first broken rule.

// RUNS and SEED try other sequences.
const env = process.env;
const RUNS = Number(env.RUNS ?? 2000);
const STEPS = 25;
const FIRST = Number(env.SEED ?? 1);

class Random {
  constructor(private state: number) {}
  next() {
    this.state = (this.state + 0x6d2b79f5) | 0;
    let t = Math.imul(this.state ^ (this.state >>> 15), 1 | this.state);
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  }
  below(n: number) {
    return Math.floor(this.next() * n);
  }
  pick<T>(items: T[]): T {
    return items[this.below(items.length)] as T;
  }
}

interface Revision {
  id: string;
  content: NoteContent;
  deleted: boolean;
  author: string;
}
interface Pending {
  what: string;
  author: string;
  act: () => unknown;
  resolve: (value: unknown) => void;
  reject: (error: unknown) => void;
}

class Broken extends Error {
  constructor(
    readonly rule: string,
    detail: string,
  ) {
    super(`${rule}: ${detail}`);
  }
}

const tokens = (text: string): string[] => text.match(/t\d+/g) ?? [];

class World {
  random: Random;
  log: string[] = [];
  revisions: Revision[] = [];
  isPurged = false;
  pending: Pending[] = [];
  zombies: Pending[] = [];
  /** What the browser keeps for all tabs. */
  texts = new Map<string, UnsavedText>();
  storeKind: "fast" | "slow" | "full";
  tabs = new Map<string, Tab>();
  /** Other titles that the user has removed. */
  removedAliases = new Set<string>();
  lastTab = 0;
  lastToken = 0;
  /** Tokens that a user typed and did not remove or give up. */
  live = new Set<string>();
  agreed = new Set<string>();
  /** Replaced without a question, but still offered. */
  offered = new Set<string>();

  constructor(seed: number) {
    this.random = new Random(seed);
    this.storeKind = this.random.pick(["fast", "fast", "fast", "fast", "slow", "full"]);
    this.revisions.push({
      id: "r1",
      deleted: false,
      author: "start",
      content: { title: "Oak", kind: "note", body: "one", aliases: [], hidden: true, properties: [["p", "1"]] },
    });
  }
  get now() {
    return this.revisions.at(-1) as Revision;
  }
  add(content: NoteContent, deleted: boolean, author: string) {
    const same = isUnchanged(changesBetween(this.now.content, content)) && this.now.deleted === deleted;
    if (same) return; // Like the real server.
    this.revisions.push({ id: `r${this.revisions.length + 1}`, content, deleted, author });
  }
  loaded(): LoadedNote {
    const { content, id, deleted } = this.now;
    const { title, kind, hidden } = content;
    return {
      summary: { id: "oak", title, kind, hidden, created: "", updated: "", deleted: deleted ? "now" : null },
      revision: id,
      content,
    } as LoadedNote;
  }
  get keptBodies() {
    return [...this.texts.values()].map((text) => text.changes.body);
  }
  saved = () => ({ ...this.loaded().summary, revision: this.now.id, changed: true }) as unknown as SavedNote;

  ask<T>(what: string, author: string, act: () => T): Promise<T> {
    return new Promise((resolve, reject) => {
      this.pending.push({ what, author, act, resolve: resolve as (v: unknown) => void, reject });
    });
  }
  server(tab: Tab) {
    const alive = () => {
      if (this.isPurged) throw refusal(404, "not_found");
    };
    return {
      read: () =>
        this.ask("read", tab.name, () => {
          alive();
          return this.loaded();
        }),
      revision: (id: string) =>
        this.ask("read", tab.name, () => {
          const found = this.revisions.find((revision) => revision.id === id);
          if (this.isPurged || !found) throw refusal(404, "not_found");
          return { content: found.content };
        }),
      remove: (from: string) =>
        this.ask("remove", tab.name, () => {
          alive();
          if (from !== this.now.id) throw refusal(409, "conflict");
          if (this.now.deleted) throw refusal(409, "in_trash");
          this.add(this.now.content, true, tab.name);
        }),
      change: (_id: string, from: string, changes: NoteChanges, newRevision: string) => {
        const agreed = new Set(this.agreed); // The user can take a decision back while the request is on its way.
        return this.ask(`change ${from} ${JSON.stringify(changes)}`, tab.name, () => {
          alive();
          const before = this.now.content;
          const next = savedContent(before, changes);
          if (this.now.id === newRevision && isUnchanged(changesBetween(before, next))) return this.saved();
          if (from !== this.now.id) throw refusal(409, "conflict");
          if (this.now.deleted) throw refusal(409, "in_trash");
          for (const token of tokens(before.body)) {
            if (tokens(next.body).includes(token)) continue;
            if (agreed.has(token)) continue;
            if (!this.keptBodies.some((body) => tokens(body ?? "").includes(token)))
              throw new Broken("overwrites", `${tab.name} drops ${token} without a decision`);
            this.offered.add(token);
          }
          for (const alias of before.aliases) {
            if ([...next.aliases, next.title].includes(alias) || this.removedAliases.has(alias)) continue;
            throw new Broken("other title lost", `${tab.name} drops ${alias}`);
          }
          if (this.revisions.some(({ id }) => id === newRevision)) throw refusal(400, "invalid");
          this.revisions.push({ id: newRevision, content: next, deleted: false, author: tab.name });
          return this.saved();
        });
      },
      restore: (_id: string, { from }: { from?: string }) =>
        this.ask("restore", tab.name, () => {
          alive();
          if (from !== this.now.id) throw refusal(409, "conflict");
          if (!this.now.deleted) throw refusal(409, "not_in_trash");
          this.add(this.now.content, false, tab.name);
          return this.saved();
        }),
    };
  }
}

class Tab {
  notes: OpenNotes;
  shown: NoteEditing | null = null;
  bodies: string[] = [];
  /** What closed tabs have sent without an answer, once this page has seen their texts. */
  readonly heirOf = new Set<string>();
  readonly store = new FakeStore();
  readonly server: ReturnType<World["server"]>;
  constructor(
    readonly world: World,
    readonly name: string,
  ) {
    this.store.texts = world.texts;
    this.store.delay = world.storeKind === "slow" ? 700 : 5;
    this.server = world.server(this);
    this.notes = new OpenNotes(this.server, withTimeLimit(this.store), name, async () => (tab) => world.tabs.has(tab));
  }

  /** What the page does after "Delete". */
  async remove(note: NoteEditing) {
    if (!(await note.save())) return;
    try {
      await this.server.remove(note.view.base.revision);
    } catch {
      await note.readAgain().catch(() => {});
    }
  }

  /** What the page does with a text that was left behind. */
  async bringBack(note: NoteEditing, text: UnsavedText) {
    if (await note.hasSaved(text)) await note.dismiss(text);
    else await note.takeUp(text);
  }

  /** What the page does with each of these texts when it opens. */
  async settle(note: NoteEditing): Promise<void> {
    for (const text of await this.notes.leftBehind()) {
      let isSaved = await note.hasSaved(text);
      if (isSaved && (await note.block(text))) isSaved = await note.hasSaved(text);
      if (isSaved) await note.dismiss(text);
      const isNewer = !isSaved && (await note.block(text).catch(() => false));
      for (const { revision } of text.doubts ?? []) this.heirOf.add(revision);
      if (isNewer) return this.settle(note);
    }
  }
  get all(): NoteEditing[] {
    return [...(this.notes as unknown as { notes: Set<NoteEditing> }).notes];
  }
}

const flush = () => vi.advanceTimersByTimeAsync(0);
const swallow = (work: Promise<unknown> | undefined, world: World) =>
  void work?.catch((error) => {
    if (error instanceof Broken) world.log.push(`BROKEN ${error.message}`);
  });

function check(world: World) {
  const fail = (rule: string, detail: string) => {
    throw new Broken(rule, detail);
  };
  const drafts = [...world.tabs.values()].flatMap((tab) => tab.all.map((one) => one.view.draft.body));
  const kept = world.keptBodies.map((body) => body ?? "");
  const history = world.revisions.map((revision) => revision.content.body);
  const everywhere = new Set([...drafts, ...kept, ...history].flatMap(tokens));
  for (const token of world.live) if (!everywhere.has(token)) fail("lost", token);
  const reachable = new Set([...drafts, ...kept, world.now.content.body].flatMap(tokens));
  for (const token of world.isPurged ? [] : world.offered) {
    if (world.live.has(token) && !world.agreed.has(token) && !reachable.has(token)) fail("no longer offered", token);
  }
  for (const tab of world.tabs.values()) {
    for (const note of tab.all) {
      const { view } = note;
      const { step } = view.activity;
      const isBusy = step === "saving" || step === "looking";
      const latest = view.decision && "theirs" in view.decision ? view.decision.theirs : view.base;
      if (view.draft.hidden && !view.canAgentsRead && !note.isAtWork && view.decision?.kind !== "gone") {
        const at = world.revisions.findIndex((revision) => revision.id === latest.revision);
        const isOwn = ({ author, id }: Revision) => author === tab.name || tab.heirOf.has(id);
        const seen = world.revisions.slice(at + 1).filter((one) => isOwn(one) && !one.content.hidden);
        if (!world.revisions[at]?.content.hidden || seen.length > 0)
          fail("hidden without a warning", `${tab.name} shows the note as hidden at ${latest.revision}`);
      }
      if (isBusy && !note.isAtWork) fail("stuck", `${tab.name} says ${step} for ever`);
      if (!view.isDirty && !isBusy && !view.decision) {
        const at = world.revisions.findIndex((revision) => revision.id === view.base.revision);
        const known = world.revisions[at] as Revision;
        const later = world.revisions.slice(at + 1);
        const isWaiting = world.pending.some((one) => one.author === tab.name);
        const tidy = (content: NoteContent) => ({ ...content, aliases: [] });
        if (!isUnchanged(changesBetween(tidy(known.content), tidy(view.draft))))
          fail("false saved", `${tab.name} shows ${JSON.stringify(view.draft)} at ${known.id}`);
        const last = later.at(-1);
        if (
          last &&
          later.every((one) => one.author === tab.name) &&
          !isWaiting &&
          !note.isAtWork &&
          !last.deleted &&
          !isUnchanged(changesBetween(tidy(last.content), tidy(view.draft)))
        )
          fail("own late change", `${tab.name}: the server has ${JSON.stringify(last.content)}`);
      }
      if (view.decision?.kind === "conflict") {
        const at = world.revisions.findIndex((revision) => revision.id === view.base.revision);
        const others = world.revisions.slice(at + 1).some((one) => one.author !== tab.name);
        const isBroughtBack = view.decision.theirs === view.base;
        if (!others && !isBroughtBack && !note.view.isDirty) fail("false conflict", tab.name);
      }
    }
  }
}

/** Half a second of rest: the browser must now have all that is unsaved. */
function checkKept(world: World) {
  if (world.storeKind !== "fast") return;
  for (const tab of world.tabs.values()) {
    for (const note of tab.all) {
      if (!note.view.isDirty) continue;
      const copy = world.texts.get(note.key);
      if (!copy) throw new Broken("not kept", `${note.key} is unsaved, and has no copy`);
      const wanted = changesBetween(note.view.base.content, note.view.draft);
      if (!isAlreadyIn(applyChanges(note.view.base.content, copy.changes), wanted))
        throw new Broken("not kept", `${note.key} has an old copy`);
    }
  }
}

async function step(world: World) {
  const { random } = world;
  const say = (text: string) => world.log.push(text);
  const tab = world.tabs.size > 0 ? random.pick([...world.tabs.values()]) : null;
  const note = tab?.shown ?? null;
  const readOnly = note && isReadOnly(note.view);
  const dice = random.below(100);
  if (dice < 30 && world.pending.length > 0) {
    const one = world.pending.splice(random.below(world.pending.length), 1)[0] as Pending;
    const how = random.below(10);
    if (how < 6) {
      say(`server answers ${one.author} ${one.what}`);
      try {
        one.resolve(one.act());
      } catch (error) {
        if (error instanceof Broken) throw error;
        one.reject(error);
      }
    } else if (how < 7) {
      say(`server does, answer lost: ${one.author} ${one.what}`);
      try {
        one.act();
      } catch (error) {
        if (error instanceof Broken) throw error;
      }
      one.reject(random.below(2) ? new NoAnswer("cut") : refusal(503, "stopped"));
    } else if (how < 8) {
      say(`request lost: ${one.author} ${one.what}`);
      one.reject(new NoAnswer("cut"));
    } else if (how < 9) {
      say(`client gives up, request still travels: ${one.author} ${one.what}`);
      if (one.what !== "read") world.zombies.push(one);
      one.reject(new NoAnswer("cut"));
    } else {
      say(`refused: ${one.author} ${one.what}`);
      one.reject(refusal(random.pick([401, 413]), "refused"));
    }
  } else if (dice < 34 && world.zombies.length > 0) {
    const one = world.zombies.splice(random.below(world.zombies.length), 1)[0] as Pending;
    say(`late request arrives: ${one.author} ${one.what}`);
    try {
      one.act();
    } catch (error) {
      if (error instanceof Broken) throw error;
    }
  } else if (dice < 38 && world.tabs.size < 2) {
    const name = `tab${++world.lastTab}`;
    world.tabs.set(name, new Tab(world, name));
    say(`${name} opens`);
  } else if (dice < 41 && !world.isPurged) {
    const { content, deleted } = world.now;
    const how = random.below(4);
    if (how === 0) {
      world.add(content, !deleted, "agent");
      say(`agent: ${deleted ? "restores" : "deletes"}`);
    } else if (how === 1 && deleted && random.below(3) === 0) {
      world.isPurged = true;
      say("agent: purges");
    } else if (!deleted) {
      const token = `t${++world.lastToken}`;
      world.live.add(token);
      const hidden = random.below(4) === 0 ? !content.hidden : content.hidden;
      world.add({ ...content, hidden, body: `${content.body} ${token}` }, false, "agent");
      say(`agent: adds ${token}${hidden === content.hidden ? "" : `, hidden is ${hidden}`}`);
    }
  } else if (dice < 46) {
    say("a second passes");
    await vi.advanceTimersByTimeAsync(1000);
    checkKept(world);
    if (world.storeKind === "full") for (const { store } of world.tabs.values()) store.isFull = !store.isFull;
  } else if (!tab) {
    return;
  } else if (!note) {
    if (dice < 90) {
      say(`${tab.name} opens the note`);
      const from = world.revisions.length;
      swallow(
        tab.notes.open("oak").then((editing) => {
          if (tab.shown || !world.tabs.has(tab.name)) return;
          if (random.below(10) === 0) return say(`${tab.name} went elsewhere before the note was there`);
          tab.shown = editing;
          tab.bodies = [editing.view.draft.body];
          tab.notes.enter(editing);
          swallow(tab.settle(editing), world);
          const at = world.revisions.findIndex((revision) => revision.id === editing.view.base.revision);
          if (!editing.view.isDirty && !editing.isAtWork && at + 1 < from)
            say(`BROKEN stale: opened r${at + 1}, the server had r${from}`);
        }),
        world,
      );
    }
  } else if (dice < 62) {
    if (readOnly) return;
    const how = random.below(12);
    const { draft } = note.view;
    if (how < 5) {
      const token = `t${++world.lastToken}`;
      world.live.add(token);
      say(`${tab.name} types ${token}`);
      note.edit({ body: `${draft.body} ${token}` });
      tab.bodies.push(note.view.draft.body);
    } else if (how < 7) {
      const body = random.pick(tab.bodies);
      const now = tokens(body);
      const gone = tokens(draft.body).filter((token) => !now.includes(token));
      say(`${tab.name} goes back to "${body}"`);
      for (const token of gone) {
        world.live.delete(token);
        world.agreed.add(token);
      }
      for (const token of now) if (!tokens(draft.body).includes(token)) world.agreed.delete(token);
      note.edit({ body });
    } else if (how < 8) {
      const title = random.pick(["Oak", "Elm", "Ash"]);
      say(`${tab.name} titles ${title}`);
      note.edit({ title });
    } else if (how < 9) {
      const json = random.pick(["1", "2", "[1"]);
      say(`${tab.name} sets p to ${json}`);
      note.edit({ properties: [["p", json]] });
    } else if (how === 10) {
      const alias = random.pick(["Tree", "Wood"]);
      say(`${tab.name} adds the other title ${alias}`);
      world.removedAliases.delete(alias);
      note.edit({ aliases: [...new Set([...draft.aliases, alias])] });
    } else if (how === 11) {
      const [first, ...rest] = draft.aliases;
      if (!first) return;
      say(`${tab.name} removes the other title ${first}`);
      world.removedAliases.add(first);
      note.edit({ aliases: rest });
    } else {
      say(`${tab.name} switches hidden to ${!draft.hidden} and saves`);
      if (draft.hidden) note.edit({ hidden: false });
      swallow(draft.hidden ? note.save() : note.hide(), world);
    }
  } else if (dice < 72) {
    say(`${tab.name} saves`);
    swallow(note.save(), world);
  } else if (dice < 80) {
    say(`${tab.name} leaves`);
    tab.shown = null;
    tab.notes.leave(note);
  } else if (dice < 86) {
    const { decision, draft } = note.view;
    if (decision?.kind === "conflict") {
      const how = random.below(3);
      const theirs = tokens(decision.theirs.content.body).filter((token) => !tokens(draft.body).includes(token));
      if (how < 2) for (const token of theirs) world.agreed.add(token);
      if (how === 0) {
        say(`${tab.name} keeps mine`);
        swallow(note.keepMine(), world);
      } else if (how === 1) {
        say(`${tab.name} edits by hand`);
        swallow(note.editByHand(), world);
      } else {
        say(`${tab.name} takes theirs`);
        for (const token of tokens(draft.body)) world.live.delete(token);
        swallow(note.takeTheirs(), world);
      }
    } else if (decision?.kind === "in trash") {
      say(`${tab.name} restores and saves`);
      swallow(note.restoreAndSave(), world);
    } else if (readOnly) {
      say(`${tab.name} restores`);
      swallow(note.restore(), world);
    } else {
      say(`${tab.name} reads again`);
      swallow(note.readAgain(), world);
    }
  } else if (dice < 88) {
    if (readOnly) return;
    say(`${tab.name} deletes the note`);
    swallow(tab.remove(note), world);
  } else if (dice < 89) {
    say(`${tab.name} logs out`);
    for (const one of world.tabs.values()) {
      swallow(one.notes.forgetAll(), world);
      world.live = new Set(
        [...world.live].filter((token) => world.revisions.some(({ content }) => tokens(content.body).includes(token))),
      );
    }
    for (const text of [...world.texts.keys()]) swallow(tab.store.remove(text), world);
    world.zombies.push(...world.pending.filter(({ what }) => what !== "read"));
    world.pending = [];
    world.tabs.clear();
    await vi.advanceTimersByTimeAsync(5000);
    if (world.texts.size > 0) throw new Broken("kept after the logout", JSON.stringify([...world.texts.keys()]));
  } else if (dice < 93) {
    say(`${tab.name} crashes after a pause`);
    await vi.advanceTimersByTimeAsync(1000);
    checkKept(world);
    if (world.storeKind !== "fast") {
      // The page has said that the browser does not keep the text, or the browser had no time.
      const elsewhere = [...world.keptBodies, ...world.revisions.map(({ content }) => content.body)].join(" ");
      const others = [...world.tabs.values()].filter((one) => one !== tab).flatMap((one) => one.all);
      const found = tokens([elsewhere, ...others.map((one) => one.view.draft.body)].join(" "));
      world.live = new Set([...world.live].filter((token) => found.includes(token)));
    }
    world.tabs.delete(tab.name);
    for (const one of world.pending.filter((one) => one.author === tab.name)) {
      if (one.what !== "read") world.zombies.push(one);
    }
    world.pending = world.pending.filter((one) => one.author !== tab.name);
    tab.store.stopKeeping(); // A crashed tab writes nothing more.
  } else {
    const left = (await tab.notes.leftBehind()) as UnsavedText[];
    const text = left[0];
    if (!text) return;
    say(`${tab.name} brings back ${text.key} (${text.revision}) ${JSON.stringify(text.changes)}`);
    swallow(tab.bringBack(note, text), world);
  }
}

/** A tab that made the note visible, with or without a text, and was closed while its request was on the way. Another tab can live. */
async function closeTab(world: World, first: Tab) {
  const { random } = world;
  const wait = () => vi.advanceTimersByTimeAsync(20);
  const enter = async (tab: Tab) => {
    void tab.notes.open("oak").then((note) => {
      tab.shown = note;
      tab.bodies = [note.view.draft.body];
      tab.notes.enter(note);
    });
    await wait();
    const reading = world.pending.shift() as Pending;
    reading.resolve(reading.act());
    await wait();
    return tab.shown as unknown as NoteEditing;
  };
  world.storeKind = "fast";
  first.store.delay = 5;
  if (random.below(2)) {
    const other = new Tab(world, "other");
    world.tabs.set("other", other);
    const note = await enter(other);
    if (random.below(2)) note.edit({ title: "Elm" });
    world.live.add("t90");
    world.add({ ...world.now.content, body: "one t90" }, false, "agent");
    world.log.push("other has the note open, then an agent adds t90");
  }
  const note = await enter(first);
  const withText = random.below(3) > 0;
  if (withText) world.live.add("t91");
  note.edit({ hidden: false, ...(withText ? { body: `${note.view.draft.body} t91` } : {}) });
  swallow(note.save(), world);
  await wait();
  const sent = world.pending.shift() as Pending;
  world.zombies.push(sent);
  sent.reject(new NoAnswer("cut"));
  await wait();
  world.pending.shift()?.reject(new NoAnswer("cut"));
  const again = random.below(2) === 0;
  if (again) note.edit({ hidden: true });
  await vi.advanceTimersByTimeAsync(1000);
  world.tabs.delete(first.name);
  first.store.stopKeeping();
  world.log.push(
    `tab0 shows the note${withText ? " with t91" : ""}, no answer${again ? ", hides it again" : ""}, is closed`,
  );
}

beforeEach(() => vi.useFakeTimers());

it("holds the rules", { timeout: 300_000 }, async () => {
  const found = new Map<string, { count: number; seed: number; log: string[]; message: string }>();
  let steps = 0;
  const ends = new Map<string, number>();
  for (let seed = FIRST; seed < FIRST + RUNS; seed++) {
    const world = new World(seed);
    const first = new Tab(world, "tab0");
    world.tabs.set("tab0", first);
    const inspect = () => {
      check(world);
      const broken = world.log.find((line) => line.startsWith("BROKEN"));
      if (broken) throw new Broken(broken.split(":")[0]?.slice(7) ?? "", broken);
    };
    try {
      if (seed % 2 === 0) await closeTab(world, first);
      for (let count = 0; count < STEPS; count++) {
        await step(world);
        steps++;
        await vi.advanceTimersByTimeAsync(world.random.pick([0, 1, 7, 20]));
        inspect();
      }
      await vi.advanceTimersByTimeAsync(100);
      // The network is well again: every page must reach a rest or a question.
      for (const tab of world.tabs.values()) if (tab.shown) swallow(tab.shown.save(), world);
      for (let count = 0; count < 60; count++) {
        await vi.advanceTimersByTimeAsync(world.storeKind === "slow" ? 1000 : 20);
        const one = world.pending.shift();
        if (!one) {
          // A text can also have been brought back after the last save.
          const failed = [...world.tabs.values()].filter(({ shown }) => {
            if (!shown || shown.isAtWork) return false;
            return shown.view.activity.step === "failed" || (shown.view.isDirty && !shown.view.decision);
          });
          const isAtWork = [...world.tabs.values()].some((tab) => tab.shown?.isAtWork);
          if (count > 50 || (failed.length === 0 && !isAtWork)) break;
          for (const tab of failed) swallow(tab.shown?.save(), world);
          continue;
        }
        world.log.push(`end: server answers ${one.author} ${one.what}`);
        try {
          one.resolve(one.act());
        } catch (error) {
          if (error instanceof Broken) throw error;
          one.reject(error);
        }
        await flush();
        inspect();
      }
      for (const tab of world.tabs.values()) {
        if (!tab.shown) continue;
        const { activity, decision, isDirty } = tab.shown.view;
        const end = `${activity.step} ${decision?.kind ?? ""}${isDirty ? " unsaved" : ""}`;
        ends.set(end, (ends.get(end) ?? 0) + 1);
        if (activity.step === "failed") throw new Broken("no end", String(activity.error));
        if (isDirty && !decision) throw new Broken("no end", `${tab.name} is not saved, and asks nothing`);
      }
    } catch (error) {
      if (!(error instanceof Broken)) throw new Error(`seed ${seed}\n${world.log.join("\n")}`, { cause: error });
      const known = found.get(error.rule);
      if (!known) found.set(error.rule, { count: 1, seed, log: world.log, message: error.message });
      else {
        known.count++;
        if (world.log.length < known.log.length) Object.assign(known, { seed, log: world.log, message: error.message });
      }
    }
    vi.clearAllTimers();
  }
  console.log(`${RUNS} sequences, ${steps} steps, ends ${JSON.stringify([...ends])}`);
  for (const [rule, { count, seed, log, message }] of found) {
    console.log(`### ${rule}: ${count} times. Shortest: seed ${seed}\n${message}\n  ${log.join("\n  ")}`);
  }
  expect([...found.keys()]).toEqual([]);
});

it("holds the rules of the inbox", { timeout: 300_000 }, async () => {
  const broken: string[] = [];
  for (let seed = FIRST; seed < FIRST + RUNS / 4; seed++) {
    const random = new Random(seed);
    const log: string[] = [];
    const inbox = new Map<string, string>();
    const texts = new Map<string, UnsavedText>();
    const late: (() => void)[] = [];
    let lastTab = 0;
    let lastToken = 0;
    const capture = async (text: string, id: string) => {
      const act = () => {
        if (inbox.has(id) && inbox.get(id) !== text) throw refusal(400, "invalid");
        inbox.set(id, text);
      };
      const how = random.below(6);
      log.push(
        `server: ${["does", "does", "does, answer lost", "request lost", "request late", "refuses"][how]} ${text}`,
      );
      await new Promise((resolve) => setTimeout(resolve, random.below(30)));
      if (how === 5) throw refusal(413, "over_limit");
      if (how < 3) act();
      if (how === 4) late.push(act);
      if (how > 1) throw new NoAnswer("cut");
    };
    const openTab = () => {
      const store = new FakeStore();
      store.texts = texts;
      store.delay = 5;
      return { store, field: new Capture({ capture }, store, `tab${++lastTab}`) };
    };
    let tab = openTab();
    const typed = new Set<string>();
    /** The text was changed after it was sent, so that a part of it may be there twice. */
    const mayRepeat = new Set<string>();
    for (let count = 0; count < STEPS; count++) {
      const dice = random.below(10);
      if (dice < 3) {
        const token = `t${++lastToken}`;
        typed.add(token);
        for (const earlier of tokens(tab.field.view.text)) mayRepeat.add(earlier);
        log.push(`types ${token}`);
        tab.field.edit(`${tab.field.view.text} ${token}`);
      } else if (dice < 7) void tab.field.send();
      else if (dice < 8) late.shift()?.();
      else if (dice < 9) {
        log.push("crash");
        await vi.advanceTimersByTimeAsync(500);
        tab.store.stopKeeping();
        tab = openTab();
      } else {
        const [left] = [...texts.values()].filter((text) => text.tab !== `tab${lastTab}`);
        if (!left) continue;
        log.push(`brings back ${left.key}`);
        if (!tab.field.isEmpty) for (const token of tokens(left.changes.body ?? "")) mayRepeat.add(token);
        if (!tab.field.isEmpty) for (const token of tokens(tab.field.view.text)) mayRepeat.add(token);
        void tab.field.takeUp(left);
      }
      await vi.advanceTimersByTimeAsync(random.pick([0, 5, 20]));
      const kept = [...texts.values()].map((text) => text.changes.body ?? "");
      const everywhere = tokens([tab.field.view.text, ...kept, ...inbox.values()].join(" "));
      for (const token of typed)
        if (!everywhere.includes(token)) broken.push(`seed ${seed}: lost ${token}\n${log.join("\n")}`);
      const sent = [...inbox.values()].flatMap(tokens);
      for (const token of typed) {
        if (sent.filter((one) => one === token).length > 1 && !mayRepeat.has(token))
          broken.push(`seed ${seed}: twice ${token}\n${log.join("\n")}`);
      }
      if (broken.length > 0) break;
    }
    vi.clearAllTimers();
    if (broken.length > 0) break;
  }
  expect(broken).toEqual([]);
});
