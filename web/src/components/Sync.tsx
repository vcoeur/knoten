import { CloudAlert, CloudCheck, CloudUpload, type LucideIcon, RefreshCw } from "lucide-react";
import { useEffect, useState, useSyncExternalStore } from "react";
import { Link } from "react-router";
import { api, onNoteChange } from "../api/client";
import type { SyncState } from "../api/documents";
import { describeFailure } from "../failures";
import { usePreferences, useTexts } from "../preferences";
import { unsaved } from "../session";
import type { Texts } from "../texts/en";
import { Rich } from "./basics";
import { describe, describeLast } from "./SettingsSync";
import { useConnection, useRenewal } from "./useAnswer";

const usualPause = 30_000;
const pauseUntilSynced = 2_000;
const refusalIsShown = 30_000;

type Look = "synced" | "syncing" | "waiting" | "problem";

const icons: Record<Look, { Icon: LucideIcon; style: string }> = {
  synced: { Icon: CloudCheck, style: "text-emerald-700 dark:text-emerald-400" },
  syncing: { Icon: RefreshCw, style: "animate-spin motion-reduce:animate-none" },
  waiting: { Icon: CloudUpload, style: "" },
  problem: { Icon: CloudAlert, style: "text-amber-700 dark:text-amber-400" },
};

// A file that nobody has is to be received for ever, so files do not count here.
const isPending = (state: SyncState) => state.notes_to_send + state.notes_to_hide + state.notes_to_receive > 0;

/** Notes wait although the last sync has left nothing: they have come since, and the next sync is seconds away. */
const isSyncNear = (state: SyncState) => state.state === "works" && isPending(state);

function lookOf(state: SyncState): Look {
  if (state.syncing) return "syncing";
  if (["needs_owner", "failed", "stopped", "bad_connection"].includes(state.state)) return "problem";
  return state.state === "works" && !isPending(state) ? "synced" : "waiting";
}

function sentenceOf(texts: Texts, state: SyncState, look: Look, hasUnsaved: boolean): string {
  if (look === "syncing") return texts.sync.syncing;
  if (look === "synced" && hasUnsaved) return texts.sync.unsaved;
  if (look === "synced" && state.files_to_receive === 0) return texts.sync.allSynced;
  if (isSyncNear(state)) return texts.sync.pending;
  return describe(texts, state).text;
}

interface Shown {
  state: SyncState;
  look: Look;
  text: string;
}

export interface Sync {
  /** Null on a database without a server, and as long as nothing is known. */
  shown: Shown | null;
  error: unknown;
  /** A click waits for its answer. */
  isAsking: boolean;
  syncNow: () => void;
}

/** Why the last click has failed. The answers that come all the time say nothing of it, so it stays for a while beside them. */
function useRefusal() {
  const [refusal, setRefusal] = useState<unknown>(null);
  useEffect(() => {
    if (refusal === null) return;
    const timer = setTimeout(() => setRefusal(null), refusalIsShown);
    return () => clearTimeout(timer);
  }, [refusal]);
  return [refusal, setRefusal] as const;
}

/** Follows the sync with a server for all pages. It asks after each change of a note here, and often only until that is synced. */
export function useSync(): Sync {
  const texts = useTexts();
  const hasUnsaved = useSyncExternalStore(unsaved.subscribe, unsaved.isThere);
  const found = useConnection();
  const { answer, take, askAgain } = found;
  const [isAsking, setIsAsking] = useState(false);
  const [refusal, setRefusal] = useRefusal();
  const isConnected = answer !== null && answer.state !== "not_connected";
  const isWatched = answer !== null && (answer.syncing || isSyncNear(answer)) && found.error === null;
  useRenewal(found, answer && !isConnected ? null : isWatched ? pauseUntilSynced : usualPause);
  useEffect(() => (isConnected ? onNoteChange(askAgain) : undefined), [isConnected, askAgain]);

  const syncNow = async () => {
    if (isAsking) return;
    setIsAsking(true);
    setRefusal(null);
    try {
      take(await api.syncNow());
    } catch (error) {
      setRefusal(error);
    }
    setIsAsking(false);
  };

  const error = refusal ?? found.error;
  let shown: Shown | null = null;
  if (isConnected) {
    const look = isAsking ? "syncing" : error !== null ? "problem" : lookOf(answer);
    const isError = look === "problem" && error !== null;
    const text = isError ? describeFailure(texts, error) : sentenceOf(texts, answer, look, hasUnsaved);
    shown = { state: answer, look, text };
  }
  return { shown, error, isAsking, syncNow };
}

/**
 * What a screen reader reads out: how the sync goes that the user has asked for, until something else is true. Those that run by
 * themselves would disturb.
 */
function useReadOut({ shown, isAsking }: Sync): string {
  const [said, setSaid] = useState<Shown | null>(null);
  const isFollowed = isAsking || said?.look === "syncing";
  const next = isFollowed || said?.text === shown?.text ? shown : null;
  if (next?.text !== said?.text) setSaid(next);
  return next?.text ?? "";
}

/** The state of sync in the top bar. A click syncs at once. */
export function SyncButton({ sync }: { sync: Sync }) {
  const texts = useTexts();
  const readOut = useReadOut(sync);
  const { shown, syncNow } = sync;
  if (!shown) return null;
  const { Icon, style } = icons[shown.look];
  const label = `${shown.text} ${texts.sync.now}`;
  return (
    <>
      <button type="button" onClick={syncNow} title={label} aria-label={label} className="button-icon">
        <Icon size={18} className={style} />
      </button>
      <span role="status" className="sr-only">
        {readOut}
      </span>
    </>
  );
}

/** The state of sync in a sentence. */
export function SyncLine({ sync: { shown, error, syncNow } }: { sync: Sync }) {
  const texts = useTexts();
  const { language } = usePreferences();
  if (!shown) return null;
  const { state, look, text } = shown;
  const { Icon, style } = icons[look];
  return (
    <div className="mb-4 flex flex-wrap items-center gap-x-3 gap-y-2 rounded border px-3 py-2 text-sm">
      <Icon size={18} aria-hidden="true" className={`shrink-0 ${style}`} />
      <p className="min-w-0 flex-1 basis-48">
        <Rich text={text} /> <span className="text-muted-foreground">{describeLast(texts, language, state)}</span>{" "}
        {look === "problem" && error === null && (
          <Link to="/settings#sync" className="link">
            {texts.sync.details}
          </Link>
        )}
      </p>
      <button type="button" onClick={syncNow} className="button button-plain">
        {texts.sync.now}
      </button>
    </div>
  );
}
