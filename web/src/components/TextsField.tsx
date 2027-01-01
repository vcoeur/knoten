import { X } from "lucide-react";
import { type HTMLAttributes, type ReactNode, useEffect, useRef, useState } from "react";
import { useTexts } from "../preferences";
import { afterPress } from "./afterPress";

const fieldsAtOnce = 100;

export const Mistake = ({ text }: { text: string }) => (
  <p role="alert" className="mt-1 text-xs text-destructive">
    {text}
  </p>
);

/** What every field for one text has. */
export interface OneFieldProps {
  id?: string | undefined;
  value: string;
  isReadOnly: boolean;
  onChange: (text: string) => void;
  onLeave?: (() => void) | undefined;
  /** For a field without a label of its own. */
  label?: string | undefined;
  placeholder?: string | undefined;
  inputMode?: HTMLAttributes<HTMLInputElement>["inputMode"];
  isInvalid?: boolean | undefined;
  describedBy?: string | undefined;
}

export function PlainField({
  id,
  value,
  isReadOnly,
  onChange,
  onLeave,
  label,
  placeholder,
  inputMode,
  isInvalid,
  describedBy,
}: OneFieldProps) {
  return (
    <input
      id={id}
      type="text"
      inputMode={inputMode}
      value={value}
      disabled={isReadOnly}
      onChange={(event) => onChange(event.target.value)}
      onBlur={onLeave}
      placeholder={placeholder}
      aria-label={label}
      aria-invalid={isInvalid}
      aria-describedby={describedBy}
      className="field block min-w-0 flex-1"
    />
  );
}

/** Several short texts, and an empty field after them that becomes one more as soon as something is typed there. */
export function TextsField({
  texts: items,
  isReadOnly,
  onChange,
  label,
  newLabel,
  field = (props) => <PlainField {...props} />,
}: {
  texts: string[];
  isReadOnly: boolean;
  onChange: (texts: string[]) => void;
  label: (position: number) => string;
  newLabel: string;
  field?: (props: OneFieldProps) => ReactNode;
}) {
  const texts = useTexts();
  const [shown, setShown] = useState(fieldsAtOnce);
  const areAllShown = items.length <= shown;
  const edited = useRef(-1);

  const edit = (position: number, text: string) => {
    edited.current = position;
    setShown(Math.max(shown, position + 1));
    onChange(position < items.length ? items.with(position, text) : [...items, text]);
  };
  const latest = useRef({ items, onChange });
  useEffect(() => {
    latest.current = { items, onChange };
  });
  // An entry that the user has emptied is gone. One that was empty before stays.
  const isEmptied = (text: string, position: number) => edited.current === position && text.trim() === "";
  const leave = () => {
    const { items, onChange } = latest.current;
    if (items.some(isEmptied)) onChange(items.filter((text, position) => !isEmptied(text, position)));
    edited.current = -1;
  };
  const remove = (removed: number) => {
    onChange(items.filter((text, position) => position !== removed && !isEmptied(text, position)));
    edited.current = -1;
  };

  return (
    <div className="space-y-1">
      {[...items.slice(0, shown), ...(areAllShown ? [""] : [])].map((item, position) => {
        const isNew = position === items.length;
        const name = isNew ? newLabel : label(position + 1);
        return (
          // biome-ignore lint/suspicious/noArrayIndexKey: two entries can be equal, and the fields keep nothing of them
          <div key={position} className="flex items-start gap-1">
            {field({
              value: item,
              isReadOnly,
              onChange: (text) => edit(position, text),
              onLeave: () => afterPress(leave),
              placeholder: isNew ? newLabel : undefined,
              label: name,
            })}
            {!isNew && (
              <button
                type="button"
                className="button-icon"
                aria-label={texts.common.remove(name)}
                disabled={isReadOnly}
                onClick={() => remove(position)}
              >
                <X size={14} />
              </button>
            )}
          </div>
        );
      })}
      {!areAllShown && (
        <button type="button" className="button button-plain" onClick={() => setShown(shown + fieldsAtOnce)}>
          {texts.common.more}
        </button>
      )}
    </div>
  );
}
