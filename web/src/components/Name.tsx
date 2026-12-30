import { shownName } from "../names";
import { useTexts } from "../preferences";
import { markMatches } from "../search";

export function Marked({ text, query }: { text: string; query: string }) {
  return markMatches(text, query).map(({ text, isMatch }, position) =>
    isMatch ? (
      // biome-ignore lint/suspicious/noArrayIndexKey: the parts never change their order
      <mark key={position} className="rounded bg-yellow-200 px-0.5 text-black dark:bg-yellow-800 dark:text-white">
        {text}
      </mark>
    ) : (
      text
    ),
  );
}

/**
 * A title or another name, which anyone can have chosen: it cannot turn around what stands beside it, and is never empty. Its box
 * must be cut (`truncate` or `overflow-hidden`), because signs that are piled up draw over everything above and below.
 */
export function Name({ name, query = "", className }: { name: string; query?: string; className?: string }) {
  const texts = useTexts();
  const shown = shownName(name, "");
  return (
    <bdi className={className}>
      {shown === "" ? <i>{texts.common.nothingVisible}</i> : <Marked text={shown} query={query} />}
    </bdi>
  );
}

const placeOfName = "\ufffc";

/** A sentence about a name. The name has a style of its own, so that no quotation mark in it can end it and fake a message. */
export function Sentence({ text, name }: { text: (name: string) => string; name: string }) {
  const [before, after] = text(placeOfName).split(placeOfName);
  return (
    <>
      {before}
      <Name
        name={name}
        className="inline-block max-w-full overflow-hidden rounded bg-foreground/10 px-1 align-bottom font-semibold wrap-anywhere"
      />
      {after}
    </>
  );
}

/** For what is only read out or shown by the browser itself. */
export function useShownName() {
  const { nothingVisible } = useTexts().common;
  return (name: string) => shownName(name, nothingVisible);
}
