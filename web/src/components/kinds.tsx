import { Name } from "./Name";

interface Colours {
  background: string;
  text: string;
  border: string;
  /** For the graph. */
  fill: string;
}

const colours = {
  blue: {
    background: "bg-blue-50 dark:bg-blue-400/5",
    text: "text-blue-700 dark:text-blue-300",
    border: "border-blue-200 dark:border-blue-400/20",
    fill: "fill-blue-600",
  },
  indigo: {
    background: "bg-indigo-50 dark:bg-indigo-400/5",
    text: "text-indigo-700 dark:text-indigo-300",
    border: "border-indigo-200 dark:border-indigo-400/20",
    fill: "fill-indigo-600",
  },
  violet: {
    background: "bg-violet-50 dark:bg-violet-400/5",
    text: "text-violet-700 dark:text-violet-300",
    border: "border-violet-200 dark:border-violet-400/20",
    fill: "fill-violet-600",
  },
  slate: {
    background: "bg-slate-100 dark:bg-slate-400/5",
    text: "text-slate-600 dark:text-slate-400",
    border: "border-slate-200 dark:border-slate-400/20",
    fill: "fill-slate-600",
  },
  emerald: {
    background: "bg-emerald-50 dark:bg-emerald-400/5",
    text: "text-emerald-700 dark:text-emerald-300",
    border: "border-emerald-200 dark:border-emerald-400/20",
    fill: "fill-emerald-700",
  },
  amber: {
    background: "bg-amber-50 dark:bg-amber-400/5",
    text: "text-amber-700 dark:text-amber-300",
    border: "border-amber-200 dark:border-amber-400/20",
    fill: "fill-amber-700",
  },
  orange: {
    background: "bg-orange-50 dark:bg-orange-400/5",
    text: "text-orange-700 dark:text-orange-300",
    border: "border-orange-200 dark:border-orange-400/20",
    fill: "fill-orange-700",
  },
  fuchsia: {
    background: "bg-fuchsia-50 dark:bg-fuchsia-400/5",
    text: "text-fuchsia-700 dark:text-fuchsia-300",
    border: "border-fuchsia-200 dark:border-fuchsia-400/20",
    fill: "fill-fuchsia-700",
  },
  gray: {
    background: "bg-gray-100 dark:bg-gray-400/5",
    text: "text-gray-600 dark:text-gray-400",
    border: "border-gray-200 dark:border-gray-400/20",
    fill: "fill-gray-600",
  },
} satisfies Record<string, Colours>;

const coloursOfKinds = new Map<string, Colours>([
  ["note", colours.emerald],
  ["source", colours.amber],
  ["person", colours.blue],
  ["topic", colours.violet],
  ["journal", colours.fuchsia],
  ["fleeting", colours.slate],
  ["organization", colours.indigo],
  ["literature", colours.orange],
]);

/** The kinds that knoten knows. A note can have any other word too. */
export const usualKinds = ["note", "source", "person", "topic", "journal"];

export const coloursOf = (kind: string): Colours => coloursOfKinds.get(kind) ?? colours.gray;

export function KindBadge({ kind }: { kind: string }) {
  const { background, text, border } = coloursOf(kind);
  return (
    <span
      className={`inline-block max-w-40 shrink-0 truncate rounded-full border px-2 py-0.5 font-mono text-xs ${background} ${text} ${border}`}
    >
      <Name name={kind} />
    </span>
  );
}
