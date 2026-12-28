import { NoteEditor } from "../editor/NoteEditor";
import { usePreferences } from "../preferences";
import { editorQuestions, useOpenLink } from "./editorLinks";

const nothing = () => {};

/** Shows a text of any length as it was written. The editor only draws the part that can be seen. */
export function ReadOnlyText({ text, textKey }: { text: string; textKey: string }) {
  const { language, isDark } = usePreferences();
  return (
    <div className="rounded border bg-card px-3">
      <NoteEditor
        text={text}
        documentKey={textKey}
        readOnly
        plainText
        language={language}
        darkTheme={isDark}
        onChange={nothing}
        onSave={nothing}
        openLink={useOpenLink()}
        {...editorQuestions}
      />
    </div>
  );
}
