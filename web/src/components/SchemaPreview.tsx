import { useEffect, useRef, useState } from "react";
import { Link } from "react-router";
import { api } from "../api/client";
import type { Misfit, Schema, SchemaCheck } from "../api/documents";
import { describeFailure, problemsIn } from "../failures";
import { useTexts } from "../preferences";
import { readSchema } from "../schema/useSchema";
import { Failure, Rich } from "./basics";
import { useSettled } from "./Differences";
import { KindBadge } from "./kinds";
import { Name } from "./Name";
import { ProblemList } from "./Problems";
import { useAnswer } from "./useAnswer";

const misfitsAtOnce = 20;

/** What the server says of a changed schema before it is saved. */
export interface Preview {
  schema: Schema | null;
  check: SchemaCheck | null;
  error: unknown;
  isAsking: boolean;
  askAgain: () => void;
}

/**
 * Asks what a schema would do, once the user pauses. Null stands for a schema that needs no question.
 *
 * @param from is the revision that the change starts from. The server compares with the schema of now, so if that is another one,
 * the problems can be about what someone else has changed.
 * @param onOutdated takes the schema of now in that case, in place of the problems.
 */
export function useSchemaPreview(schema: Schema | null, from: string, onOutdated: (now: Schema) => void): Preview {
  const wanted = schema ? JSON.stringify({ from, schema }) : "";
  const key = useSettled(wanted);
  const found = useAnswer(key, async (signal) => {
    if (key === "") return null;
    const asked = JSON.parse(key) as { from: string; schema: Schema };
    const check = await api.checkSchema(asked.schema, 0, misfitsAtOnce, signal);
    const now = check.problems.length > 0 ? await readSchema({ signal }).catch(() => null) : null;
    return { check, newer: now?.revision === asked.from ? null : now };
  });
  const isCurrent = found.isCurrent && key === wanted;
  const newer = isCurrent && found.error === null ? (found.answer?.newer ?? null) : null;
  const latest = useRef(onOutdated);
  useEffect(() => {
    latest.current = onOutdated;
  });
  useEffect(() => {
    if (newer) latest.current(newer);
  }, [newer]);
  return {
    schema,
    check: isCurrent && found.error === null && !newer ? (found.answer?.check ?? null) : null,
    error: isCurrent ? found.error : null,
    isAsking: schema !== null && (!isCurrent || newer !== null),
    askAgain: found.askAgain,
  };
}

/** The user has seen what the change does. If that cannot be found out, the server still refuses what is wrong. */
export const canBeSaved = ({ schema, check, error }: Preview) =>
  schema === null || check?.problems.length === 0 || error !== null;

/** Says what is wrong with a changed schema, and which notes would get a problem. */
export function SchemaPreview({ preview }: { preview: Preview }) {
  const texts = useTexts();
  const { schema, check, error, isAsking, askAgain } = preview;
  return (
    <>
      <p role="status" className="text-sm text-muted-foreground">
        {isAsking && texts.schema.checking}
        {check?.problems.length === 0 && check.total === 0 && texts.schema.noMisfits}
      </p>
      {error !== null && <Failure error={error} onRetry={askAgain} />}
      {check && check.problems.length > 0 && (
        <div role="alert" className="notice-bad">
          <p>{texts.schema.cannotBeSaved}</p>
          <ProblemList problems={check.problems} more={check.more_problems} isOfSchema />
        </div>
      )}
      {schema && check && check.total > 0 && (
        <NewMisfits key={JSON.stringify(check)} schema={schema} first={check.data} total={check.total} />
      )}
    </>
  );
}

function NewMisfits({ schema, first, total }: { schema: Schema; first: Misfit[]; total: number }) {
  const texts = useTexts();
  const [misfits, setMisfits] = useState(first);
  const [error, setError] = useState<unknown>(null);
  const [isAsking, setIsAsking] = useState(false);
  const showMore = async () => {
    setIsAsking(true);
    setError(null);
    try {
      const { data } = await api.checkSchema(schema, misfits.length, misfitsAtOnce);
      const known = new Set(misfits.map(({ id }) => id));
      setMisfits([...misfits, ...data.filter(({ id }) => !known.has(id))]);
    } catch (failure) {
      setError(failure);
    }
    setIsAsking(false);
  };
  return (
    <div className="notice">
      <p role="status">{texts.schema.misfits(total)}</p>
      <details>
        <summary className="cursor-pointer font-medium">{texts.schema.showMisfits}</summary>
        <ul className="mt-2 max-h-60 space-y-2 overflow-y-auto">
          {misfits.map((note) => (
            <li key={note.id}>
              <span className="flex min-w-0 items-center gap-2">
                {/* In another tab, because what is typed here is not saved. */}
                <Link to={`/notes/${note.id}`} target="_blank" className="link min-w-0 truncate font-medium">
                  <Name name={note.title} />
                </Link>
                <KindBadge kind={note.kind} />
              </span>
              <ProblemList problems={note.problems} more={note.more_problems} schema={schema} />
            </li>
          ))}
        </ul>
        {error !== null && <Failure error={error} />}
        {misfits.length < total && (
          <button type="button" className="button button-plain mt-2" disabled={isAsking} onClick={showMore}>
            {texts.common.more}
          </button>
        )}
      </details>
    </div>
  );
}

/** Why a schema was not saved. What is wrong is about entries of the schema, not about a note. */
export function SchemaFailure({ error }: { error: unknown }) {
  const texts = useTexts();
  const problems = problemsIn(error);
  return (
    <div role="alert" className="notice-bad">
      {problems.length === 0 ? <Rich text={describeFailure(texts, error)} /> : <p>{texts.schema.cannotBeSaved}</p>}
      {problems.length > 0 && <ProblemList problems={problems} isOfSchema />}
    </div>
  );
}
