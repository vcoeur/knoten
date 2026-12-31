import { useCallback } from "react";
import { useNavigate } from "react-router";
import { api, attachmentAddress } from "../api/client";
import { fileInfo } from "../noteFiles";
import { type FailedUpload, uploads } from "../notes/uploads";

const suggestionsAtOnce = 10;

/** What every editor needs for links and files. An open note keeps its own answers about links. */
export const editorQuestions = {
  resolveLink: (title: string) => api.resolve(title),
  suggestTitles: async (prefix: string) => {
    const choice = { limit: suggestionsAtOnce };
    return (await (prefix.trim() === "" ? api.list(choice) : api.search(prefix, choice))).data;
  },
  attachmentUrl: attachmentAddress,
  attachmentInfo: async (hash: string) => {
    const file = await fileInfo(hash);
    return file && { name: file.name, mediaType: file.media_type, size: file.size };
  },
  upload: async (file: File) => {
    const { hash, name, media_type } = await api.upload(file);
    return { hash, name, mediaType: media_type };
  },
};

/**
 * Follows the files that a page and its editor attach. As long as an upload runs, it counts as unsaved. If it fails, the app says so,
 * unless the page still shows what says it itself.
 *
 * @param note returns the note of the page, or null for the inbox.
 */
export function useUploads(note: () => FailedUpload["note"]) {
  // biome-ignore lint/correctness/useExhaustiveDependencies: a page keeps its text as long as it is shown
  return useCallback(
    <Result>(name: string, isShown: () => boolean, work: () => Promise<Result>) =>
      uploads.follow(name, note, isShown, work),
    [],
  );
}

/** Opens a note. For a missing one, it opens the list, which offers to create it. */
export function useOpenLink() {
  const navigate = useNavigate();
  return useCallback(
    (target: { id: string } | { missingTitle: string }, newTab: boolean) => {
      const address =
        "id" in target ? `/notes/${target.id}` : `/notes?${new URLSearchParams({ q: target.missingTitle })}`;
      if (newTab) window.open(address, "_blank", "noopener");
      else navigate(address);
    },
    [navigate],
  );
}
