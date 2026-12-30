import { type FormEvent, type ReactNode, type RefObject, useCallback, useEffect, useRef, useState } from "react";
import { flushSync } from "react-dom";
import { api, everyPage } from "../api/client";
import type { Device, NewToken, PairingCode, Token } from "../api/documents";
import { endOfDay, fullDate, lastMoment, today } from "../dates";
import { usePreferences, useTexts } from "../preferences";
import { ConfirmButton, Failure, Loading, Rich, useFocusAfterAnswer, useFocusBack } from "./basics";
import { EndLogins } from "./EndLogins";
import { Name } from "./Name";
import { useAnswer } from "./useAnswer";

const entry = "flex flex-wrap items-center gap-x-3 gap-y-1 rounded border px-3 py-2 text-sm";

/**
 * Runs a change, and tells whether it worked. It then asks for the list again: also after a failure, because the change may
 * have worked. `changeEntry` is for the buttons of an entry, which can go away with the focus: the list gets it.
 */
function useChange(answer: unknown, askAgain: () => void) {
  const [failure, setFailure] = useState<unknown>(null);
  const list = useRef<HTMLUListElement>(null);
  const keepFocus = useFocusAfterAnswer(list, answer);
  const change = async (work: () => Promise<unknown>): Promise<boolean> => {
    setFailure(null);
    try {
      await work();
      return true;
    } catch (failure) {
      setFailure(failure);
      return false;
    } finally {
      askAgain();
    }
  };
  const changeEntry = async (work: () => Promise<unknown>) => {
    keepFocus();
    await change(work);
  };
  return { failure, list, change, changeEntry };
}

export function Logins() {
  const texts = useTexts();
  const { language } = usePreferences();
  const { answer, error, askAgain } = useAnswer("", () => everyPage(api.sessions));
  const { failure, list, changeEntry } = useChange(answer, askAgain);
  return (
    <>
      <p className="mb-2 text-sm text-muted-foreground">{texts.settings.sessionsHelp}</p>
      {failure !== null && <Failure error={failure} />}
      {error !== null && <Failure error={error} onRetry={askAgain} />}
      {!answer && error === null && <Loading />}
      <ul ref={list} tabIndex={-1} aria-label={texts.settings.sessions} className="mb-3 space-y-1 outline-none">
        {answer?.map((session) => (
          <li key={session.id} className={entry}>
            <span className="font-medium">
              {session.login === "password" ? texts.settings.byPassword : texts.settings.byLink}
            </span>
            {session.current && (
              <span className="font-medium text-blue-700 dark:text-blue-300">{texts.settings.thisOne}</span>
            )}
            <span className="text-muted-foreground">{texts.settings.since(fullDate(session.created, language))}</span>
            <span className="text-muted-foreground">{texts.settings.until(fullDate(session.expires, language))}</span>
            {!session.current && (
              <button
                type="button"
                className="button button-plain ml-auto"
                onClick={() => changeEntry(() => api.endSession(session.id))}
              >
                {texts.settings.end}
              </button>
            )}
          </li>
        ))}
      </ul>
      <div className="flex flex-wrap gap-2">
        <EndLogins />
        <EndLogins all />
      </div>
    </>
  );
}

export function Tokens() {
  const texts = useTexts();
  const { answer, error, askAgain } = useAnswer("", () => everyPage(api.tokens));
  const { failure, list, change, changeEntry } = useChange(answer, askAgain);
  const [created, setCreated] = useState<NewToken | null>(null);
  const nameField = useRef<HTMLInputElement>(null);
  const giveFocusBack = useFocusBack();
  const close = () => {
    setCreated(null);
    giveFocusBack(nameField);
  };
  return (
    <>
      <p className="mb-2 text-sm text-muted-foreground">{texts.settings.tokensHelp}</p>
      {failure !== null && <Failure error={failure} />}
      {error !== null && <Failure error={error} onRetry={askAgain} />}
      {!answer && error === null && <Loading />}
      {answer?.length === 0 && <p className="mb-2 text-sm">{texts.settings.noTokens}</p>}
      <ul ref={list} tabIndex={-1} aria-label={texts.settings.tokens} className="mb-3 space-y-1 outline-none">
        {answer?.map((token) => (
          <TokenEntry key={token.name} token={token} onRevoke={() => changeEntry(() => api.revokeToken(token.name))} />
        ))}
      </ul>
      {created && <CreatedToken key={created.name} created={created} onClose={close} />}
      <TokenForm
        nameField={nameField}
        onCreate={(token) =>
          change(async () => {
            setCreated(await api.createToken(token)); // An earlier one stays until then: it may not be copied yet.
          })
        }
      />
    </>
  );
}

