/** Holds the requests that need a login until the user has logged in again. The login form is shown while it is closed. */
class LoginGate {
  private opened: Promise<void> | null = null;
  private open = () => {};
  /** The user was logged in on this page before. */
  hasExpired = false;
  private readonly listeners = new Set<() => void>();

  get isClosed(): boolean {
    return this.opened !== null;
  }

  /** Shows the login, and waits for its end. */
  waitForLogin(hasExpired: boolean): Promise<void> {
    if (!this.opened) {
      this.hasExpired = hasExpired;
      this.opened = new Promise((resolve) => {
        this.open = resolve;
      });
      this.tell();
    }
    return this.opened;
  }

  loggedIn(): void {
    this.opened = null;
    this.open();
    this.tell();
  }

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  };

  private tell(): void {
    for (const listener of this.listeners) listener();
  }
}

export const loginGate = new LoginGate();
