const lockName = (tab: string) => `knoten-tab-${tab}`;

/** Names this browser tab. */
export const thisTab = crypto.getRandomValues(new Uint32Array(2)).join("-");

/** Holds a lock as long as this tab lives, so that other tabs do not take its unsaved text for one that was left behind. */
export function claimTab(): void {
  navigator.locks?.request(lockName(thisTab), () => new Promise(() => {}));
}

const heldLocks = async () => new Set((await navigator.locks?.query())?.held?.map((lock) => lock.name));

/** The tabs that are still open. */
export async function openTabs(): Promise<(tab: string) => boolean> {
  const held = await heldLocks();
  return (tab) => held.has(lockName(tab));
}

const longestWait = 2000;
const channel = new BroadcastChannel("knoten-logout");

type Question = "unsaved" | "forget";
interface Answer {
  answerTo: Question;
  tab: string;
  keys: string[];
}

/** Answers what other tabs ask before and after a logout. Each answer returns the keys of what is unsaved in this tab. */
export function answerOtherTabs(answers: Record<Question, () => Promise<string[]>>): void {
  channel.addEventListener("message", async ({ data }) => {
    if (data !== "unsaved" && data !== "forget") return;
    const question: Question = data;
    const keys = await answers[question]().catch(() => []);
    channel.postMessage({ answerTo: question, tab: lockName(thisTab), keys } satisfies Answer);
  });
}

/**
 * Asks all other tabs, and returns the keys that they name. One that sleeps does not answer in time: it gets the question as soon as
 * it wakes up. It has kept its text in the browser when it was hidden.
 */
async function askOtherTabs(question: Question): Promise<string[]> {
  const waiting = new Set([...(await heldLocks())].filter((name) => name?.startsWith(lockName(""))));
  waiting.delete(lockName(thisTab));
  const keys: string[] = [];
  await new Promise<void>((resolve) => {
    const end = () => {
      clearTimeout(timer);
      channel.removeEventListener("message", hear);
      resolve();
    };
    const hear = ({ data }: MessageEvent<Answer | Question>) => {
      if (typeof data === "string" || data.answerTo !== question) return;
      keys.push(...data.keys);
      waiting.delete(data.tab);
      if (waiting.size === 0) end();
    };
    const timer = setTimeout(end, longestWait);
    channel.addEventListener("message", hear);
    channel.postMessage(question); // Also if no tab holds a lock: the browser may have none.
    if (waiting.size === 0) end();
  });
  return keys;
}

/** What is unsaved in the other tabs, also if the browser could not keep it. */
export const unsavedInOtherTabs = () => askOtherTabs("unsaved");

/** Tells the other tabs that the login has ended, and waits until each has forgotten its texts. */
export async function logOutOtherTabs(): Promise<void> {
  await askOtherTabs("forget");
}
