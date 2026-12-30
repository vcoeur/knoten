const attachment = /^attachment:([0-9a-f]{64})$/i;
const allowedProtocols = new Set(["http:", "https:", "mailto:"]);

export type Target = { kind: "attachment"; hash: string } | { kind: "web"; address: string };

/** Decides where an address in a note may lead. Everything that is not clearly harmless gives null and stays text. */
export function readAddress(written: string): Target | null {
  const text = (/^<.*>$/s.test(written) ? written.slice(1, -1) : written)
    .replace(/\\([!-/:-@[-`{-~])/g, "$1")
    .replace(/&amp;/g, "&");
  const hash = attachment.exec(text)?.[1];
  if (hash) return { kind: "attachment", hash: hash.toLowerCase() };
  const complete = /^www\./i.test(text) ? `http://${text}` : text;
  // The protocol must be there: an address inside this server would act with the session of the owner.
  if (!/^(?:https?:\/\/|mailto:)[^\s\p{Cc}]+$/iu.test(complete) || !URL.canParse(complete)) return null;
  const url = new URL(complete);
  return allowedProtocols.has(url.protocol) ? { kind: "web", address: url.href } : null;
}

export function openAddress(address: string) {
  const target = readAddress(address);
  if (target?.kind === "web") window.open(target.address, "_blank", "noopener,noreferrer");
}
