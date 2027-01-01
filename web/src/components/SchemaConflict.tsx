import { useId, useState } from "react";
import { ApiError, api } from "../api/client";
import type { Schema } from "../api/documents";
import type { ShownConflict } from "../notes/conflicts";
import { useTexts } from "../preferences";
import { linesOf } from "../schema/describe";
import { differingEntries, type Entry, isOnlyIn, keyOf, withEntriesOf } from "../schema/rules";
import { readSchema } from "../schema/useSchema";
import { conflicts } from "../session";
import { Failure, Loading } from "./basics";
import { useShownName } from "./Name";
import { canBeSaved, SchemaFailure, SchemaPreview, useSchemaPreview } from "./SchemaPreview";
import { useAnswer } from "./useAnswer";
import { Choices, useWaiting } from "./Waiting";

/**
 * The conflict of two devices that have changed the schema. Another version of it cannot be used whole, because notes can have types that
 * it lacks, so the user takes over single entries.
 */
export function SchemaConflict({
  shown,
  onSettled,
  onFailure,
}: {
  shown: ShownConflict;
  onSettled: () => void;
  /** The conflict may be settled elsewhere. */
  onFailure: () => void;
}) {
  const texts = useTexts();
  const { revision } = shown.other;
  const { answer, error, askAgain } = useAnswer(revision, async (signal) => {
    const [now, other] = await Promise.all([readSchema({ signal }), api.schemaRevision(revision)]);
    return { now, other: other.schema };
  });
  const [failed, setFailed] = useState<{ failure: unknown; step: "save" | "remove"; isSaved: boolean } | null>(null);
  /** Saves the schema if something is taken over, and then removes the other version. If only that fails, nothing differs any more. */
  const settle = async (now: Schema, next: Schema | null) => {
    setFailed(null);
    let step: "save" | "remove" = "save";
    try {
      if (next) {
        await api.saveSchema(now.revision, next);
        void readSchema().catch(() => {}); // Such as the bar, which can have a button more or less now.
      }
      step = "remove";
      await conflicts.keepCurrent(shown);
      onSettled();
    } catch (failure) {
      setFailed({ failure, step, isSaved: next !== null && step === "remove" });
      askAgain();
      onFailure();
    }
  };
  const isChanged = failed?.step === "save" && failed.failure instanceof ApiError && failed.failure.kind === "conflict";
  return (
    <>
      <p className="mb-2 text-sm">{texts.schemaConflict.help}</p>
      <p className="mb-4 text-sm text-muted-foreground">{texts.schemaConflict.renameHint}</p>
      {error !== null && <Failure error={error} onRetry={askAgain} />}
      {isChanged && (
        <p role="alert" className="notice">
          {texts.schemaConflict.changed}
        </p>
      )}
      {failed?.step === "remove" && (
        <p role="alert" className="notice">
          {failed.isSaved && texts.schemaConflict.saved} {texts.schemaConflict.notRemoved}
        </p>
      )}
      {failed && !isChanged && <SchemaFailure error={failed.failure} />}
      {!answer && error === null && <Loading />}
      {answer && <Entries now={answer.now} other={answer.other} onSettle={settle} onOutdated={askAgain} />}
    </>
  );
}

function Entries({
  now,
  other,
  onSettle,
  onOutdated,
}: {
  now: Schema;
  other: Schema;
  onSettle: (now: Schema, next: Schema | null) => Promise<void>;
  /** The schema has changed since it was read. */
  onOutdated: () => void;
}) {
  const texts = useTexts();
  const { isWaiting, run } = useWaiting();
  const [choices, setChoices] = useState<Record<string, boolean>>({});
  const entries = differingEntries(now, other);
  // What only the other version has contradicts nothing, so it would be a pity to lose it without a look.
  const isTaken = (entry: Entry) => choices[keyOf(entry)] ?? isOnlyIn(other, now, entry);
  const chosen = entries.filter(isTaken);
  const next = chosen.length > 0 ? withEntriesOf(now, other, chosen) : null;
  const preview = useSchemaPreview(next, now.revision, onOutdated);
  const takeAll = () => setChoices(Object.fromEntries(entries.map((entry) => [keyOf(entry), true])));
  return (
    <div className="max-w-4xl space-y-4">
      {entries.length === 0 && <p className="text-sm">{texts.schemaConflict.same}</p>}
      {entries.map((entry) => (
        <EntryVersions
          key={keyOf(entry)}
          entry={entry}
          now={now}
          other={other}
          isTaken={isTaken(entry)}
          isWaiting={isWaiting}
          onChoose={(isTaken) => setChoices({ ...choices, [keyOf(entry)]: isTaken })}
        />
      ))}
      <SchemaPreview preview={preview} />
      <Choices isWaiting={isWaiting}>
        <button
          type="button"
          className="button button-main"
          disabled={!canBeSaved(preview)}
          onClick={() => run(() => onSettle(now, next))}
        >
          {next ? texts.schemaConflict.save(chosen.length) : texts.schemaConflict.keepThis}
        </button>
        {entries.length > 1 && chosen.length < entries.length && (
          <button type="button" className="button button-plain" onClick={takeAll}>
            {texts.schemaConflict.takeAll}
          </button>
        )}
      </Choices>
    </div>
  );
}

function EntryVersions({
  entry,
  now,
  other,
  isTaken,
  isWaiting,
  onChoose,
}: {
  entry: Entry;
  now: Schema;
  other: Schema;
  isTaken: boolean;
  isWaiting: boolean;
  onChoose: (isTaken: boolean) => void;
}) {
  const texts = useTexts();
  const shownName = useShownName();
  const group = useId();
  const name = shownName(entry.name);
  const label = entry.entry === "today" ? texts.schema.today : texts.problems[entry.entry](name);
  const version = (schema: Schema, isOther: boolean) => {
    const lines = linesOf(texts, schema, entry);
    return (
      <label className="flex min-w-0 cursor-pointer gap-2 rounded border p-3 text-sm has-checked:border-blue-500 has-checked:bg-blue-50 dark:has-checked:bg-blue-950">
        <input
          type="radio"
          name={group}
          checked={isTaken === isOther}
          onChange={() => onChoose(isOther)}
          className="mt-0.5 shrink-0"
        />
        <span className="min-w-0 flex-1">
          <span className="block font-medium">
            {isOther ? texts.schemaConflict.takeOver : texts.schemaConflict.keep}
            <span className="font-normal text-muted-foreground">
              {` · ${isOther ? texts.schemaConflict.other : texts.schemaConflict.now}`}
            </span>
          </span>
          {lines.length === 0 && <i>{texts.schemaConflict.missing}</i>}
          {lines.map((line) => (
            <span key={line} dir="auto" className="block overflow-hidden font-mono text-xs wrap-anywhere">
              {line}
            </span>
          ))}
        </span>
      </label>
    );
  };
  return (
    <fieldset disabled={isWaiting} className="min-w-0">
      <legend className="mb-1 max-w-full overflow-hidden text-sm font-semibold wrap-anywhere">{label}</legend>
      <div className="grid gap-2 sm:grid-cols-2">
        {version(now, false)}
        {version(other, true)}
      </div>
    </fieldset>
  );
}
