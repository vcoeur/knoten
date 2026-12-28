import { Link, useSearchParams } from "react-router";
import { useTexts } from "../preferences";

/** The pages to offer: the first, the last, and those around the current one. Null stands for a gap. */
export function pageNumbers(page: number, pages: number): (number | null)[] {
  const near = Array.from({ length: 5 }, (_, position) => page - 2 + position);
  const numbers = [...new Set([1, ...near, pages])].filter((number) => number >= 1 && number <= pages);
  return numbers.flatMap((number, position) =>
    position > 0 && number > numbers[position - 1] + 1 ? [null, number] : [number],
  );
}

export const pageOf = (parameters: URLSearchParams) => Math.max(1, Math.floor(Number(parameters.get("page"))) || 1);

export function Pagination({ total, pageSize }: { total: number; pageSize: number }) {
  const texts = useTexts();
  const [parameters] = useSearchParams();
  const page = pageOf(parameters);
  const pages = Math.ceil(total / pageSize);
  if (pages <= 1) return null;
  const to = (number: number) => {
    const next = new URLSearchParams(parameters);
    next.set("page", String(number));
    return `?${next}`;
  };
  const usual = "rounded px-3 py-2 hover:bg-accent md:px-2.5 md:py-1";
  return (
    <nav
      aria-label={texts.list.pages}
      className="sticky bottom-0 mt-2 flex flex-wrap items-center justify-center gap-1 border-t bg-background/95 py-2 text-sm"
    >
      {page > 1 && (
        <Link to={to(page - 1)} className={usual}>
          {texts.list.previous}
        </Link>
      )}
      {pageNumbers(page, pages).map((number, position) =>
        number === null ? (
          // biome-ignore lint/suspicious/noArrayIndexKey: a gap has nothing else
          <span key={`gap${position}`} className="px-1 text-muted-foreground">
            …
          </span>
        ) : (
          <Link
            key={number}
            to={to(number)}
            aria-label={texts.list.page(number)}
            aria-current={number === page ? "page" : undefined}
            className={number === page ? "rounded bg-blue-600 px-3 py-2 text-white md:px-2.5 md:py-1" : usual}
          >
            {number}
          </Link>
        ),
      )}
      {page < pages && (
        <Link to={to(page + 1)} className={usual}>
          {texts.list.next}
        </Link>
      )}
    </nav>
  );
}
