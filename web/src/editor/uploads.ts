import { type Extension, StateEffect, StateField } from "@codemirror/state";
import { Decoration, EditorView, WidgetType } from "@codemirror/view";
import { hostFacet, lookFacet } from "./host";
import { isImageType } from "./lookups";
import { withSigns } from "./signs";

interface Upload {
  id: number;
  position: number;
  names: string;
}

const started = StateEffect.define<Upload>({
  map: (upload, changes) => ({ ...upload, position: changes.mapPos(upload.position, 1) }),
});
const ended = StateEffect.define<number>();

class Waiting extends WidgetType {
  constructor(private readonly text: string) {
    super();
  }
  eq(other: Waiting) {
    return other.text === this.text;
  }
  toDOM() {
    const sign = document.createElement("span");
    sign.className = "cm-upload";
    sign.textContent = this.text;
    return sign;
  }
}

/** The places where files will be put. They move with the text. Another note starts with none. */
const uploads = StateField.define<readonly Upload[]>({
  create: () => [],
  update(value, transaction) {
    let next = value;
    if (transaction.docChanged && value.length > 0) {
      next = value.map((upload) => ({ ...upload, position: transaction.changes.mapPos(upload.position, 1) }));
    }
    for (const effect of transaction.effects) {
      if (effect.is(started)) next = [...next, effect.value];
      if (effect.is(ended)) next = next.filter((upload) => upload.id !== effect.value);
    }
    return next;
  },
  provide: (field) =>
    EditorView.decorations.compute([field, lookFacet], (state) => {
      const { texts } = state.facet(lookFacet);
      const signs = state
        .field(field)
        .map(({ position, names }) =>
          Decoration.widget({ widget: new Waiting(texts.uploading(names)), side: 1 }).range(position),
        );
      return Decoration.set(signs, true);
    }),
});

/** The name of a file as the text of a link, in which no character means anything in Markdown. */
const asLinkText = (name: string) => name.replace(/[\r\n\t]+/g, " ").replace(/[\\[\]`*<&|]/g, "\\$&");

export function attachmentLink({ hash, name, mediaType }: { hash: string; name: string; mediaType: string }): string {
  return `${isImageType(mediaType) ? "!" : ""}[${asLinkText(name)}](attachment:${hash})`;
}

let lastId = 0;

/** Uploads files, and puts a link to each where the user dropped or pasted them, as soon as it is there. */
export async function uploadFiles(view: EditorView, files: File[], position: number): Promise<void> {
  const id = ++lastId;
  const host = view.state.facet(hostFacet);
  // Of the note in which the files were dropped, whatever is open later.
  const { appendLink, followUpload = (_name, _isShown, work) => work() } = host.props;
  view.dispatch({ effects: started.of({ id, position, names: withSigns(files.map((file) => file.name).join(", ")) }) });
  const placeNow = () =>
    view.dom.isConnected ? view.state.field(uploads).find((upload) => upload.id === id) : undefined;
  const failed: string[] = [];
  let isFirst = true;
  for (const file of files) {
    const name = withSigns(file.name);
    const { texts } = view.state.facet(lookFacet);
    try {
      await followUpload(
        file.name,
        () => placeNow() !== undefined,
        async () => {
          const link = attachmentLink(await host.props.upload(file));
          const place = placeNow();
          if (place && view.state.readOnly) host.tell(texts.uploadReadOnly(name));
          else if (place) insertLink(view, place.position, isFirst ? link : `\n${link}`);
          else if (appendLink) await appendLink(link);
          else host.tell(texts.uploadTooLate(name));
        },
      );
      isFirst = false;
    } catch {
      failed.push(name);
    }
  }
  if (placeNow()) view.dispatch({ effects: ended.of(id) });
  if (failed.length > 0) host.tell(view.state.facet(lookFacet).texts.uploadFailed(failed.join(", ")));
}

function insertLink(view: EditorView, position: number, insert: string): void {
  const { state } = view;
  const isAtCursor = state.selection.main.empty && state.selection.main.head === position;
  const changes = state.changes({ from: position, insert });
  view.dispatch({
    changes,
    selection: isAtCursor ? { anchor: changes.mapPos(position, 1) } : undefined,
    userEvent: "input.upload",
  });
}

const filesOf = (data: DataTransfer | null) => Array.from(data?.files ?? []);

export const fileUploads: Extension = [
  uploads,
  EditorView.domEventHandlers({
    paste(event, view) {
      const files = filesOf(event.clipboardData);
      // Some programs add a picture of the text that they copy. Then the text is wanted.
      if (files.length === 0 || view.state.readOnly || event.clipboardData?.getData("text/plain")) return false;
      const { from, to } = view.state.selection.main;
      if (from < to) view.dispatch(view.state.replaceSelection(""), { userEvent: "input.paste" });
      uploadFiles(view, files, view.state.selection.main.head);
      return true;
    },
    drop(event, view) {
      const files = filesOf(event.dataTransfer);
      if (files.length === 0 || view.state.readOnly) return false;
      const place = view.posAtCoords({ x: event.clientX, y: event.clientY }, false);
      uploadFiles(view, files, insertionPlace(view, place));
      return true;
    },
  }),
];

/** Not between the CR and the LF of a line end. */
function insertionPlace({ state }: EditorView, position: number): number {
  return state.sliceDoc(Math.max(0, position - 1), position + 1) === "\r\n" ? position - 1 : position;
}
