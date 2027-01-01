import { useState } from "react";
import { Link, useSearchParams } from "react-router";
import { api } from "../api/client";
import type { Schema, SchemaRevision } from "../api/documents";
import { ConfirmButton, Failure, Loading, usePageTitle } from "../components/basics";
import { TextDifferences } from "../components/Differences";
import { useShownName } from "../components/Name";
import { describeAuthor, Revisions } from "../components/Revisions";
import { canBeSaved, SchemaFailure, SchemaPreview, useSchemaPreview } from "../components/SchemaPreview";
import { useAnswer } from "../components/useAnswer";
import { fullDate } from "../dates";
import { usePreferences, useTexts } from "../preferences";
import { schemaAsText } from "../schema/describe";
import { isSameSchema } from "../schema/rules";
import { readSchema } from "../schema/useSchema";

const views = ["changes", "toNow"] as const;
type View = (typeof views)[number];

const addressOf = (revision: string, view: View) => `?${new URLSearchParams({ revision, view })}`;

/** The versions of the schema. The chosen one is in the address. */
export function SchemaHistoryPage() {
  const texts = useTexts();
  const { language } = usePreferences();
  const [parameters] = useSearchParams();
  const chosen = parameters.get("revision");
  const view = views.find((name) => name === parameters.get("view")) ?? "changes";
  const [isDone, setIsDone] = useState(false);
  const [failed, setFailed] = useState<{ version: SchemaRevision; failure: unknown } | null>(null);
  const { answer, error, askAgain } = useAnswer("", async (signal) => {
    const [schema, revisions] = await Promise.all([readSchema({ signal }), api.schemaRevisions(0)]);
    return { schema, revisions };
  });
  usePageTitle(texts.schema.historyTitle);

  const takeBack = async (version: SchemaRevision, now: Schema) => {
    setIsDone(false);
    setFailed(null);
    try {
      await api.saveSchema(now.revision, version.schema);
      setIsDone(true);
    } catch (failure) {
      setFailed({ version, failure });
    }
    askAgain(); // After a failure too: the schema may have changed since this page was opened.
  };

  return (
    <>
      <div className="mb-3 flex flex-wrap items-center gap-x-3 gap-y-1">
        <h1 className="text-lg font-semibold">{texts.schema.historyTitle}</h1>
        <Link to="/schema" className="link text-sm">
          {texts.schema.back}
        </Link>
      </div>
      <p role="status" className="text-sm">
        {isDone && <span className="mb-3 block">{texts.schema.takenBack}</span>}
      </p>
      {error !== null && <Failure error={error} onRetry={askAgain} />}
      {failed && (
        <>
          <p className="mb-1 text-sm">
            {failed.version.parent === null
              ? texts.schema.takeBackFirstFailed
              : texts.schema.takeBackFailed(fullDate(failed.version.created, language))}
          </p>
          <SchemaFailure error={failed.failure} />
        </>
      )}
      {!answer && error === null && <Loading />}
      {answer && (
        <div className="flex flex-col gap-4 md:flex-row md:gap-6">
          <Revisions
            key={answer.schema.revision}
            ask={api.schemaRevisions}
            first={answer.revisions}
            current={answer.schema.revision}
            chosen={chosen}
            addressOf={(revision) => addressOf(revision, view)}
            hasTitles={false}
            nameOfFirst={texts.schema.firstVersion}
          />
          <div className="min-w-0 flex-1">
            {chosen ? (
              <Version
                key={chosen}
                revision={chosen}
                view={view}
                now={answer.schema}
                onTakeBack={takeBack}
                onOutdated={askAgain}
              />
            ) : (
              <p className="text-sm text-muted-foreground">{texts.history.choose}</p>
            )}
          </div>
        </div>
      )}
    </>
  );
}

function Version({
  revision,
  view,
  now,
  onTakeBack,
  onOutdated,
}: {
  revision: string;
  view: View;
  now: Schema;
  onTakeBack: (version: SchemaRevision, now: Schema) => Promise<void>;
  /** The schema has changed since it was read. */
  onOutdated: () => void;
}) {
  const texts = useTexts();
  const { language } = usePreferences();
  const shownName = useShownName();
  const { answer, error, askAgain } = useAnswer(revision, async () => {
    const version = await api.schemaRevision(revision);
    return { version, before: version.parent ? (await api.schemaRevision(version.parent)).schema : null };
  });
  if (error !== null) return <Failure error={error} onRetry={askAgain} />;
  if (!answer) return <Loading />;
  const { version, before } = answer;
  return (
    <>
      <h2 className="mb-2 overflow-hidden text-sm break-words">
        {version.parent === null
          ? texts.schema.firstVersion
          : `${fullDate(version.created, language)} · ${describeAuthor(version.author, texts, shownName)}`}
      </h2>
      <div className="mb-3 flex flex-wrap items-center gap-2">
        {views.map((name) => (
          <Link
            key={name}
            to={addressOf(revision, name)}
            replace
            aria-current={name === view ? "true" : undefined}
            className="button button-plain aria-[current]:border-blue-500 aria-[current]:text-blue-700 dark:aria-[current]:text-blue-300"
          >
            {texts.history[name]}
          </Link>
        ))}
      </div>
      <TakeBack version={version} now={now} onTakeBack={() => onTakeBack(version, now)} onOutdated={onOutdated} />
      {view === "changes" && (
        <TextDifferences
          before={before ? schemaAsText(texts, before) : ""}
          after={schemaAsText(texts, version.schema)}
        />
      )}
      {view === "toNow" && (
        <TextDifferences before={schemaAsText(texts, version.schema)} after={schemaAsText(texts, now)} />
      )}
    </>
  );
}

/** Says first what going back would do to the notes. */
function TakeBack({
  version: { revision, schema },
  now,
  onTakeBack,
  onOutdated,
}: {
  version: SchemaRevision;
  now: Schema;
  onTakeBack: () => Promise<void>;
  onOutdated: () => void;
}) {
  const texts = useTexts();
  const isOther = revision !== now.revision && !isSameSchema(schema, now);
  const preview = useSchemaPreview(isOther ? schema : null, now.revision, onOutdated);
  if (!isOther) return null;
  const isInUse = preview.check?.problems.some(({ reason }) => reason === "in_use");
  return (
    <div className="mb-3 space-y-2">
      <SchemaPreview preview={preview} />
      {isInUse && <p className="text-sm">{texts.schema.takeBackInUse}</p>}
      <ConfirmButton
        label={texts.history.takeBack}
        question={texts.schema.takeBackQuestion}
        disabled={!canBeSaved(preview)}
        onConfirm={onTakeBack}
        className="button button-main"
      />
    </div>
  );
}
