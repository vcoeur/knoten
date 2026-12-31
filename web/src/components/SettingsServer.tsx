import { type ReactNode, useEffect, useRef, useState } from "react";
import { Link } from "react-router";
import { api } from "../api/client";
import type { Health, Limits } from "../api/documents";
import { showSize } from "../noteFiles";
import { usePreferences, useTexts } from "../preferences";
import { Failure, Loading, Rich } from "./basics";
import { Name } from "./Name";
import { useAnswer } from "./useAnswer";

export function Facts({ facts }: { facts: [name: string, value: ReactNode][] }) {
  return (
    <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1 text-sm">
      {facts.map(([name, value]) => (
        <div key={name} className="contents">
          <dt className="text-muted-foreground">{name}</dt>
          <dd className="overflow-hidden break-words">{value}</dd>
        </div>
      ))}
    </dl>
  );
}

export function ServerStatus() {
  const texts = useTexts();
  const { language } = usePreferences();
  const { answer, error, askAgain } = useAnswer("", async () => {
    const [status, limits] = await Promise.all([api.status(), api.limits()]);
    return { status, limits };
  });
  if (error !== null) return <Failure error={error} onRetry={askAgain} />;
  if (!answer) return <Loading />;
  const { status, limits } = answer;
  const count = (number: number, address: string) => (
    <Link to={address} className="link">
      {number.toLocaleString(language)}
    </Link>
  );
  const showLimit = (name: keyof Limits) =>
    name.endsWith("_bytes") ? showSize(limits[name], language) : limits[name].toLocaleString(language);
  const names = Object.keys(texts.settings.limitNames) as (keyof Limits)[];
  return (
    <>
      <Facts
        facts={[
          [texts.settings.database, <Name key="path" name={status.database} />],
          [texts.settings.encrypted, status.encrypted ? texts.common.yes : texts.common.no],
          [texts.settings.noteCount, count(status.notes, "/notes")],
          [texts.settings.inboxCount, count(status.inbox, "/inbox")],
          [texts.settings.trashCount, count(status.trash, "/trash")],
        ]}
      />
      <details className="mt-3">
        <summary className="cursor-pointer text-sm font-medium">{texts.settings.limits}</summary>
        <div className="mt-2">
          <Facts facts={names.map((name) => [texts.settings.limitNames[name], showLimit(name)])} />
        </div>
      </details>
    </>
  );
}

const mostProblems = 100;

/** Lets the server read everything. Leaving the page stops it. */
export function Check() {
  const texts = useTexts();
  const running = useRef<AbortController | null>(null);
  const [isRunning, setIsRunning] = useState(false);
  const [health, setHealth] = useState<Health | null>(null);
  const [error, setError] = useState<unknown>(null);
  useEffect(() => () => running.current?.abort(), []);

  const run = async () => {
    const controller = new AbortController();
    running.current = controller;
    setIsRunning(true);
    setHealth(null);
    setError(null);
    try {
      setHealth(await api.check(controller.signal));
    } catch (failure) {
      if (!controller.signal.aborted) setError(failure);
    }
    setIsRunning(false);
  };

  return (
    <>
      <p className="mb-2 text-sm text-muted-foreground">{texts.settings.checkHelp}</p>
      <div className="mb-2 flex items-center gap-3">
        <button type="button" className="button button-plain" disabled={isRunning} onClick={run}>
          {texts.settings.runCheck}
        </button>
        {isRunning && (
          <button type="button" className="button button-plain" onClick={() => running.current?.abort()}>
            {texts.common.cancel}
          </button>
        )}
        <p role="status" className="text-sm">
          {isRunning && texts.settings.checking}
          {health?.ok && texts.settings.healthy}
        </p>
      </div>
      {error !== null && <Failure error={error} onRetry={run} />}
      {health && !health.ok && <Problems health={health} />}
    </>
  );
}

function Problems({ health }: { health: Health }) {
  const texts = useTexts();
  const shown = health.data.slice(0, mostProblems);
  return (
    <div role="alert" className="notice-bad">
      <p>{texts.settings.problems(health.total)}</p>
      <ul className="list-disc space-y-1 pl-5">
        {shown.map(({ note_id, detail, repairable }, position) => (
          // biome-ignore lint/suspicious/noArrayIndexKey: the problems never change their order
          <li key={position} className="break-words">
            <Name name={detail} className="inline-block max-w-full overflow-hidden align-bottom" />{" "}
            {note_id && (
              <Link to={`/notes/${note_id}`} className="link">
                {texts.common.open}
              </Link>
            )}{" "}
            {repairable && <Rich text={texts.settings.repairable} />}
          </li>
        ))}
      </ul>
      {health.total > shown.length && <Rich text={texts.settings.moreProblems(health.total - shown.length)} />}
    </div>
  );
}
