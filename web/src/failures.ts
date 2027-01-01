import { ApiError, NoAnswer } from "./api/client";
import type { Problem } from "./api/documents";

import { showSize } from "./noteFiles";
import type { Texts } from "./texts/en";

type Limit = keyof Texts["settings"]["limitNames"];

/** How the server names what is too large in a note. */
const limitsOf: Record<string, Limit> = {
  bytes: "body_bytes",
  lines: "body_lines",
  words: "body_words",
  "different words": "body_different_words",
  "links, tags, aliases and attachments": "links_tags_aliases_attachments",
};

function overLimit({ errors, settings, language }: Texts, limit: Limit, most: string): string {
  const shown = limit.endsWith("_bytes") ? showSize(Number(most), language) : Number(most).toLocaleString(language);
  return errors.atMost(settings.limitNames[limit], shown);
}

/**
 * The server says in English what exactly is wrong. These are the sentences that a person can meet in the pages, with those that take
 * their place. Any other one is left out, and only its kind of error is told. server-tests/messages.test.ts compares them.
 */
const sentences: [said: RegExp, sentence: (texts: Texts, ...found: string[]) => string][] = [
  [/^(?:alias: )?not a valid title: it is empty$/, ({ errors }) => errors.titleEmpty],
  [/^(?:alias: )?not a valid title: it contains (\S+)$/, ({ errors }, signs) => errors.titleSigns(signs)],
  [/^(?:alias: )?not a valid title: it has a line break/, ({ errors }) => errors.titleLineBreak],
  [/^(?:alias: )?not a valid title: a link cannot name it/, ({ errors }) => errors.titleEnd],
  [/^(?:not a valid kind|over a limit: its kind)/, ({ errors }) => errors.kind],
  [/^the schema has no type for the note of the day/, ({ errors }) => errors.noTodayType],
  [/^not a usable token: .* cannot be the name of an agent$/s, ({ errors }) => errors.tokenName],
  [/^not a usable token: its end/, ({ errors }) => errors.tokenEnd],
  [/^--public-url of this server: not a usable address of a server/, ({ errors }) => errors.pairingAddress],
  [
    /^(?:not a valid attachment: .* is not a file name$|over a limit: the name or the media type)/s,
    ({ errors }) => errors.fileName,
  ],
  [
    /^(?:alias: )?over a limit: a title or an alias .* (\d+) bytes/,
    (texts, most) => overLimit(texts, "name_bytes", most),
  ],
  [
    /^over a limit: its title, .* the most is (\d+)/,
    (texts, most) => overLimit(texts, "title_aliases_properties_bytes", most),
  ],
  [
    /^over a limit: (?:its text|it) has \d+ ([^\d]+), and the most is (\d+)/,
    (texts, what, most) => (limitsOf[what] ? overLimit(texts, limitsOf[what], most) : texts.errors.over_limit),
  ],
  [
    /^a file can have at most (\d+) bytes here$/,
    ({ errors, language }, most) => errors.fileLarge(showSize(Number(most), language)),
  ],
];

/** What the schema does not allow in a note, if that is the error. `describeFailure` does not name them. */
export const problemsIn = (error: unknown): Problem[] =>
  error instanceof ApiError && error.kind === "invalid" ? (error.document.problems ?? []) : [];

export function describeFailure(texts: Texts, error: unknown): string {
  if (error instanceof NoAnswer) return texts.errors.noAnswer;
  if (!(error instanceof ApiError)) return texts.errors.page;
  if (problemsIn(error).length > 0) return texts.errors.breaksRules;
  if (error.kind === "too_many_attempts") return texts.errors.too_many_attempts(error.retryAfter);
  for (const [said, sentence] of sentences) {
    const found = said.exec(error.message);
    if (found) return sentence(texts, ...found.slice(1));
  }
  const known = (texts.errors as Record<string, unknown>)[error.kind];
  return typeof known === "string" ? known : texts.errors.system;
}
