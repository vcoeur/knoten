import { useCallback, useEffect, useRef, useState } from "react";
import { useSearchParams } from "react-router";
import type { Page } from "../api/documents";
import { pageOf } from "./Pagination";

interface Found<Answer> {
  /** What was asked for when this came. */
  key: string | null;
  answer: Answer | null;
  error: unknown;
}

/** Asks the server at the start, and again when `key` changes. The last answer stays until the next one is there. */
export function useAnswer<Answer>(key: string, ask: (signal: AbortSignal) => Promise<Answer>) {
  const [found, setFound] = useState<Found<Answer>>({ key: null, answer: null, error: null });
  const [attempt, setAttempt] = useState(0);
  const latest = useRef(ask);
  useEffect(() => {
    latest.current = ask;
  });
  // biome-ignore lint/correctness/useExhaustiveDependencies: attempt asks again
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    latest.current(signal).then(
      (answer) => signal.aborted || setFound({ key, answer, error: null }),
      (error) => signal.aborted || setFound((before) => ({ ...before, key, error })),
    );
    return () => controller.abort();
  }, [key, attempt]);
  const askAgain = useCallback(() => setAttempt((count) => count + 1), []);
  return { answer: found.answer, error: found.error, isCurrent: found.key === key, askAgain };
}

/** Asks again some time after each answer, but only while the user can see the page, and at once when it is seen again. */
export function useRenewal({ answer, error, askAgain }: ReturnType<typeof useAnswer>, pause: number): void {
  useEffect(() => {
    if (answer === null && error === null) return; // The first answer is still to come.
    let timer: ReturnType<typeof setTimeout> | undefined;
    const plan = () => {
      if (!document.hidden) timer = setTimeout(askAgain, pause);
    };
    const onChange = () => {
      clearTimeout(timer);
      if (!document.hidden) askAgain();
    };
    plan();
    document.addEventListener("visibilitychange", onChange);
    return () => {
      clearTimeout(timer);
      document.removeEventListener("visibilitychange", onChange);
    };
  }, [answer, error, askAgain, pause]);
}

const pageSize = 50;

/** Shows one page of a list. Its number is in the address. */
export function useListPage<Item>(ask: (offset: number, limit: number) => Promise<Page<Item>>) {
  const [parameters, setParameters] = useSearchParams();
  const page = pageOf(parameters);
  const list = useAnswer(String(page), () => ask((page - 1) * pageSize, pageSize));
  const { answer, isCurrent } = list;
  // The last entry of the last page can go away.
  const lastPage = answer && Math.max(1, Math.ceil(answer.total / pageSize));
  const isPastEnd = isCurrent && lastPage !== null && page > lastPage;
  useEffect(() => {
    if (!isPastEnd) return;
    const toLastPage = (before: URLSearchParams) => {
      const next = new URLSearchParams(before);
      next.set("page", String(lastPage));
      return next;
    };
    setParameters(toLastPage, { replace: true });
  }, [isPastEnd, lastPage, setParameters]);
  return { ...list, pageSize };
}
