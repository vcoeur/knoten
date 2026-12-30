import { defineLanguageFacet, Language } from "@codemirror/language";
import type { Text } from "@codemirror/state";
import type { Input, SyntaxNodeRef, Tree } from "@lezer/common";
import {
  type BlockContext,
  type BlockParser,
  type Element,
  type Line,
  type MarkdownConfig,
  parser,
  Strikethrough,
  Table,
  TaskList,
} from "@lezer/markdown";
import { definitionName, type Found, readInline, readNoteLink } from "./inlineReader";

/** Takes [[links]] out of the text before the Markdown parser looks for emphasis and ordinary links in them. */
const noteLinks: MarkdownConfig = {
  defineNodes: ["NoteLink"],
  parseInline: [
    {
      name: "NoteLink",
      before: "Link",
      parse(context, _next, position) {
        const start = position - context.offset;
        if (context.text[start] !== "[" && !context.text.startsWith("![[", start)) return -1;
        const link = readNoteLink(context.text, start + (context.text[start] === "!" ? 1 : 0));
        return link ? context.addElement(context.elt("NoteLink", position, context.offset + link.to)) : -1;
      },
    },
  ],
};

const htmlBlocks: [start: RegExp, end: RegExp][] = [
  [/^<(?:script|pre|style|textarea)(?:\s|\/?>|$)/i, /<\/(?:script|pre|style|textarea)>/i],
  [/^<!--/, /-->/],
  [/^<\?/, /\?>/],
  [/^<![A-Z]/, />/],
  [/^<!\[CDATA\[/, /\]\]>/],
  [
    /^<\/? *(?:address|article|aside|base|basefont|blockquote|body|caption|center|col|colgroup|dd|details|dialog|dir|div|dl|dt|fieldset|figcaption|figure|footer|form|frame|frameset|h[1-6]|head|header|hr|html|iframe|legend|li|link|main|menu|menuitem|meta|nav|noframes|ol|optgroup|option|p|param|search|section|summary|table|tbody|td|tfoot|th|thead|title|tr|track|ul)(?: |\/?>|\r?$)/i,
    /^\s*$/,
  ],
  [
    // biome-ignore lint/suspicious/noControlCharactersInRegex: CommonMark names them.
    /^<(?:\/ *[a-z][a-z0-9-]*|[a-z][a-z0-9-]*(?:\s+[a-z_:][a-z0-9:._-]*(?:\s*=\s*(?:[^"'=<>`\x00-\x20]+|'[^']*'|"[^"]*"))?)*) *\/?> *\r?$/i,
    /^\s*$/,
  ],
];

/**
 * Replaces the parser of the library for HTML blocks, which does not know `<br/>` and does not see the end of a block when
 * the lines end with CR LF. The core does both.
 */
const htmlBlock: MarkdownConfig = {
  remove: ["HTMLBlock"],
  parseBlock: [
    {
      name: "NoteHTMLBlock",
      before: "SetextHeading",
      parse(context: BlockContext, line: Line) {
        if (line.next !== "<".charCodeAt(0)) return false;
        const firstLine = line.text.slice(line.pos);
        const end = htmlBlocks.find(([start]) => start.test(firstLine))?.[1];
        if (!end) return false;
        const from = context.lineStart + line.pos;
        const endsBeforeBlankLine = end.test("");
        const marks: Element[] = [];
        let isInside = true;
        while (!end.test(line.text.slice(line.basePos)) && context.nextLine()) {
          // The library keeps this number to itself. A smaller one means that the list or quote around has ended.
          isInside = (line as Line & { depth: number }).depth >= context.depth;
          if (!isInside) break;
          marks.push(...line.markers);
        }
        if (isInside && !endsBeforeBlankLine) context.nextLine();
        context.addElement(context.elt("HTMLBlock", from, context.prevLineEnd(), marks));
        return true;
      },
    },
  ],
};

/** The library needs a time that grows with the square of the length for some hostile paragraphs, so none may be longer. */
export const longestParagraph = 8_000;
/** The same number as in the core. Deeper lists and quotes are read as text. */
const mostOpenBlocks = 40;

const limits: MarkdownConfig = {
  parseBlock: [
    {
      name: "DeepText",
      before: "LinkReference",
      parse(context, line) {
        if (context.depth <= mostOpenBlocks || line.pos === line.text.length) return false;
        const from = context.lineStart + line.pos;
        context.nextLine();
        context.addElement(context.elt("Paragraph", from, Math.max(from, context.prevLineEnd())));
        return true;
      },
      endLeaf(_context, _line, leaf) {
        const isTable = leaf.parsers.some((leafParser) => "rows" in leafParser && leafParser.rows);
        return leaf.content.length > longestParagraph && !isTable;
      },
    },
  ],
};

const [tableBlock] = Table.parseBlock as [BlockParser];

/** The library misses a table if spaces follow its second line. */
const tables: MarkdownConfig = {
  defineNodes: Table.defineNodes,
  parseBlock: [
    {
      ...tableBlock,
      leaf(context, leaf) {
        const table = tableBlock.leaf?.(context, leaf) ?? null;
        if (table) {
          const nextLine = table.nextLine.bind(table);
          table.nextLine = (context, line, leaf) => nextLine(context, withoutSpacesAtEnd(line), leaf);
        }
        return table;
      },
      endLeaf(context, line, leaf) {
        const trimmed = Object.create(context, { peekLine: { value: () => context.peekLine().trimEnd() } });
        return tableBlock.endLeaf?.(trimmed, withoutSpacesAtEnd(line), leaf) ?? false;
      },
    },
  ],
};

const withoutSpacesAtEnd = (line: Line): Line => Object.create(line, { text: { value: line.text.trimEnd() } });

/** The library takes the CR of a CR LF for text. A space instead keeps every place the same. */
function withSpacesForCarriageReturns(input: Input): Input {
  const { length, lineChunks } = input;
  const read = (from: number, to: number) => {
    // One more, to see whether an LF follows.
    const text = input.read(from, Math.min(to + 1, length));
    return text.replace(/\r(?=\n)/g, " ").slice(0, to - from);
  };
  if (!lineChunks) {
    const text = read(0, length);
    return { length, lineChunks, chunk: (from) => text.slice(from), read: (from, to) => text.slice(from, to) };
  }
  const chunk = (from: number) => {
    const text = input.chunk(from);
    return text.includes("\r") ? read(from, from + text.length) : text;
  };
  return { length, lineChunks, chunk, read };
}

function parserWithLimits() {
  const limited = parser.configure([limits, tables, TaskList, Strikethrough, noteLinks, htmlBlock]);
  const parseInline = limited.parseInline.bind(limited);
  const createParse = limited.createParse.bind(limited);
  limited.createParse = (input, fragments, ranges) =>
    createParse(withSpacesForCarriageReturns(input), fragments, ranges);
  limited.parseInline = (text, offset) => (text.length > longestParagraph ? [] : parseInline(text, offset));
  return limited;
}

/** The parser gives headings, lists, emphasis and so on. Which links and tags there are is decided by `findInLeaf`. */
export const markdownLanguage = new Language(defineLanguageFacet(), parserWithLimits(), [], "markdown");

/** The blocks that hold text with links and tags. A table is an ordinary paragraph for the core. */
const leafName = /^(Paragraph|Task|Table|ATXHeading\d|SetextHeading\d)$/;

export function isLeaf(node: SyntaxNodeRef): boolean {
  return leafName.test(node.name);
}

/** Longer paragraphs are shown without links and tags: they would be read again at each key. */
export const longestLeaf = 50_000;

/** Finds the links, tags and bare addresses in one paragraph, heading, task or table, with their places in the note. */
export function findInLeaf(leaf: SyntaxNodeRef, doc: Text, isDefined: (name: string) => boolean): Found {
  const isHeading = leaf.name.includes("Heading") || isUnderlinedByListSign(leaf, doc);
  let from = leaf.from;
  let text = doc.sliceString(from, leaf.to);
  const quoteMarks = leaf.node.getChildren("QuoteMark");
  if (quoteMarks.length > 0) {
    const characters = text.split("");
    for (const mark of quoteMarks) characters.fill(" ", mark.from - from, mark.to - from);
    text = characters.join("");
  }
  if (leaf.name.startsWith("ATX")) {
    const signs = /^#+/.exec(text)?.[0].length ?? 0;
    from += signs;
    text = text.slice(signs);
  }
  text = text.replace(/(^|\n)[ \t]+/g, (spaces, start) => start + " ".repeat(spaces.length - start.length));
  const found = readInline(text, isDefined, !isHeading);
  for (const range of [...found.links, ...found.tags, ...found.addresses]) {
    range.from += from;
    range.to += from;
  }
  return found;
}

/** An empty list item under a line is an underline for CommonMark, which makes the line a heading. The library misses it. */
function isUnderlinedByListSign(leaf: SyntaxNodeRef, doc: Text): boolean {
  const next = leaf.node.nextSibling;
  if (next?.name !== "BulletList") return false;
  const line = doc.lineAt(next.from);
  return line.number === doc.lineAt(leaf.to).number + 1 && /^-\s*$/.test(doc.sliceString(next.from, line.to));
}

const definitionsOfTree = new WeakMap<Tree, (name: string) => boolean>();

/** Tells whether a note has a line `[name]: address`. They are only collected when the first name is asked for. */
export function definitionsOf(tree: Tree, doc: Text): (name: string) => boolean {
  let isDefined = definitionsOfTree.get(tree);
  if (!isDefined) {
    let names: Set<string> | null = null;
    isDefined = (name) => {
      names ??= collectDefinitions(tree, doc);
      return names.has(definitionName(name));
    };
    definitionsOfTree.set(tree, isDefined);
  }
  return isDefined;
}

const mostDefinitions = 2_000;

function collectDefinitions(tree: Tree, doc: Text): Set<string> {
  const names = new Set<string>();
  const text = doc.toString();
  let left = mostDefinitions;
  for (let end = text.indexOf("]:"); end >= 0 && left > 0; end = text.indexOf("]:", end + 1), left--) {
    let node = tree.resolveInner(end, 0);
    while (node.name !== "LinkReference" && node.parent) node = node.parent;
    const label = node.getChild("LinkLabel");
    if (label) names.add(definitionName(text.slice(label.from + 1, label.to - 1)));
  }
  return names;
}
