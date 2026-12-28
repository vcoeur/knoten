/** Texts that make some Markdown readers take very long, as in `markdown_test.go` of the core. */

const repeated = (piece: string) => (size: number) => piece.repeat(Math.floor(size / piece.length));

const nested = (opening: string, closing: string) => (size: number) => {
  const depth = Math.floor(size / (opening.length + closing.length));
  return opening.repeat(depth) + closing.repeat(depth);
};

/** One text in front of many copies of another. */
const before = (first: (size: number) => string, piece: string) => (size: number) =>
  first(size / 2) + repeated(piece)(size / 2);

const growing = (piece: (length: number) => string) => (size: number) => {
  let text = "";
  for (let length = 1; text.length < size; length++) text += piece(length);
  return text;
};

export const hostileTexts: Record<string, (size: number) => string> = {
  "nested [ ]": nested("[", "]"),
  "nested [[ ]]": nested("[[", "]]"),
  "nested ](b)": nested("[", "](b)"),
  "nested ![ ](b)": nested("![", "](b)"),
  "[[ then one ]]": (size) => `${repeated("[[a")(size)}]]`,
  "[ then many ](": before(repeated("["), "]("),
  "nested *_": nested("*_", "_*"),
  "growing backticks": growing((length) => `${"`".repeat(length)}a`),
  "growing indent": growing((length) => `${"  ".repeat(length)}- a\n`),
  "deep list, blank": before((size) => `${repeated("- ")(size)}a\n`, "\n"),
  "deep list, lines": before((size) => `${repeated("- ")(Math.min(size, 2000))}a\n`, "a\n"),
  "deep quote, lines": before((size) => `${repeated("> ")(size)}a\n`, "> a\n"),
  "quoted lines": repeated(`${">".repeat(200)}a\n`),
  "definitions, used": (size) => `${repeated("[a]: b\n")(size / 2)}\n${repeated("[a]")(size / 2)}`,
  "definition, titles": repeated('[a]: b\n"x\n'),
  "long host": repeated(`http://${"a".repeat(260)} `),
  "long name": repeated(`[${"a".repeat(998)}]`),
  "spaces in a tag": (size) => `<a${" ".repeat(size)}`,
  "table of many columns": (size) => `${repeated("|a")(size / 2)}|\n${repeated("|-")(size / 2)}|\n`,
  "table of many rows": before(() => "|a|b|\n|-|-|\n", "|c|d|\n"),
};

for (const piece of [
  ..."[ [[ [[a [[a| ![[ ] ![ [a]( [a](b [a](< [a][ [a]: [a](b) < <!-- <? <![CDATA[ <ab: <a> </a <a/ > **a_ *a**b a* _ ` `a`` \\ \\` -\n # #a/ #a* #a |a ( é ~~ ~~a".split(
    " ",
  ),
  ...'[[a ]] ,[[a]] ,![a](,[a](b ",[a](b (,[a](b \'c" ,[a]: b\n,[a]: b (\n,[a\n,[a](\n,[[a\n,<a ,<a b=",<a b=\'c" ,<a\n,<!A ,<div>\n,> ,>\n,*a ,_a *,~~~\n,```a\n,- ,- a\n,1. ,* * *\n,+ +,# a\n,a\n===\n,a\n,a\n\n,\n, ,\t,\r,http://a. ,http://a.b/ ,www.a.,a@b.c ,#a ,# ,&amp;'.split(
    ",",
  ),
]) {
  hostileTexts[`repeated ${piece}`] = repeated(piece);
}
