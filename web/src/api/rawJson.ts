const quote = 0x22;
const backslash = 0x5c;
const isSpace = (code: number) => code === 0x20 || code === 0x0a || code === 0x0d || code === 0x09;

function endOfString(text: string, start: number): number {
  let position = start + 1;
  while (text.charCodeAt(position) !== quote) {
    position += text.charCodeAt(position) === backslash ? 2 : 1;
    if (position >= text.length) throw new SyntaxError("a text in the JSON has no end");
  }
  return position + 1;
}

function endOfValue(text: string, start: number): number {
  let depth = 0;
  let position = start;
  while (position < text.length) {
    const character = text[position] as string;
    if (character === '"') {
      position = endOfString(text, position);
      continue;
    }
    if (depth === 0 && (character === "," || character === "}" || character === "]")) return position;
    if (character === "{" || character === "[") depth++;
    if (character === "}" || character === "]") depth--;
    position++;
  }
  return position;
}

/**
 * Splits a JSON object into its fields, with each value as it is written. JSON.parse would change numbers such as 1.50 or
 * 12345678901234567890, and nobody asked for that.
 */
export function rawFields(json: string): [name: string, value: string][] {
  const fields: [string, string][] = [];
  let position = json.indexOf("{") + 1;
  if (position === 0) throw new SyntaxError("the JSON is not an object");
  for (;;) {
    while (isSpace(json.charCodeAt(position)) || json[position] === ",") position++;
    if (json[position] === "}") return fields;
    if (json[position] !== '"') throw new SyntaxError("the JSON is not a correct object");
    const endOfName = endOfString(json, position);
    const name = JSON.parse(json.slice(position, endOfName)) as string;
    const start = json.indexOf(":", endOfName) + 1;
    const end = endOfValue(json, start);
    fields.push([name, json.slice(start, end).trim()]);
    position = end;
  }
}
