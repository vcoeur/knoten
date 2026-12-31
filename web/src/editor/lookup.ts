export type Answer<Value> =
  { state: "waiting" } | { state: "found"; value: Value } | { state: "missing" } | { state: "failed" };

interface Known<Value> {
  answer: Answer<Value>;
  at: number;
  isAsked: boolean;
}

const mostAtOnce = 4;
/** A note that is missing may have been created since, and a server that failed may be back. */
const askAgainAfter = 30_000;

/**
 * Asks the server about links or attachments: each one once, a few at a time, the last wanted first, because that is what
 * the reader sees now. `changed` is called once for all answers that arrive together.
 */
export class Lookup<Value> {
  private known = new Map<string, Known<Value>>();
  private queue: string[] = [];
  private running = 0;
  private timer: ReturnType<typeof setTimeout> | undefined;
  private isStopped = false;

  constructor(
    /** With `mustAsk`, an answer that is known from before is not enough. */
    private readonly ask: (key: string, mustAsk?: boolean) => Promise<Value | null>,
    private readonly changed: () => void,
  ) {}

  /** Returns what is known now, and asks if that is nothing or old. */
  get(key: string): Answer<Value> {
    let entry = this.known.get(key);
    if (!entry) {
      entry = { answer: { state: "waiting" }, at: 0, isAsked: false };
      this.known.set(key, entry);
    }
    const isFinal = entry.answer.state === "found" || Date.now() - entry.at < askAgainAfter;
    if (!entry.isAsked && !isFinal) {
      entry.isAsked = true;
      this.queue.push(key);
      this.askNext();
    }
    return entry.answer;
  }

  /** Returns what is known without asking. */
  peek(key: string): Answer<Value> {
    return this.known.get(key)?.answer ?? { state: "waiting" };
  }

  /** Asks now, even if an answer is known, and passes on a failure. */
  async refresh(key: string): Promise<Value | null> {
    const value = await this.ask(key, true);
    this.store(key, value ? { state: "found", value } : { state: "missing" });
    return value;
  }

  stop() {
    this.isStopped = true;
    this.queue = [];
    clearTimeout(this.timer);
  }

  private store(key: string, answer: Answer<Value>) {
    this.known.set(key, { answer, at: Date.now(), isAsked: false });
    if (this.isStopped) return;
    this.timer ??= setTimeout(() => {
      this.timer = undefined;
      this.changed();
    }, 20);
  }

  private askNext() {
    while (this.running < mostAtOnce && this.queue.length > 0) {
      const key = this.queue.pop() as string;
      this.running++;
      Promise.resolve()
        .then(() => this.ask(key))
        .then(
          (value): Answer<Value> => (value ? { state: "found", value } : { state: "missing" }),
          (): Answer<Value> => ({ state: "failed" }),
        )
        .then((answer) => {
          this.running--;
          this.store(key, answer);
          this.askNext();
        });
    }
  }
}
