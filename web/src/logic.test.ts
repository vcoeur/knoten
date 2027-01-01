import { describe, expect, it, vi } from "vitest";
import { ApiError, api } from "./api/client";
import type { ErrorDocument } from "./api/documents";
import { endOfDay, lastMoment, today } from "./dates";
import { compareTexts } from "./differences";
import { describeFailure } from "./failures";
import { named, shownName, withoutDirectionSigns } from "./names";
import { markMatches, readSearchInput } from "./search";
import { en } from "./texts/en";
import { fr } from "./texts/fr";

describe("search", () => {
  it("takes one tag out of the input", () => {
    // The server takes several spaces for one.
    expect(readSearchInput("old #forêt/pin oak")).toEqual({ query: "old  oak", tag: "forêt/pin" });
    expect(readSearchInput("C# 12 #1")).toEqual({ query: "C# 12 #1", tag: "" });
  });

  it("marks words whatever their case and accents", () => {
    const marked = (text: string, query: string) =>
      markMatches(text, query)
        .map(({ text, isMatch }) => (isMatch ? `[${text}]` : text))
        .join("");
    expect(marked("Forêt: une foret ancienne", "FORÊT anc")).toBe("[Forêt]: une [foret] [anc]ienne");
    expect(marked("un hêtre", "etre")).toBe("un hêtre");
    expect(marked("<b>oak</b> 😀", "oak <b>")).toBe("<[b]>[oak]</[b]> 😀");
    expect(marked("oak", "")).toBe("oak");
  });
});

it("knows the date where the user is", () => {
  vi.stubEnv("TZ", "Pacific/Auckland");
  expect(today(new Date("2026-12-31T12:00:00Z"))).toBe("2027-01-01");
  vi.unstubAllEnvs();
});

it("ends a token after its last day where the user is", () => {
  vi.stubEnv("TZ", "Pacific/Auckland");
  expect(endOfDay("2026-12-31")).toBe("2026-12-31T11:00:00.000Z");
  expect(today(new Date(lastMoment(endOfDay("2026-12-31"))))).toBe("2026-12-31");
  vi.unstubAllEnvs();
});

describe("a name in a sentence", () => {
  it("stays as it is, or is closed off if it can turn the words around it", () => {
    expect(named("Forêt (old) #1 😀 漢")).toBe("Forêt (old) #1 😀 漢");
    expect(named("\u05d0\u05dc\u05d5\u05df 1")).toBe("\u2068\u05d0\u05dc\u05d5\u05df 1\u2069");
    // The second sign would end the part that is closed off.
    expect(named("a\u202eb\u2069c\u200f")).toBe("\u2068abc\u2069");
  });

  it("cannot end its element with a new paragraph, and is never empty", () => {
    expect(named("a\u2029b\u2028c")).toBe("\u2068abc\u2069");
    expect(withoutDirectionSigns("a\u2029\u202eb\u2069\u2028")).toBe("ab");
    for (const nothing of ["\u200b\u200b", "\u3164", " \u202e\u2029", "\u2800\u{e0001}", ""]) {
      expect(shownName(nothing, "nothing")).toBe("nothing");
    }
    for (const title of ["ملاحظات (١)", "רשימה – April 3", "👩‍👩‍👧 family", "नमस्ते", "e\u0301"]) {
      expect(shownName(title, "nothing")).toBe(title);
    }
  });

  it.each([
    ["English", en],
    ["French", fr],
  ])("cannot turn around the words of a text in %s", (_name, texts) => {
    const title = "x\u202ey\u2069z";
    const sentences = [
      texts.common.remove(title),
      texts.errors.titleSigns(title),
      texts.note.createMissing(title),
      texts.saving.left(title),
      texts.saving.unfinishedProperty(title),
      texts.properties.item(title, 1),
      texts.history.agent(title),
      texts.trash.purgeQuestion(title),
      texts.trash.restored(title),
      texts.trash.purged(title),
      texts.trash.titleNow(title),
      texts.settings.revokeName(title),
    ];
    expect(sentences.filter((sentence) => !sentence.includes("\u2068xyz\u2069"))).toEqual([]);
  });
});

