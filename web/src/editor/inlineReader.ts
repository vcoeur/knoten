/**
 * Finds the links and tags of notes in the text of one paragraph or heading.
 *
 * This is the reader of the core, `internal/notes/inline.go`, in TypeScript, with positions added. Keep the two the same:
 * what is shown as a link here must be a link there. Like that one, it takes time in step with the length of the text.
 */

export interface NoteLink {
  from: number;
  to: number;
  target: string;
  heading: string;
  label: string;
}

export interface Tag {
  from: number;
  to: number;
  name: string;
}

export interface Found {
  links: NoteLink[];
  tags: Tag[];
  /** Web addresses that are written without any mark. */
  addresses: { from: number; to: number }[];
}

interface Bracket {
  textStart: number;
  tagsBefore: number;
  isImage: boolean;
  /** Another [ follows inside, so the text cannot be the name of a definition. */
  hasBrackets: boolean;
}

const alphaNumeric = /[a-zA-Z0-9]/;
const asciiLetter = /[a-zA-Z]/;
const markdownSpace = /[ \t\n\r]/;
const punctuation = /[!-/:-@[-`{-~]/;
const letterOrDigit = /[\p{L}\p{Nd}\p{M}]/u;
const letter = /\p{L}/u;
const tagName = /[\p{L}\p{Nd}\p{M}\-_/]*/uy;
const bracketedAddress =
  // biome-ignore lint/suspicious/noControlCharactersInRegex: CommonMark names them.
  /<(?:[a-zA-Z0-9.!#$%&'*+/=?^_`{|}~-]{1,63}@[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(?:\.[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)*|[a-zA-Z][a-zA-Z0-9.+-]{1,32}:[^\x00-\x20<>]*)>/y;

/** The spaces that Go removes from the ends of a title. JavaScript also removes U+FEFF, and leaves U+0085. */
const titleSpaces = "[\\t\\n\\v\\f\\r \\u0085\\u00a0\\u1680\\u2000-\\u200a\\u2028\\u2029\\u202f\\u205f\\u3000]+";
const spacesAtStart = new RegExp(`^${titleSpaces}`);
const spacesAtEnd = new RegExp(`(?<!${titleSpaces.slice(0, -1)})${titleSpaces}$`);

function trimTitle(text: string): string {
  return text.replace(spacesAtStart, "").replace(spacesAtEnd, "");
}

function runLength(text: string, position: number, belongs: (character: string) => boolean): number {
  let end = position;
  while (end < text.length && belongs(text[end])) end++;
  return end - position;
}

const isSpace = (character: string) => markdownSpace.test(character);
const isAlphaNumeric = (character: string) => alphaNumeric.test(character);
const isHostCharacter = (character: string) => isAlphaNumeric(character) || "-@:%._+~#=".includes(character);
const isBlank = (text: string) => runLength(text, 0, isSpace) === text.length;
const isEscape = (text: string, position: number) =>
  text[position] === "\\" && position + 1 < text.length && punctuation.test(text[position + 1]);

/** The form in which the names of definitions are compared. */
export function definitionName(name: string): string {
  return name
    .replace(/^[ \t\n\v\f\r]+/, "")
    .trimEnd()
    .replace(/[ \t\n\r]+/g, " ")
    .toLowerCase()
    .toUpperCase();
}

/** Reads one paragraph or heading. `isDefined` tells whether the note has `[name]: address` for a name. */
export function readInline(text: string, isDefined: (name: string) => boolean, countTags = true): Found {
  return new InlineReader(text, isDefined, countTags).read();
}

class InlineReader {
  private position = 0;
  private readonly found: Found = { links: [], tags: [], addresses: [] };
  private readonly openers: Bracket[] = [];
  /** How many openers, from the first, stand before a finished link. Links cannot hold links. */
  private deadOpeners = 0;
  private lastBackticks: Map<number, number> | null = null;
  /** The ends of HTML, such as -->, that are nowhere in the rest of the text. */
  private readonly missingEnds = new Set<string>();
  /** A bare web address can start here. */
  private afterBreak = true;

  constructor(
    private readonly text: string,
    private readonly isDefined: (name: string) => boolean,
    private readonly countTags: boolean,
  ) {}

  read(): Found {
    const { text } = this;
    while (this.position < text.length) {
      const canStartAddress = this.afterBreak;
      this.afterBreak = true;
      switch (text[this.position]) {
        case "\\":
          this.position++;
          if (this.position < text.length && text[this.position] !== "\n") {
            this.afterBreak = text[this.position] === " ";
            this.position++;
          }
          break;
        case "`":
          this.skipCode();
          break;
        case "<":
          this.skipHTML();
          break;
        case "!":
        case "[":
          this.readOpening();
          break;
        case "]":
          this.readClosing();
          break;
        case "#":
          this.readTag();
          break;
        case " ":
        case "\n":
        case "*":
        case "_":
        case "~":
        case "(":
          this.position++;
          break;
        default: {
          const length = canStartAddress && this.openers.length === 0 ? webAddressLength(text, this.position) : 0;
          if (length > 0) {
            this.found.addresses.push({ from: this.position, to: this.position + length });
            this.position += length;
            break;
          }
          this.position++;
          this.afterBreak = false;
        }
      }
    }
    return this.found;
  }

  private skipCode() {
    const { text } = this;
    const isBacktick = (character: string) => character === "`";
    const length = runLength(text, this.position, isBacktick);
    if (!this.lastBackticks) {
      this.lastBackticks = new Map();
      for (let position = text.indexOf("`", this.position); position >= 0; ) {
        const run = runLength(text, position, isBacktick);
        this.lastBackticks.set(run, position);
        position = text.indexOf("`", position + run);
      }
    }
    const start = this.position;
    this.position += length;
    if ((this.lastBackticks.get(length) ?? 0) <= start) return;
    for (;;) {
      this.position = text.indexOf("`", this.position);
      const run = runLength(text, this.position, isBacktick);
      this.position += run;
      if (run === length) return;
    }
  }

  private skipHTML() {
    const { text } = this;
    bracketedAddress.lastIndex = this.position;
    const address = bracketedAddress.exec(text);
    if (address) {
      this.position += address[0].length;
      return;
    }
    const kinds: [start: string, inner: number, end: string][] = [
      ["<!--", 2, "-->"],
      ["<?", 1, "?>"],
      ["<![CDATA[", 9, "]]>"],
    ];
    for (const [start, inner, end] of kinds) {
      if (text.startsWith(start, this.position)) {
        this.skipUntil(inner, end);
        return;
      }
    }
    const third = text[this.position + 2];
    if (text[this.position + 1] === "!" && third >= "A" && third <= "Z") {
      this.skipUntil(2, ">");
      return;
    }
    this.position += Math.max(htmlTagLength(text, this.position), 1);
    this.afterBreak = this.position > 1 && text[this.position - 1] === ">";
  }

  private skipUntil(ahead: number, end: string) {
    if (!this.missingEnds.has(end)) {
      const index = this.text.indexOf(end, this.position + ahead);
      if (index >= 0) {
        this.position = index + end.length;
        return;
      }
      this.missingEnds.add(end);
    }
    this.position++;
    this.afterBreak = false;
  }

  private readOpening() {
    const { text } = this;
    const isImage = text[this.position] === "!";
    const start = this.position + (isImage ? 1 : 0);
    const link = readNoteLink(text, start);
    if (link) {
      if (link.target !== "") this.found.links.push({ ...link, from: this.position });
      this.position = link.to;
      return;
    }
    if (text[start] !== "[") {
      this.position++;
      this.afterBreak = false;
      return;
    }
    if (this.openers.length > 0) this.openers[this.openers.length - 1].hasBrackets = true;
    this.position = start + 1;
    this.openers.push({ textStart: this.position, tagsBefore: this.found.tags.length, isImage, hasBrackets: false });
  }

  /** Decides whether a ] ends the text of a link or an image. Tags in such a text do not count. */
  private readClosing() {
    const textEnd = this.position;
    this.position++;
    this.afterBreak = false;
    const opener = this.openers.pop();
    if (!opener) return;
    const isDead = !opener.isImage && this.openers.length < this.deadOpeners;
    this.deadOpeners = Math.min(this.deadOpeners, this.openers.length);
    if (isDead) return;
    const length = this.addressLength(opener, textEnd);
    if (length < 0) return;
    this.position += length;
    this.afterBreak = true;
    this.found.tags.length = opener.tagsBefore;
    if (!opener.isImage) this.deadOpeners = this.openers.length;
  }

  /** Measures what follows [text] when it makes a link, or returns -1 when there is no link. */
  private addressLength(opener: Bracket, textEnd: number): number {
    const { text, position } = this;
    const inline = inlineAddressLength(text, position);
    if (inline > 0) return inline;
    const textIsDefined = () => !opener.hasBrackets && this.hasDefinition(text.slice(opener.textStart, textEnd));
    const length = delimitedLength(text, position, "[", "]");
    if (length > 0) {
      const name = text.slice(position + 1, position + length - 1);
      return (isBlank(name) ? textIsDefined() : this.hasDefinition(name)) ? length : -1;
    }
    return textIsDefined() ? 0 : -1;
  }

  private hasDefinition(name: string): boolean {
    const longest = 999; // By CommonMark.
    return name.length <= longest && this.isDefined(name);
  }

  /** The sign must not follow a letter, a digit or one of /&#-, because it is then part of something else, such as C#. */
  private readTag() {
    const { text } = this;
    const start = this.position;
    this.position++;
    this.afterBreak = false;
    const before = start > 0 ? characterBefore(text, start) : "";
    const first = this.position < text.length ? String.fromCodePoint(text.codePointAt(this.position) as number) : "";
    if ((before && (letterOrDigit.test(before) || "/&#-".includes(before))) || !letter.test(first)) return;
    tagName.lastIndex = this.position;
    let end = this.position + (tagName.exec(text)?.[0].length ?? 0);
    while ("-_/".includes(text[end - 1])) end--; // As in _#tag_ or "#tag - text".
    if (this.countTags) this.found.tags.push({ from: start, to: end, name: text.slice(this.position, end) });
    this.position = end;
  }
}

function characterBefore(text: string, position: number): string {
  const isPair =
    position > 1 && /[\udc00-\udfff]/.test(text[position - 1]) && /[\ud800-\udbff]/.test(text[position - 2]);
  return text.slice(position - (isPair ? 2 : 1), position);
}

/** Reads [[Title#heading|text]] at a position. */
export function readNoteLink(text: string, start: number): NoteLink | null {
  if (!text.startsWith("[[", start)) return null;
  const innerStart = start + 2;
  let end = innerStart;
  let unclosed = 0;
  for (; ; end++) {
    // A [[ inside starts another link. Stopping there also keeps the text from being read again and again.
    if (end + 1 >= text.length || text[end] === "\n" || (text[end] === "[" && text[end + 1] === "[")) return null;
    if (text[end] === "]" && text[end + 1] === "]") break;
    if (text[end] === "[") unclosed++;
    else if (text[end] === "]") unclosed--;
  }
  // In [[Plan [draft]]], the first bracket after "draft" belongs to the title.
  for (; unclosed > 0 && text[end + 2] === "]"; unclosed--) end++;
  const inner = text.slice(innerStart, end);
  if (trimTitle(inner) === "") return null;
  const bar = inner.indexOf("|");
  let address = bar < 0 ? inner : inner.slice(0, bar);
  if (bar >= 0 && address.endsWith("\\")) address = address.slice(0, -1); // Inside a table, | is written \|
  const sign = address.indexOf("#");
  return {
    from: start,
    to: end + 2,
    target: trimTitle(sign < 0 ? address : address.slice(0, sign)),
    heading: sign < 0 ? "" : trimTitle(address.slice(sign + 1)),
    label: bar < 0 ? "" : trimTitle(inner.slice(bar + 1)),
  };
}

/** Measures an HTML tag such as <a href="x"> or </a>, or returns 0. */
function htmlTagLength(text: string, start: number): number {
  let position = start + 1;
  const isClosing = text[position] === "/";
  if (isClosing) position++;
  if (!asciiLetter.test(text[position] ?? "")) return 0;
  position += runLength(text, position, (character) => isAlphaNumeric(character) || character === "-");
  for (;;) {
    const spaces = runLength(text, position, isSpace);
    position += spaces;
    if (position === text.length) return 0;
    const character = text[position];
    if (character === ">") return position + 1 - start;
    if (isClosing) return 0;
    if (character === "/" && text[position + 1] === ">") return position + 2 - start;
    if (spaces === 0 || !/[a-zA-Z_:]/.test(character)) return 0;
    const length = attributeLength(text, position);
    if (length === 0) return 0;
    position += length;
  }
}

/** Measures name, name=value, name='value' or name="value", or returns 0. */
function attributeLength(text: string, start: number): number {
  const nameEnd =
    start + runLength(text, start, (character) => isAlphaNumeric(character) || "_:.-".includes(character));
  let position = nameEnd + runLength(text, nameEnd, isSpace);
  if (text[position] !== "=") return nameEnd - start;
  position++;
  position += runLength(text, position, isSpace);
  const quote = text[position];
  if (quote === '"' || quote === "'") {
    const end = text.indexOf(quote, position + 1);
    return end < 0 ? 0 : end + 1 - start;
  }
  const value = runLength(text, position, (character) => character > " " && !"\"'=<>`".includes(character));
  return value === 0 ? 0 : position + value - start;
}

/** Measures (address "title") after the text of a link, or returns 0. */
function inlineAddressLength(text: string, start: number): number {
  if (text[start] !== "(") return 0;
  let position = start + 1;
  position += runLength(text, position, isSpace);
  if (position < text.length && text[position] !== ")") {
    const length = destinationLength(text, position);
    if (length === 0) return 0;
    position += length;
    position += runLength(text, position, isSpace);
    if (position < text.length && text[position] !== ")") {
      const title = titleLength(text, position);
      if (title === 0) return 0;
      position += title;
      position += runLength(text, position, isSpace);
    }
  }
  return text[position] === ")" ? position + 1 - start : 0;
}

function destinationLength(text: string, start: number): number {
  let position = start;
  if (text[start] === "<") {
    for (position++; position < text.length && text[position] !== "\n" && text[position] !== "<"; position++) {
      if (text[position] === ">") return position + 1 - start;
      if (isEscape(text, position)) position++;
    }
    return 0;
  }
  // Without this limit, the many addresses of [a](b[a](b[a](b would each be read to the end.
  const deepest = 32;
  let depth = 0;
  for (; position < text.length && !isSpace(text[position]); position++) {
    if (isEscape(text, position)) position++;
    else if (text[position] === "(") {
      if (++depth > deepest) return 0;
    } else if (text[position] === ")" && --depth < 0) break;
  }
  return Math.min(position, text.length) - start;
}

function titleLength(text: string, start: number): number {
  const quote = text[start];
  if (quote === '"' || quote === "'") return delimitedLength(text, start, quote, quote);
  return quote === "(" ? delimitedLength(text, start, "(", ")") : 0;
}

/** Measures what stands between two characters that cannot be nested, with them, or returns 0. */
function delimitedLength(text: string, start: number, open: string, close: string): number {
  if (text[start] !== open) return 0;
  for (let position = start + 1; position < text.length; position++) {
    if (isEscape(text, position)) position++;
    else if (text[position] === close) return position + 1 - start;
    else if (text[position] === open) return 0;
  }
  return 0;
}

const addressStart = /(?:https?:\/\/|ftp:\/\/|www\.)/y;

/** Measures an address written without any mark, such as http://example.org/#part, or returns 0. */
function webAddressLength(text: string, start: number): number {
  addressStart.lastIndex = start;
  const opening = addressStart.exec(text);
  if (!opening) return 0;
  let position = start + opening[0].length;
  const longestHost = 256;
  let host = runLength(text.slice(position, position + longestHost + 1), 0, isHostCharacter);
  // The last dot before a letter starts the last part of the host name.
  while (host > 0 && !(text[position + host] === "." && /[a-z]/.test(text[position + host + 1] ?? ""))) host--;
  if (host === 0) return 0;
  position += host + 1;
  position += runLength(text, position, (character) => character >= "a" && character <= "z");
  if (text[position] === ":") {
    const port = runLength(text, position + 1, (character) => character >= "0" && character <= "9");
    if (port > 0) position += 1 + port;
  }
  if (position < text.length && "/#?".includes(text[position])) {
    position += runLength(
      text,
      position,
      (character) => isHostCharacter(character) || "$!?&/();,'\">^{}[]`".includes(character),
    );
  }
  return position - start;
}
