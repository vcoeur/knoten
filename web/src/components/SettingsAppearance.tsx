import { useState } from "react";
import { chooseLanguage, chooseTheme, type Language, type Theme, usePreferences, useTexts } from "../preferences";
import {
  type Action,
  actions,
  chooseShortcut,
  resetShortcuts,
  shortcutOf,
  showShortcut,
  useShortcuts,
} from "../shortcuts";
import type { Texts } from "../texts/en";

type Format = keyof Texts["settings"]["formats"];

const themes: Theme[] = ["light", "dark", "system"];
const languages: Record<Language, string> = { en: "English", fr: "Français" };

export function Appearance() {
  const texts = useTexts();
  const { theme, language } = usePreferences();
  return (
    <div className="flex flex-wrap gap-x-6 gap-y-3 text-sm">
      <label className="flex items-center gap-2">
        {texts.settings.theme}
        <select value={theme} onChange={(event) => chooseTheme(event.target.value as Theme)} className="field">
          {themes.map((name) => (
            <option key={name} value={name}>
              {texts.settings.themes[name]}
            </option>
          ))}
        </select>
      </label>
      <label className="flex items-center gap-2">
        {texts.settings.language}
        <select value={language} onChange={(event) => chooseLanguage(event.target.value as Language)} className="field">
          {Object.entries(languages).map(([name, title]) => (
            <option key={name} value={name} lang={name}>
              {title}
            </option>
          ))}
        </select>
      </label>
    </div>
  );
}

const examples = (words: Texts["settings"]["formatExamples"]): [Format, sign: string, keys: string][] => [
  ["bold", `**${words.word}**`, "Ctrl+B"],
  ["italic", `*${words.word}*`, "Ctrl+I"],
  ["code", `\`${words.word}\``, "Ctrl+E"],
  ["link", `[${words.word}](${words.address})`, "Ctrl+K"],
  ["note", `[[${words.note}]]`, ""],
  ["task", `- [x] ${words.task}`, "Ctrl+Enter"],
];
const diagramExample = "```mermaid\nflowchart LR\n  A --> B\n```";

/** What nothing else in the pages tells about writing in the editor. Its keys are in `editor/commands.ts`. */
export function Formatting() {
  const { formats, formatExamples, formattingHelp, diagramHelp } = useTexts().settings;
  return (
    <>
      <p className="mb-2 text-sm text-muted-foreground">{formattingHelp}</p>
      <ul className="mb-4 max-w-md space-y-1 text-sm">
        {examples(formatExamples).map(([format, sign, keys]) => (
          <li key={format} className="grid grid-cols-[1fr_1.2fr_6rem] items-center gap-3">
            <span>{formats[format]}</span>
            <code className="font-mono text-xs">{sign}</code>
            <span className="text-right">
              {keys && <kbd className="rounded border bg-muted px-1 font-mono text-xs">{keys}</kbd>}
            </span>
          </li>
        ))}
      </ul>
      <p className="mb-2 text-sm text-muted-foreground">{diagramHelp}</p>
      <pre className="max-w-md rounded border bg-muted px-3 py-2 font-mono text-xs">{diagramExample}</pre>
    </>
  );
}

export function Shortcuts() {
  const texts = useTexts();
  const shortcuts = useShortcuts();
  const [waiting, setWaiting] = useState<Action | null>(null);
  const [message, setMessage] = useState("");

  const onKeyDown = (event: React.KeyboardEvent, action: Action) => {
    if (waiting !== action) return;
    if (event.key === "Escape") {
      setWaiting(null);
      return;
    }
    const pressed = shortcutOf(event);
    if (!pressed) return;
    event.preventDefault(); // Neither the browser nor the page does what these keys did so far.
    const other = actions.find((name) => name !== action && shortcuts[name] === pressed);
    if (other) {
      setMessage(texts.settings.shortcutTaken(texts.settings.actions[other]));
      return;
    }
    chooseShortcut(action, pressed);
    setMessage("");
    setWaiting(null);
  };

  return (
    <>
      <p className="mb-2 text-sm text-muted-foreground">{texts.settings.shortcutHelp}</p>
      <ul className="mb-2 max-w-md space-y-1">
        {actions.map((action) => (
          <li key={action} className="flex items-center justify-between gap-3 text-sm">
            <span id={`shortcut-${action}`}>{texts.settings.actions[action]}</span>
            <button
              type="button"
              aria-describedby={`shortcut-${action}`}
              aria-pressed={waiting === action}
              className="button button-plain font-mono aria-pressed:border-blue-500"
              onClick={() => {
                setMessage("");
                setWaiting(waiting === action ? null : action);
              }}
              onKeyDown={(event) => onKeyDown(event, action)}
              onBlur={() => setWaiting(null)}
            >
              {waiting === action ? texts.settings.pressKeys : showShortcut(shortcuts[action])}
            </button>
          </li>
        ))}
      </ul>
      <p role="status" className="text-sm text-amber-700 dark:text-amber-400">
        {message}
      </p>
      <button type="button" className="button button-plain" onClick={resetShortcuts}>
        {texts.settings.resetShortcuts}
      </button>
    </>
  );
}