function TokenEntry({ token, onRevoke }: { token: Token; onRevoke: () => Promise<void> }) {
  const texts = useTexts();
  const { language } = usePreferences();
  const { name, access, expires, revoked, last_used } = token;
  const isExpired = expires !== null && Date.parse(expires) <= Date.now();
  const end = expires && fullDate(lastMoment(expires), language);
  const accesses: Record<string, string> = texts.settings.accesses;
  return (
    <li className={`${entry} ${revoked || isExpired ? "text-muted-foreground" : ""}`}>
      <Name name={name} className="min-w-0 overflow-hidden font-mono font-medium break-all" />
      <span>{accesses[access] ?? access}</span>
      <span className="text-muted-foreground">
        {last_used ? texts.settings.lastUsed(fullDate(last_used, language)) : texts.settings.neverUsed}
      </span>
      <span className="text-muted-foreground">
        {revoked
          ? texts.settings.revoked(fullDate(revoked, language))
          : end === null
            ? texts.settings.noEnd
            : isExpired
              ? texts.settings.expired(end)
              : texts.settings.until(end)}
      </span>
      {!revoked && (
        <span className="ml-auto">
          <ConfirmButton
            label={texts.settings.revoke}
            title={texts.settings.revokeName(name)}
            question={texts.settings.revokeQuestion}
            onConfirm={onRevoke}
          />
        </span>
      )}
    </li>
  );
}

/** Shows a new token or pairing code under what `children` say about it. It is nowhere else: the server only has its hash. */
function NewSecret({ secret, onClose, children }: { secret: string; onClose: () => void; children: ReactNode }) {
  const texts = useTexts();
  const shown = useRef<HTMLElement>(null);
  const [isCopied, setIsCopied] = useState(false);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(secret);
      setIsCopied(true);
    } catch {
      // The browser refuses: the user can still copy what is selected now.
      if (shown.current) window.getSelection()?.selectAllChildren(shown.current);
    }
  };
  return (
    <div role="alert" className="notice space-y-2">
      {children}
      <code ref={shown} className="block font-mono break-all select-all">
        {secret}
      </code>
      <div className="flex gap-2">
        <button type="button" className="button button-main" onClick={copy}>
          {isCopied ? texts.common.copied : texts.common.copy}
        </button>
        <button type="button" className="button button-plain" onClick={onClose}>
          {texts.common.close}
        </button>
      </div>
    </div>
  );
}

function CreatedToken({ created, onClose }: { created: NewToken; onClose: () => void }) {
  const texts = useTexts();
  return (
    <NewSecret secret={created.token} onClose={onClose}>
      <p>
        <Name
          name={created.name}
          className="inline-block max-w-full overflow-hidden align-bottom font-mono font-medium break-all"
        />
        : {texts.settings.newToken}
      </p>
    </NewSecret>
  );
}

const levels = ["read", "append", "write"] as const;

function TokenForm({
  nameField,
  onCreate,
}: {
  nameField: RefObject<HTMLInputElement | null>;
  onCreate: (token: { name: string; access: string; expires?: string }) => Promise<boolean>;
}) {
  const texts = useTexts();
  const [name, setName] = useState("");
  const [access, setAccess] = useState<string>("read");
  const [lastDay, setLastDay] = useState("");
  const [isBusy, setIsBusy] = useState(false);
  const button = useRef<HTMLButtonElement>(null);
  const giveFocusBack = useFocusBack();
  const create = async (event: FormEvent) => {
    event.preventDefault();
    setIsBusy(true);
    const isCreated = await onCreate({ name, access, ...(lastDay && { expires: endOfDay(lastDay) }) });
    if (isCreated) setName((typed) => (typed === name ? "" : typed)); // Enter would ask for the same name again.
    setIsBusy(false);
    giveFocusBack(button);
  };
  return (
    <form onSubmit={create} className="flex flex-wrap items-end gap-3 text-sm">
      <label>
        {texts.settings.tokenName}
        <input
          ref={nameField}
          required
          value={name}
          onChange={(event) => setName(event.target.value)}
          autoComplete="off"
          spellCheck={false}
          className="field mt-1 block w-48"
        />
      </label>
      <label>
        {texts.settings.access}
        <select value={access} onChange={(event) => setAccess(event.target.value)} className="field mt-1 block">
          {levels.map((level) => (
            <option key={level} value={level}>
              {texts.settings.accesses[level]}
            </option>
          ))}
        </select>
      </label>
      <label>
        {texts.settings.expires}
        <input
          type="date"
          min={today()}
          max="9999-12-31"
          value={lastDay}
          onChange={(event) => setLastDay(event.target.value)}
          className="field mt-1 block"
        />
      </label>
      <button ref={button} type="submit" className="button button-main" disabled={isBusy}>
        {texts.settings.createToken}
      </button>
    </form>
  );
}