describe("an error of the server", () => {
  const say = (texts: typeof en, error: string, message: string) =>
    describeFailure(texts, new ApiError(400, { error, message } as ErrorDocument, 0));

  it("is told in the language of the pages, without the words of the server", () => {
    const messages: [kind: string, message: string, english: string, french: string][] = [
      ["invalid", "not a valid title: it is empty", "The title is empty. Give the note a title.", "Le titre est vide. Donnez un titre à la note."],
      ["invalid", "not a valid title: it contains |", "A title cannot contain |.", "Un titre ne peut pas contenir |."],
      ["invalid", "alias: not a valid title: it contains [[", "A title cannot contain [[.", "Un titre ne peut pas contenir [[."],
      ["over_limit", "a file can have at most 1048576 bytes here", "The file can have at most 1 MB.", "Le fichier peut faire au plus 1\u202fMo."],
      ["over_limit", "over a limit: its text has 600000 lines, and the most is 500000", "This is too large. Lines of a text: at most 500,000.", "C’est trop grand. Lignes d’un texte : au plus 500\u202f000."],
      ["over_limit", "over a limit: it has 20001 links, tags, aliases and attachments, and the most is 20000", "This is too large. Links, tags, other titles and files of a note: at most 20,000.", "C’est trop grand. Liens, étiquettes, autres titres et fichiers d’une note : au plus 20\u202f000."],
      ["invalid", "--public-url of this server: not a usable address of a server: its name has the sign _, which cannot be in a pairing code. Give the server a name with only letters, digits, dots and hyphens", en.errors.pairingAddress, fr.errors.pairingAddress],
      ["invalid", "words that nobody knows", "This cannot be used.", "Cela ne peut pas être utilisé."],
      ["new_kind", "words that nobody knows", "Something went wrong in the server.", "Une erreur est survenue dans le serveur."],
    ]; // biome-ignore format: a list
    for (const [kind, message, english, french] of messages) {
      expect(say(en, kind, message)).toBe(english);
      expect(say(fr, kind, message)).toBe(french);
    }
    expect(say(en, "invalid", 'not a valid kind: use lowercase letters, digits and hyphens: "A b"')).toContain(
      "literature",
    );
  });
});

describe("a change of a note", () => {
  it("asks for a new revision only if it is told to", async () => {
    const sent: string[] = [];
    vi.stubGlobal("fetch", async (_path: string, init: RequestInit) => {
      sent.push(String(init.body));
      return new Response("{}");
    });
    await api.change("id", "R", { hidden: true });
    await api.change("id", "R", { hidden: true }, "NEW");
    await api.change("id", "R", {}, "NEW");
    vi.unstubAllGlobals();
    expect(sent.map((body) => JSON.parse(body))).toEqual([
      { from: "R", hidden: true },
      { from: "R", hidden: true, new_revision: "NEW" },
      { from: "R", new_revision: "NEW" },
    ]);
  });
});

describe("a file that a note names", () => {
  it("is missing also while a device has not sent its content", async () => {
    const answers = [
      ["not_found", 404],
      ["content_missing", 404],
      ["damaged", 500],
    ] as const;
    const found: unknown[] = [];
    for (const [error, status] of answers) {
      vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ error, message: "" }), { status }));
      found.push(await api.attachment("0".repeat(64)).catch((failure: ApiError) => failure.kind));
    }
    vi.unstubAllGlobals();
    expect(found).toEqual([null, null, "damaged"]);
  });
});

describe("differences", () => {
  it("shows the changed lines with their surroundings", () => {
    const lines = Array.from({ length: 20 }, (_, position) => `line ${position}\n`);
    const later = lines.with(10, "changed\n");
    expect(compareTexts(lines.join(""), later.join(""))).toEqual([
      { kind: "skipped", lines: 7 },
      ...lines.slice(7, 10).map((text) => ({ kind: "same", text })),
      { kind: "removed", text: "line 10\n" },
      { kind: "added", text: "changed\n" },
      ...lines.slice(11, 14).map((text) => ({ kind: "same", text })),
      { kind: "skipped", lines: 6 },
    ]);
  });

  it("sees line ends", () => {
    expect(compareTexts("a\r\n", "a\n")).toEqual([
      { kind: "removed", text: "a\r\n" },
      { kind: "added", text: "a\n" },
    ]);
    expect(compareTexts("a", "a")).toEqual([{ kind: "same", text: "a" }]);
  });

  it("gives up when the search takes too long", () => {
    // Both have the same lines in another order, so there are very many ways to match them.
    const text = (step: number) =>
      Array.from({ length: 20_000 }, (_, position) => `${(position * step) % 997}\n`).join("");
    expect(compareTexts(text(3), text(5), 20)).toBe(null);
  });
});
