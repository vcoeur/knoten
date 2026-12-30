import { type FormEvent, useEffect, useState, useSyncExternalStore } from "react";
import { ApiError, api } from "../api/client";
import { loginGate } from "../api/loginGate";
import { useTexts } from "../preferences";
import { Dialog, Failure, Rich } from "./basics";

/** Shows the login over the page as long as a request waits for it. The page stays as it is. */
export function LoginWindow() {
  const isNeeded = useSyncExternalStore(loginGate.subscribe, () => loginGate.isClosed);
  return isNeeded && <LoginForm />;
}

function LoginForm() {
  const texts = useTexts();
  const [password, setPassword] = useState("");
  const [error, setError] = useState<unknown>(null);
  const [isBusy, setIsBusy] = useState(false);

  // The user may have used a login link in another tab.
  useEffect(() => {
    const look = async () => {
      if (await api.isLoggedIn().catch(() => false)) loginGate.loggedIn();
    };
    window.addEventListener("focus", look);
    return () => window.removeEventListener("focus", look);
  }, []);

  async function logIn(event: FormEvent) {
    event.preventDefault();
    setIsBusy(true);
    setError(null);
    try {
      await api.logIn(password);
      loginGate.loggedIn();
    } catch (failure) {
      setError(failure);
      setIsBusy(false);
    }
  }

  const isWrong = error instanceof ApiError && error.status === 401;
  return (
    <Dialog label={texts.login.title}>
      <h1 className="mb-4 flex items-center gap-2 text-xl font-bold">
        <img src="/static/icon.svg" alt="" className="h-7" />
        {texts.login.title}
      </h1>
      {loginGate.hasExpired && <p className="notice">{texts.login.expired}</p>}
      <form onSubmit={logIn} className="space-y-3">
        <input type="text" autoComplete="username" value="knoten" readOnly hidden />
        <label className="block text-sm font-medium">
          {texts.login.password}
          <input
            autoFocus
            type="password"
            autoComplete="current-password"
            required
            value={password}
            onChange={(event) => setPassword(event.target.value)}
            className="field mt-1 block w-full md:py-1.5"
          />
        </label>
        {isWrong && (
          <p role="alert" className="notice-bad">
            {texts.login.wrong}
          </p>
        )}
        {error !== null && !isWrong && <Failure error={error} />}
        <button type="submit" disabled={isBusy} className="button button-main w-full">
          {texts.login.submit}
        </button>
      </form>
      <h2 className="heading-small mt-6">{texts.login.withoutPassword}</h2>
      <p className="text-sm text-muted-foreground">
        <Rich text={texts.login.linkHelp} />
      </p>
      <p className="mt-2 text-sm text-muted-foreground">
        <Rich text={texts.login.passwordHelp} />
      </p>
    </Dialog>
  );
}