/** How long the server takes a pairing code, as the text beside the code says. */
const pairingCodeLifetime = 10 * 60_000;

export function Devices() {
  const texts = useTexts();
  const { language } = usePreferences();
  const { answer, error, askAgain } = useAnswer("", () => everyPage(api.devices));
  const { failure, list, change, changeEntry } = useChange(answer, askAgain);
  // The pairing code is only here, so it is gone when this part of the page is.
  const [code, setCode] = useState<PairingCode | null>(null);
  const [isBusy, setIsBusy] = useState(false);
  const addButton = useRef<HTMLButtonElement>(null);
  const giveFocusBack = useFocusBack();
  useEffect(() => {
    // A browser can keep a page that was left, and show it again as it was: the code is gone before the page is put aside.
    const forget = () => flushSync(() => setCode(null));
    const forgetIfKept = (event: PageTransitionEvent) => {
      if (event.persisted) forget();
    };
    window.addEventListener("pagehide", forget);
    window.addEventListener("pageshow", forgetIfKept);
    return () => {
      window.removeEventListener("pagehide", forget);
      window.removeEventListener("pageshow", forgetIfKept);
    };
  }, []);
  const add = async () => {
    setIsBusy(true);
    setCode(null); // The new code ends this one, also if its answer is lost.
    await change(async () => {
      setCode(await api.createPairingCode());
    });
    setIsBusy(false);
    giveFocusBack(addButton);
  };
  const close = useCallback(() => {
    setCode(null);
    askAgain(); // The device may be paired by now.
    giveFocusBack(addButton);
  }, [askAgain, giveFocusBack]);
  useEffect(() => {
    if (code === null) return;
    // The server no longer takes the code then. The end that it gave is not used: the clock of the browser can be wrong.
    const timer = setTimeout(close, pairingCodeLifetime);
    return () => clearTimeout(timer);
  }, [code, close]);
  return (
    <>
      <p className="mb-2 text-sm text-muted-foreground">
        <Rich text={texts.settings.devicesHelp} />
      </p>
      {failure !== null && <Failure error={failure} />}
      {error !== null && <Failure error={error} onRetry={askAgain} />}
      {!answer && error === null && <Loading />}
      {answer?.length === 0 && <p className="mb-2 text-sm">{texts.settings.noDevices}</p>}
      <ul ref={list} tabIndex={-1} aria-label={texts.settings.devices} className="mb-3 space-y-1 outline-none">
        {answer?.map((device) => (
          <DeviceEntry
            key={device.id}
            device={device}
            onRemove={() => changeEntry(() => api.removeDevice(device.id))}
          />
        ))}
      </ul>
      {code && (
        <NewSecret secret={code.code} onClose={close}>
          <p>{texts.settings.newPairingCode(fullDate(code.expires, language))}</p>
          <p>{texts.settings.pairingCodeWarning}</p>
          <p>
            <Rich text={texts.settings.pairingCodeUse} />
          </p>
        </NewSecret>
      )}
      <button ref={addButton} type="button" className="button button-main" disabled={isBusy} onClick={add}>
        {texts.settings.addDevice}
      </button>
    </>
  );
}

function DeviceEntry({ device, onRemove }: { device: Device; onRemove: () => Promise<void> }) {
  const texts = useTexts();
  const { language } = usePreferences();
  const { id, name, created, removed, last_used } = device;
  return (
    <li className={`${entry} ${removed ? "text-muted-foreground" : ""}`}>
      {/* In a box of its own, so that a name cannot pass for the state of its entry. */}
      <Name name={name} className="min-w-0 overflow-hidden rounded bg-foreground/10 px-1 font-medium wrap-anywhere" />
      <span className="font-mono text-xs text-muted-foreground">{id}</span>
      <span className="text-muted-foreground">{texts.settings.paired(fullDate(created, language))}</span>
      <span className="text-muted-foreground">
        {last_used ? texts.settings.lastUsed(fullDate(last_used, language)) : texts.settings.neverUsed}
      </span>
      {removed ? (
        <span>{texts.settings.deviceRemoved(fullDate(removed, language))}</span>
      ) : (
        <span className="ml-auto">
          <ConfirmButton
            label={texts.settings.removeDevice}
            title={texts.common.remove(name)}
            question={texts.settings.removeDeviceQuestion}
            onConfirm={onRemove}
          />
        </span>
      )}
    </li>
  );
}
