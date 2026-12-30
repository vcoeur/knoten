/** Characters that cannot be seen, or that change the order of the others. LF is never inside a line. */
export const specialCharacters =
  // biome-ignore lint/suspicious/noControlCharactersInRegex: these are the characters to show.
  /[\u0000-\u0008\u000b-\u001f\u007f-\u009f\u00ad\u061c\u200b\u200e\u200f\u2028\u2029\u202a-\u202e\u2066-\u2069\ufeff\ufff9-\ufffc]/g;

/** What is shown in place of such a character. Unicode has a picture of each one below a space. */
export function signOf(character: string): string {
  const code = character.charCodeAt(0);
  return code < 0x20 ? String.fromCharCode(0x2400 + code) : "•";
}

/** A text from a note or from the server for everything outside of the lines: there no character may hide or turn others. */
export function withSigns(text: string): string {
  return text.replaceAll("\r\n", "\n").replace(specialCharacters, signOf);
}
