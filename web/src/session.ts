import { api } from "./api/client";
import { loginGate } from "./api/loginGate";
import { writeOpenDrawing } from "./editor/openDrawing";
import { Capture } from "./notes/capture";
import { Conflicts } from "./notes/conflicts";
import { OpenNotes } from "./notes/openNotes";
import { answerOtherTabs, claimTab, logOutOtherTabs, openTabs, thisTab, unsavedInOtherTabs } from "./notes/tab";
import { browserStore } from "./notes/unsaved";
import { uploads } from "./notes/uploads";

// What this browser tab holds as long as it is open, whatever page it shows.

const store = browserStore();
export const openNotes = new OpenNotes(api, store, thisTab, openTabs);
export const conflicts = new Conflicts(api, (id) => openNotes.settle(id));
export const capture = new Capture(api, store, thisTab);

export function protectUnsavedText(): void {
  claimTab();
  answerOtherTabs({
    unsaved: async () => {
      await keepAll();
      return unsavedHere();
    },
    forget: async () => {
      await forgetOwn().finally(goToLogin);
      return [];
    },
  });
  document.addEventListener("visibilitychange", keepAll);
  window.addEventListener("pagehide", keepAll);
  window.addEventListener("beforeunload", (event) => {
    void keepAll(); // First, because a drawing that is open may only now become an unsaved text.
    if (unsavedHere().length === 0) return;
    event.preventDefault(); // The browser asks whether to leave.
  });
}

const betweenSigns = 60_000;
const newVisit = () => crypto.getRandomValues(new Uint32Array(2)).join("-");

/** Tells the server when this page comes and goes: `knoten open` ends after its last page has said goodbye. */
export function tellPresence(): void {
  let visit = newVisit();
  const sayHere = () => void api.pageIsHere(visit).catch(() => {}); // The next sign follows in a minute.
  sayHere();
  setInterval(sayHere, betweenSigns);
  loginGate.subscribe(() => {
    if (!loginGate.isClosed) sayHere();
  });
  document.addEventListener("visibilitychange", () => {
    if (!document.hidden) sayHere(); // The browser may have let the page sleep.
  });
  window.addEventListener("pagehide", () => api.pageIsGone(visit)); // Not earlier: the user can still decide to stay.
  window.addEventListener("pageshow", (event) => {
    if (!event.persisted) return;
    visit = newVisit(); // It comes back after its goodbye, which holds for the old name.
    sayHere();
  });
}

async function keepAll(): Promise<void> {
  writeOpenDrawing();
  await Promise.all([openNotes.keepAll(), capture.keep()]);
}

/** The keys of what this tab has not saved, also if the browser has refused to keep it. */
const unsavedHere = () => [...openNotes.unsavedKeys, ...(capture.isEmpty ? [] : [capture.key]), ...uploads.keys];

/** Tells the pages whether something in this tab is not saved. */
export const unsaved = {
  isThere: () => unsavedHere().length > 0,
  subscribe: (listener: () => void): (() => void) => {
    const ends = [openNotes, capture, uploads].map((part) => part.subscribe(listener));
    return () => {
      for (const end of ends) end();
    };
  },
};

/** Saves what can be saved, and names each text and upload that would be lost if the user logged out now. */
export async function findUnsaved(): Promise<string[]> {
  await openNotes.saveAll();
  await capture.keep();
  const elsewhere = await unsavedInOtherTabs(); // Before the store is read, because they write to it first.
  const kept = (await store.all()).map(({ key }) => key);
  return [...new Set([...kept, ...elsewhere, ...unsavedHere()])];
}

/** Removes the unsaved texts of this browser after the session has ended, and starts again at the login, in every tab. */
export async function forgetEverything(): Promise<void> {
  await forgetOwn();
  await logOutOtherTabs(); // First, because they could write their texts again.
  for (const text of await store.all()) await store.remove(text.key);
  goToLogin();
}

async function forgetOwn(): Promise<void> {
  uploads.forgetRunning(); // Or the browser would ask before it goes to the login, and the user could stay on a page that keeps nothing.
  capture.edit(""); // Both are cleared, even if the browser then fails to remove one.
  await Promise.all([openNotes.forgetAll(), capture.keep()]);
}

function goToLogin(): void {
  sessionStorage.clear();
  window.location.assign("/login");
}
