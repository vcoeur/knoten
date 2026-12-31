import { Link } from "react-router";
import { api } from "../api/client";
import type { SyncState, SyncWaiting } from "../api/documents";
import { timeOrDate } from "../dates";
import { type Language, usePreferences, useTexts } from "../preferences";
import type { Texts } from "../texts/en";
import { Failure, Loading, Rich } from "./basics";
import { Name, Sentence } from "./Name";
import { Facts } from "./SettingsServer";
import { useAnswer, useConnection, useRenewal } from "./useAnswer";

const pause = 10_000;
const mostShown = 20;

/** Tells how this database syncs with a server elsewhere, and what the user has to do. It changes nothing by itself. */
export function SyncWithServer() {
  const texts = useTexts();
  const found = useConnection();
  useRenewal(found, pause);
  const { answer, error, askAgain } = found;
  // A click may open the login, which the question itself never does.
  const tryAgain = () => void api.me().then(askAgain, askAgain);
  if (error !== null) return <Failure error={error} onRetry={tryAgain} />;
  if (!answer) return <Loading />;
  if (answer.state === "not_connected") {
    return (
      <p className="text-sm">
        <Rich text={texts.sync.notConnected} />
      </p>
    );
  }
  return (
    <>
      <Summary sync={answer} />
      {answer.notes_to_hide > 0 && (
        <p role="alert" className="notice-bad">
          {texts.sync.toHide(answer.notes_to_hide)}
        </p>
      )}
      <Lists sync={answer} />
      <Details sync={answer} />
    </>
  );
}

/** How many of these are notes and files, for a sentence. */
function countOf(waiting: SyncWaiting[], total: number): [notes: number, files: number, unlisted: number] {
  const files = waiting.filter(({ file }) => file !== null).length;
  return [waiting.length - files, files, total - waiting.length];
}

/** The state in a sentence, and what to do about it if that is known. */
export function describe({ sync: texts }: Texts, { state, error, waiting, more_waiting, need_owner }: SyncState) {
  const reason = texts.reasons[error ?? ""];
  switch (state) {
    case "works":
      return { text: texts.works };
    case "waits":
      return { text: texts.waits(...countOf(waiting, waiting.length + more_waiting)) };
    case "needs_owner": {
      const listed = waiting.filter((entry) => entry.needs_owner);
      return { text: texts.needsYou(...countOf(listed, need_owner)), style: "notice" };
    }
    case "failed":
      return { text: texts.failed, reason, style: "notice" };
    case "stopped":
      return { text: texts.stopped, reason, style: "notice-bad" };
    case "bad_connection":
      return { text: texts.badConnection, reason: texts.badConnectionHelp, style: "notice-bad" };
    default:
      return { text: texts.starting };
  }
}

/** When a sync has worked last, in a sentence. */
export function describeLast({ sync: texts }: Texts, language: Language, { state, last_success }: SyncState): string {
  const hasFailed = state === "failed" || state === "stopped";
  if (!last_success) return hasFailed ? texts.noneWorked : "";
  const date = timeOrDate(last_success, language);
  return hasFailed ? texts.lastThatWorked(date) : texts.last(date);
}

function Summary({ sync }: { sync: SyncState }) {
  const texts = useTexts();
  const { language } = usePreferences();
  const { text, reason, style = "mb-2 text-sm" } = describe(texts, sync);
  return (
    <div className={style}>
      {/* The time is outside: a screen reader would read it out each minute. */}
      <p>
        <span role="status">
          {text}
          {reason && (
            <>
              {" "}
              <Rich text={reason} />
            </>
          )}
        </span>{" "}
        {describeLast(texts, language, sync)}
      </p>
      {["failed", "stopped", "bad_connection"].includes(sync.state) && (
        <p className="mt-1 overflow-hidden text-xs wrap-anywhere">
          {texts.sync.message}: <Name name={sync.message} />
        </p>
      )}
    </div>
  );
}

