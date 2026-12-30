import { syntaxTree } from "@codemirror/language";
import type { EditorState, Extension, Range as Placed } from "@codemirror/state";
import {
  Decoration,
  type DecorationSet,
  type EditorView,
  ViewPlugin,
  type ViewUpdate,
  WidgetType,
} from "@codemirror/view";
import type { SyntaxNodeRef } from "@lezer/common";
import { blockAt, blocks } from "./blocks";
import { lookFacet } from "./host";
import { clicks, imageAddress, type LinkAttributes, linkAttributes } from "./links";
import { answersArrived, lookups } from "./lookups";
import { isLeaf } from "./markdown";
import { pictureElement } from "./picture";
import { type Piece, readPieces } from "./pieces";
import { isRevealed, revealField } from "./reveal";

const hidden = Decoration.replace({});

class Bullet extends WidgetType {
  eq() {
    return true;
  }
  toDOM() {
    const sign = document.createElement("span");
    sign.className = "cm-bullet";
    sign.textContent = "•";
    return sign;
  }
}
const bullet = Decoration.replace({ widget: new Bullet() });

class Rule extends WidgetType {
  eq() {
    return true;
  }
  toDOM() {
    const rule = document.createElement("span");
    rule.className = "cm-rule";
    return rule;
  }
  ignoreEvent() {
    return false;
  }
}
const rule = Decoration.replace({ widget: new Rule() });

class TaskBox extends WidgetType {
  constructor(
    readonly isDone: boolean,
    readonly isFixed: boolean,
    readonly label: string,
  ) {
    super();
  }
  eq(other: TaskBox) {
    return other.isDone === this.isDone && other.isFixed === this.isFixed && other.label === this.label;
  }
  toDOM(view: EditorView) {
    const box = document.createElement("input");
    box.type = "checkbox";
    box.className = "cm-task";
    box.checked = this.isDone;
    box.disabled = this.isFixed;
    box.setAttribute("aria-label", this.label);
    box.addEventListener("mousedown", (event) => event.preventDefault());
    box.addEventListener("click", (event) => {
      event.preventDefault(); // The text decides what the box shows.
      const from = view.posAtDOM(box) + 1; // Behind the bracket.
      if (view.state.readOnly) return;
      view.dispatch({ changes: { from, to: from + 1, insert: this.isDone ? " " : "x" }, userEvent: "input.task" });
    });
    return box;
  }
}

class Picture extends WidgetType {
  constructor(
    readonly address: string,
    readonly alt: string,
    readonly link: LinkAttributes,
  ) {
    super();
  }
  eq(other: Picture) {
    return other.address === this.address && other.alt === this.alt && other.link.title === this.link.title;
  }
  toDOM(view: EditorView) {
    return pictureElement(view, this.address, this.alt, this.link);
  }
  ignoreEvent() {
    return false; // A click puts the cursor there, and so shows the Markdown.
  }
}

const lineClasses: Record<string, string> = {
  ATXHeading1: "cm-h1",
  ATXHeading2: "cm-h2",
  ATXHeading3: "cm-h3",
  ATXHeading4: "cm-h4",
  ATXHeading5: "cm-h5",
  ATXHeading6: "cm-h6",
  SetextHeading1: "cm-h1",
  SetextHeading2: "cm-h2",
  FencedCode: "cm-code",
  CodeBlock: "cm-code",
  HTMLBlock: "cm-html-block",
  CommentBlock: "cm-html-block",
  ProcessingInstructionBlock: "cm-html-block",
  LinkReference: "cm-dim",
  Table: "cm-table-source",
};

interface LineLook {
  classes: string[];
  quotes: number;
  lists: number;
}

/** Builds the look of what is visible. */
class Builder {
  private readonly parts: Placed<Decoration>[] = [];
  private readonly lines = new Map<number, LineLook>();
  private readonly state: EditorState;

  constructor(
    private readonly view: EditorView,
    private readonly from: number,
    private readonly to: number,
  ) {
    this.state = view.state;
  }

