import { useEffect, useState } from "react";
import { attachmentAddress } from "../api/client";
import type { Attachment } from "../api/documents";
import { fileInfo, showSize } from "../noteFiles";
import { usePreferences, useTexts } from "../preferences";
import { Failure } from "./basics";

/** A file with its name and its size, or that it is missing. */
export function FileLine({ hash }: { hash: string }) {
  const texts = useTexts();
  const { language } = usePreferences();
  const [file, setFile] = useState<Attachment | null | undefined>(undefined);
  const [error, setError] = useState<unknown>(null);
  useEffect(() => {
    let isCurrent = true;
    fileInfo(hash).then(
      (file) => isCurrent && setFile(file),
      (failure) => isCurrent && setError(failure),
    );
    return () => {
      isCurrent = false;
    };
  }, [hash]);
  if (error !== null) return <Failure error={error} />;
  if (file === undefined) return <span className="text-muted-foreground">…</span>;
  if (file === null) {
    return (
      <span className="block truncate text-destructive" title={hash}>
        {texts.note.missingFile} <span className="font-mono text-xs">{hash.slice(0, 12)}…</span>
      </span>
    );
  }
  return (
    <span className="flex min-w-0 gap-2">
      <a href={attachmentAddress(hash)} target="_blank" rel="noopener noreferrer" className="link truncate">
        <bdi>{file.name}</bdi>
      </a>
      <span className="shrink-0 text-muted-foreground">{showSize(file.size, language)}</span>
    </span>
  );
}
