import { ExternalLink, Paperclip, X } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import type { Schema, SchemaProperty } from "../api/documents";
import { named } from "../names";
import { useTexts } from "../preferences";
import { asOneLine, isWebAddress } from "../schema/fit";
import { useIsShown } from "./basics";
import { FileLine } from "./FileLine";
import { type AskForNote, LinkField } from "./LinkField";
import { Name } from "./Name";
import { type OneFieldProps, PlainField, TextsField } from "./TextsField";

/**
 * Uploads a file for a property.
 *
 * @param isShown tells whether the field is still there.
 * @param use puts the file into the field.
 */
export type AttachFile = (file: File, isShown: () => boolean, use: (hash: string) => void) => Promise<void>;

interface FieldsProps {
  name: string;
  rule: SchemaProperty;
  schema: Schema;
  /** What the fields show. */
  values: string[];
  isReadOnly: boolean;
  isInvalid: boolean;
  /** The id of the text that says what is wrong. */
  describedBy: string | undefined;
  /** For a label around a property that has one value. */
  id: string;
  onChange: (values: string[]) => void;
  onFound: (title: string) => void;
  askForNote: AskForNote;
  attachFile: AttachFile;
}

const inputModes = { number: "decimal", url: "url" } as const;

/** The fields of a property, by the form that the schema gives it. */
export function ValueField(props: FieldsProps) {
  const texts = useTexts();
  const { name, rule, schema, values, isReadOnly, isInvalid, describedBy, id, onChange, onFound, askForNote } = props;
  if (rule.form === "file") return <FileField {...props} />;
  const field = (one: OneFieldProps) => {
    const change = (text: string) => one.onChange(asOneLine(text));
    const checked = { ...one, isInvalid, describedBy, onChange: change };
    if (rule.form === "link")
      return <LinkField {...checked} schema={schema} to={rule.to} onFound={onFound} askForNote={askForNote} />;
    const inputMode = Object.entries(inputModes).find(([form]) => form === rule.form)?.[1];
    const placeholder = one.placeholder ?? (rule.form === "date" ? texts.properties.datePlaceholder : undefined);
    return (
      <>
        <PlainField {...checked} inputMode={inputMode} placeholder={placeholder} />
        {rule.form === "url" && isWebAddress(one.value) && <OpenAddress name={name} address={one.value} />}
      </>
    );
  };
  if (!rule.several) {
    return (
      <div className="flex">
        {field({ id, value: values[0] ?? "", isReadOnly, onChange: (text) => onChange([text]) })}
      </div>
    );
  }
  return (
    <TextsField
      texts={values}
      isReadOnly={isReadOnly}
      onChange={onChange}
      label={(position) => texts.properties.item(name, position)}
      newLabel={texts.properties.newItem}
      field={field}
    />
  );
}

export function OpenAddress({ name, address }: { name: string; address: string }) {
  const texts = useTexts();
  return (
    <a
      href={address}
      target="_blank"
      rel="noopener noreferrer"
      title={texts.properties.openAddress}
      aria-label={`${texts.properties.openAddress}: ${named(name)}`}
      className="button-icon"
    >
      <ExternalLink size={14} />
    </a>
  );
}

const filesAtOnce = 20;
const hashOf = (value: string) => /^attachment:([0-9a-f]{64})$/.exec(value)?.[1];

function FileField({ name, rule, values, isReadOnly, describedBy, onChange, attachFile }: FieldsProps) {
  const texts = useTexts();
  const input = useRef<HTMLInputElement>(null);
  const [shown, setShown] = useState(filesAtOnce);
  const [isUploading, setIsUploading] = useState(false);
  const isShown = useIsShown();
  // By the time a file is uploaded, the property can have another one.
  const latest = useRef({ values, onChange });
  useEffect(() => {
    latest.current = { values, onChange };
  });
  const attach = async (files: File[]) => {
    setIsUploading(true);
    for (const file of files) {
      await attachFile(
        file,
        () => isShown.current,
        (hash) => {
          const { values, onChange } = latest.current;
          onChange([...(rule.several ? values : []), `attachment:${hash}`]);
        },
      );
    }
    setIsUploading(false);
  };
  return (
    <div>
      <ul className="space-y-1 text-sm empty:hidden">
        {values.slice(0, shown).map((value, position) => {
          const hash = hashOf(value);
          return (
            // biome-ignore lint/suspicious/noArrayIndexKey: two entries can be equal
            <li key={position} className="flex items-center gap-1 pl-2">
              <span className="min-w-0 flex-1">
                {hash ? (
                  <FileLine key={hash} hash={hash} />
                ) : (
                  <Name name={value} className="block overflow-hidden wrap-anywhere" />
                )}
              </span>
              <button
                type="button"
                className="button-icon"
                aria-label={texts.common.remove(texts.properties.item(name, position + 1))}
                disabled={isReadOnly}
                onClick={() => onChange(values.toSpliced(position, 1))}
              >
                <X size={14} />
              </button>
            </li>
          );
        })}
      </ul>
      {values.length > shown && (
        <button type="button" className="button button-plain mt-1" onClick={() => setShown(shown + filesAtOnce)}>
          {texts.common.more}
        </button>
      )}
      <button
        type="button"
        className="button button-plain mt-1"
        disabled={isReadOnly || isUploading}
        aria-label={`${texts.properties.attach}: ${named(name)}`}
        aria-describedby={describedBy}
        onClick={() => input.current?.click()}
      >
        <Paperclip size={14} aria-hidden="true" />
        {texts.properties.attach}
      </button>
      <input
        ref={input}
        type="file"
        multiple={rule.several}
        hidden
        onChange={(event) => {
          void attach([...(event.target.files ?? [])]);
          event.target.value = "";
        }}
      />
    </div>
  );
}