  build(): Placed<Decoration>[] {
    const { from, to } = this;
    syntaxTree(this.state).iterate({ from, to, enter: (node) => this.enter(node) });
    for (const [at, { classes, quotes, lists }] of this.lines) {
      const depth = [quotes > 0 && `--quotes: ${quotes}`, lists > 0 && `--lists: ${lists}`].filter(Boolean).join("; ");
      if (quotes > 0) classes.push("cm-quote");
      if (lists > 0) classes.push("cm-item");
      const attributes: Record<string, string> = depth ? { style: depth } : {};
      this.parts.push(Decoration.line({ class: classes.join(" "), attributes }).range(at));
    }
    return this.parts;
  }

  /** Changes the look of each visible line of a block. */
  private forLines(node: SyntaxNodeRef, change: (look: LineLook) => void): void {
    const { doc } = this.state;
    const end = Math.min(node.to, this.to);
    for (let position = Math.max(node.from, this.from); position <= end; ) {
      const line = doc.lineAt(position);
      let look = this.lines.get(line.from);
      if (!look) {
        look = { classes: [], quotes: 0, lists: 0 };
        this.lines.set(line.from, look);
      }
      change(look);
      position = line.to + 1;
    }
  }

  /** Line ends in between stay, as in a link with its title on the next line: a plugin may not hide them. */
  private hide(from: number, to: number): void {
    let start = from;
    for (const part of this.state.sliceDoc(from, to).split("\n")) {
      if (part !== "") this.parts.push(hidden.range(start, start + part.length));
      start += part.length + 1;
    }
  }

  private isInOneLine({ from, to }: Piece): boolean {
    return this.state.doc.lineAt(from).to >= to;
  }

  private enter(node: SyntaxNodeRef): boolean {
    const { name, from, to } = node;
    if (blockAt(this.state, from)) return false;
    if (name in lineClasses) this.forLines(node, (look) => look.classes.push(lineClasses[name]));
    if (isLeaf(node)) {
      if (name.includes("Heading")) this.readHeading(node);
      if (name === "Task") this.readTask(node);
      for (const mark of node.node.getChildren("QuoteMark")) this.hideMark(mark.from, mark.to);
      for (const piece of readPieces(node, this.state)) this.show(piece);
      return false;
    }
    switch (name) {
      case "Blockquote":
        this.forLines(node, (look) => look.quotes++);
        break;
      case "ListItem":
        this.forLines(node, (look) => look.lists++);
        this.readItem(node);
        break;
      case "QuoteMark":
        this.hideMark(from, to);
        break;
      case "HorizontalRule":
        if (!isRevealed(this.state, from, to)) this.parts.push(rule.range(from, to));
        break;
      case "FencedCode":
        if (!isRevealed(this.state, from, to)) {
          for (const mark of node.node.getChildren("CodeMark")) this.hide(mark.from, mark.to);
          for (const mark of node.node.getChildren("QuoteMark")) this.hideMark(mark.from, mark.to);
        }
        {
          const info = node.node.getChild("CodeInfo");
          if (info) this.parts.push(Decoration.mark({ class: "cm-dim" }).range(info.from, info.to));
        }
        return false;
    }
    return true;
  }

  /** Hides a sign and the space after it. */
  private hideMark(from: number, to: number): void {
    if (isRevealed(this.state, from, to)) return;
    this.hide(from, this.state.sliceDoc(to, to + 1) === " " ? to + 1 : to);
  }

  private readHeading(node: SyntaxNodeRef): void {
    if (isRevealed(this.state, node.from, node.to)) return;
    const [first, last] = node.node.getChildren("HeaderMark");
    if (!first) return;
    if (first.from > node.from) this.hide(first.from, first.to);
    else {
      const spaces = /^[ \t]*/.exec(this.state.sliceDoc(first.to, node.to)) as RegExpExecArray;
      this.hide(first.from, first.to + spaces[0].length);
    }
    if (last) {
      const before = /[ \t]*$/.exec(
        this.state.sliceDoc(Math.max(first.to, last.from - 100), last.from),
      ) as RegExpExecArray;
      this.hide(last.from - before[0].length, last.to);
    }
  }

