// The page names what it makes, in the form of the server. If an answer is lost, it can then ask whether that is there.

const signs = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";

const randomBytes = (count: number) => [...crypto.getRandomValues(new Uint8Array(count))];

export const newRevisionId = () =>
  randomBytes(26)
    .map((byte) => signs[byte % signs.length])
    .join("");

/** A UUID of version 7: the time, then random bits. */
export function newNoteId(): string {
  const time = Date.now().toString(16).padStart(12, "0");
  const random = randomBytes(10);
  random[0] = 0x70 | ((random[0] ?? 0) & 0x0f);
  random[2] = 0x80 | ((random[2] ?? 0) & 0x3f);
  const digits = time + random.map((byte) => byte.toString(16).padStart(2, "0")).join("");
  return digits.replace(/^(.{8})(.{4})(.{4})(.{4})/, "$1-$2-$3-$4-");
}
