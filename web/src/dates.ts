import type { Language } from "./preferences";

/** The date in the time zone of the user, as the title of a journal note has it. */
export function today(now = new Date()): string {
  const parts = [now.getFullYear(), now.getMonth() + 1, now.getDate()];
  return parts.map((part) => String(part).padStart(2, "0")).join("-");
}

const steps: [Intl.RelativeTimeFormatUnit, number][] = [
  ["year", 365 * 24 * 3600],
  ["month", 30 * 24 * 3600],
  ["day", 24 * 3600],
  ["hour", 3600],
  ["minute", 60],
];

/** A short text such as "3 days ago". */
export function relativeDate(date: string, language: Language, now = Date.now()): string {
  const seconds = (now - Date.parse(date)) / 1000;
  const format = new Intl.RelativeTimeFormat(language, { numeric: "auto", style: "short" });
  for (const [unit, length] of steps) {
    if (seconds >= length) return format.format(-Math.floor(seconds / length), unit);
  }
  return format.format(0, "second");
}

export const fullDate = (date: string | number, language: Language) =>
  new Date(date).toLocaleString(language, { dateStyle: "medium", timeStyle: "short" });

/** Only the time if it is today, such as "14:05". */
export const timeOrDate = (date: string, language: Language, now = new Date()) =>
  new Date(date).toDateString() === now.toDateString()
    ? new Date(date).toLocaleTimeString(language, { timeStyle: "short" })
    : fullDate(date, language);

/** The end of a day such as "2027-01-31" where the user is, as the first moment that is no longer part of it. */
export function endOfDay(day: string): string {
  const [year, month, date] = day.split("-").map(Number);
  return new Date(year, month - 1, date + 1).toISOString();
}

/** The last moment before an end, so that a token until midnight shows its last day and not the next one. */
export const lastMoment = (end: string) => Date.parse(end) - 1;