  private readItem(node: SyntaxNodeRef): void {
    const mark = node.node.getChild("ListMark");
    if (!mark) return;
    if (mark.from >= this.from && mark.from <= this.to) {
      this.forLines(mark, (look) => {
        if (!look.classes.includes("cm-item-start")) look.classes.push("cm-item-start");
      });
    }
    if (isRevealed(this.state, mark.from, mark.to)) return;
    const line = this.state.doc.lineAt(mark.from);
    const isFirst = /^[ \t]*$/.test(line.text.slice(0, mark.from - line.from));
    if (isFirst) this.hide(line.from, mark.from); // The style of the line indents it.
    if (node.node.getChild("Task")) this.hideMark(mark.from, mark.to);
    else if (node.node.parent?.name === "BulletList") this.parts.push(bullet.range(mark.from, mark.to));
  }

  private readTask(node: SyntaxNodeRef): void {
    const mark = node.node.getChild("TaskMarker");
    if (!mark) return;
    const isDone = /x/i.test(this.state.sliceDoc(mark.from, mark.to));
    if (isDone)
      this.parts.push(Decoration.mark({ class: "cm-task-done" }).range(mark.to, Math.max(node.to, mark.to + 1)));
    if (isRevealed(this.state, mark.from, mark.to)) return;
    const box = new TaskBox(isDone, this.state.readOnly, this.state.facet(lookFacet).texts.task);
    this.parts.push(Decoration.replace({ widget: box }).range(mark.from, mark.to));
  }

  private show(piece: Piece): void {
    const { from, to } = piece;
    if (to < this.from || from > this.to) return;
    const isOpen = isRevealed(this.state, from, to);
    if (piece.kind === "style") {
      if (piece.style !== "plain") this.parts.push(Decoration.mark({ class: `cm-${piece.style}` }).range(from, to));
    } else {
      const link = linkAttributes(this.view, piece, !isOpen);
      const address =
        !isOpen && piece.kind === "image" && piece.target.kind === "attachment" && this.isInOneLine(piece)
          ? imageAddress(this.view, piece.target.hash, true)
          : null;
      if (address && piece.kind === "image") {
        const widget = new Picture(address, piece.alt, link);
        this.parts.push(Decoration.replace({ widget }).range(from, to));
        return;
      }
      this.parts.push(Decoration.mark({ attributes: link }).range(from, to));
    }
    if (!isOpen) for (const range of piece.hidden) this.hide(range.from, range.to);
  }
}

function decorate(view: EditorView): DecorationSet {
  const parts = view.visibleRanges.flatMap(({ from, to }) => new Builder(view, from, to).build());
  return Decoration.set(parts, true);
}

const inlineFormatting = ViewPlugin.fromClass(
  class {
    decorations: DecorationSet;

    constructor(view: EditorView) {
      this.decorations = decorate(view);
    }

    update(update: ViewUpdate) {
      const { startState, state } = update;
      const isOther =
        update.docChanged ||
        update.viewportChanged ||
        syntaxTree(startState) !== syntaxTree(state) ||
        startState.field(revealField) !== state.field(revealField) ||
        startState.facet(lookFacet) !== state.facet(lookFacet) ||
        startState.readOnly !== state.readOnly ||
        update.transactions.some((one) => one.effects.some((effect) => effect.is(answersArrived)));
      if (isOther) this.decorations = decorate(update.view);
    }
  },
  { decorations: (plugin) => plugin.decorations },
);

/** Shows Markdown formatted where the cursor is not. It only draws: nothing here changes the text, except a task box. */
export const formatting: Extension = [lookups, blocks, inlineFormatting, clicks];