function Lists({ sync: { waiting, problems, more_problems, more_waiting, need_owner } }: { sync: SyncState }) {
  const texts = useTexts();
  const forOwner = waiting.filter((entry) => entry.needs_owner);
  const forLater = waiting.filter((entry) => !entry.needs_owner);
  const unlistedForOwner = need_owner - forOwner.length;
  const isListed = (id: string, toServer: boolean) =>
    waiting.some((entry) => entry.id === id && entry.to_server === toServer);
  // A note of the lists above has its problem in the database too.
  const others = problems
    .filter(({ id, to_server }) => !isListed(id, to_server))
    .map((problem): SyncWaiting => ({ ...problem, file: null, error: null, needs_owner: false }));
  return (
    <>
      <List title={texts.sync.needYouList} entries={forOwner} unlisted={unlistedForOwner} />
      <List title={texts.sync.waitList} entries={forLater} unlisted={more_waiting - unlistedForOwner} />
      <List title={texts.sync.problemList} entries={others} unlisted={more_waiting > 0 ? 0 : more_problems} />
    </>
  );
}

function List({ title, entries, unlisted }: { title: string; entries: SyncWaiting[]; unlisted: number }) {
  const texts = useTexts();
  const more = Math.max(0, entries.length - mostShown) + unlisted;
  if (entries.length + more === 0) return null;
  return (
    <>
      <h3 className="mb-1 text-sm font-medium">{title}</h3>
      <ul aria-label={title} className="mb-3 space-y-1">
        {entries.slice(0, mostShown).map((entry) => (
          <Entry key={`${entry.id} ${entry.file} ${entry.to_server}`} entry={entry} />
        ))}
        {more > 0 && <li className="text-sm">{texts.sync.more(more)}</li>}
      </ul>
    </>
  );
}

function Entry({ entry: { id, file, to_server, error, message } }: { entry: SyncWaiting }) {
  const texts = useTexts();
  return (
    <li className="overflow-hidden rounded border px-3 py-2 text-sm wrap-anywhere">
      {id && <WaitingNote id={id} />}
      {file && <WaitingFile hash={file} />}{" "}
      <span className="text-muted-foreground">{to_server ? texts.sync.toServer : texts.sync.fromServer}</span>
      <p>
        {texts.sync.waitingReasons[error ?? ""]} <Name name={message} className="text-muted-foreground" />
      </p>
    </li>
  );
}

/** The state has only the id. A note that has not come yet is not here, and keeps it as its name. */
function WaitingNote({ id }: { id: string }) {
  const texts = useTexts();
  const title = useAnswer(id, async (signal) => (await api.read(id, signal)).summary.title).answer;
  if (title === null) return <Sentence text={texts.sync.note} name={id} />;
  return (
    <Link to={`/notes/${id}`} className="link">
      <Sentence text={texts.sync.note} name={title} />
    </Link>
  );
}

/** Leads to the notes that name the file: it has no page of its own. */
function WaitingFile({ hash }: { hash: string }) {
  const texts = useTexts();
  const file = useAnswer(hash, () => api.attachment(hash)).answer;
  return (
    <Link to={`/notes?q=${hash}`} className="link">
      <Sentence text={texts.sync.file} name={file?.name ?? hash} />
    </Link>
  );
}

function Details({ sync }: { sync: SyncState }) {
  const texts = useTexts();
  const { state, connection, notes_to_send, notes_to_receive, files_to_receive } = sync;
  if (!connection) return null;
  // The state is that of the last sync: a file can still be on its way in the next one, or stay away for ever.
  const isLeft = state === "works" && files_to_receive > 0;
  const toReceive = (
    <>
      {texts.sync.notesAndFiles(notes_to_receive, files_to_receive)}
      {isLeft && <span className="block text-xs text-muted-foreground">{texts.sync.notGiven(files_to_receive)}</span>}
    </>
  );
  return (
    <Facts
      facts={[
        [texts.sync.address, <Name key="address" name={connection.address} />],
        [texts.sync.device, <DeviceName key="device" name={connection.name} id={connection.device_id} />],
        [texts.sync.toSend, texts.notes(notes_to_send)],
        [texts.sync.toReceive, toReceive],
      ]}
    />
  );
}

function DeviceName({ name, id }: { name: string; id: string }) {
  return (
    <>
      <Name name={name} /> <span className="text-xs text-muted-foreground">{id}</span>
    </>
  );
}
