import { useSyncExternalStore } from "react";
import { en } from "./texts/en";
import { fr } from "./texts/fr";

export type Theme = "light" | "dark" | "system";
export type Language = "en" | "fr";

// public/static/first.js reads both before the page is drawn.
const themeKey = "knoten-theme";
const languageKey = "knoten-language";

const systemIsDark = window.matchMedia("(prefers-color-scheme: dark)");
const listeners = new Set<() => void>();

function readTheme(): Theme {
  const stored = localStorage.getItem(themeKey);
  return stored === "light" || stored === "dark" ? stored : "system";
}

function readLanguage(): Language {
  return (localStorage.getItem(languageKey) ?? navigator.language.slice(0, 2)) === "fr" ? "fr" : "en";
}

const readPreferences = () => {
  const theme = readTheme();
  const isDark = theme === "dark" || (theme === "system" && systemIsDark.matches);
  return { theme, isDark, language: readLanguage() };
};

let preferences = readPreferences();

function refresh(): void {
  preferences = readPreferences();
  document.documentElement.classList.toggle("dark", preferences.isDark);
  document.documentElement.lang = preferences.language;
  for (const listener of listeners) listener();
}

systemIsDark.addEventListener("change", refresh);
window.addEventListener("storage", refresh);

export function chooseTheme(theme: Theme): void {
  localStorage.setItem(themeKey, theme);
  refresh();
}

export function chooseLanguage(language: Language): void {
  localStorage.setItem(languageKey, language);
  refresh();
}

const subscribe = (listener: () => void) => {
  listeners.add(listener);
  return () => listeners.delete(listener);
};

export const usePreferences = () => useSyncExternalStore(subscribe, () => preferences);

export const useTexts = () => (usePreferences().language === "fr" ? fr : en);
