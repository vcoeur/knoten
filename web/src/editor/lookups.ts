import { StateEffect } from "@codemirror/state";
import { type EditorView, ViewPlugin } from "@codemirror/view";
import { hostFacet } from "./host";
import { Lookup } from "./lookup";

/** The server has answered. What shows links or files is drawn again. */
export const answersArrived = StateEffect.define<null>();

/** What is known about the notes and the files that this note names. */
export const lookups = ViewPlugin.fromClass(
  class {
    readonly notes: Lookup<{ id: string; title: string }>;
    readonly files: Lookup<{ name: string; mediaType: string; size: number }>;

    constructor(view: EditorView) {
      const host = view.state.facet(hostFacet);
      const changed = () => view.dispatch({ effects: answersArrived.of(null) });
      this.notes = new Lookup((title, mustAsk) => host.props.resolveLink(title, mustAsk), changed);
      this.files = new Lookup((hash) => host.props.attachmentInfo(hash), changed);
    }

    destroy() {
      this.notes.stop();
      this.files.stop();
    }
  },
);

/** The types that the server shows in place. It sends every other file as a download, SVG too. */
export const isImageType = (mediaType: string) => /^image\/(png|jpeg|gif|webp)$/i.test(mediaType);
