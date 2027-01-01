import type { Problem, Schema, SchemaProperty } from "../api/documents";
import { useTexts } from "../preferences";
import { isDate } from "../schema/fit";
import { propertyNamed } from "../schema/rules";
import type { Texts } from "../texts/en";
import { Name, useShownName } from "./Name";

const mostCharacters = 200;

/** A value can be very long, and the page it is from shows it whole. */
const shortened = (text: string) => (text.length > mostCharacters ? `${text.slice(0, mostCharacters)}…` : text);

/** The sentence for a reason. A server that is newer than this page can have others, and then its own sentence says more. */
export function reasonText({ problems }: Texts, { reason, message }: Pick<Problem, "reason" | "message">): string {
  return Object.hasOwn(problems.reasons, reason) ? problems.reasons[reason] : problems.unknown(reason, message);
}

/** Where the links of a property may lead, such as "entity: person, organization". */
export function useDestination() {
  const texts = useTexts();
  const shownName = useShownName();
  return ({ to }: Pick<SchemaProperty, "to">): string => {
    if (!to) return texts.schema.anyNote;
    const types = to.types.map(shownName).join(", ");
    return types === "" ? to.kind : `${to.kind}: ${types}`;
  };
}

/** What is wrong, without what it is about. With a schema, it also says where a link may lead. */
export function ProblemText({ problem, schema }: { problem: Problem; schema?: Schema | null | undefined }) {
  const texts = useTexts();
  const describeDestination = useDestination();
  const { property, reason, value } = problem;
  const leadsElsewhere = reason === "wrong_kind" || reason === "wrong_type";
  const rule = leadsElsewhere && schema ? propertyNamed(schema, property) : undefined;
  // Only a number can read like a date and not be one. Knoten 1 and YAML make such years.
  const isNumber = reason === "not_a_date" && isDate(value);
  return (
    <>
      {value !== "" && (
        <>
          <Name
            name={shortened(value)}
            className="inline-block max-w-full overflow-hidden rounded bg-foreground/10 px-1 align-bottom wrap-anywhere"
          />{" "}
        </>
      )}
      <bdi>{isNumber ? texts.problems.dateAsNumber : shortened(reasonText(texts, problem))}</bdi>
      {rule?.to && ` ${texts.problems.allowed(describeDestination(rule))}`}
    </>
  );
}

const problemsAtOnce = 10;

/** What is wrong with a property, beside its field. */
export function RowProblems({ id, problems, schema }: { id: string; problems: Problem[]; schema: Schema | null }) {
  if (problems.length === 0) return null;
  return (
    <ul id={id} className="mt-1 space-y-0.5 text-xs text-destructive">
      {problems.slice(0, problemsAtOnce).map((problem, position) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: two problems can be equal, and they hold no state
        <li key={position} className="break-words">
          <ProblemText problem={problem} schema={schema} />
        </li>
      ))}
    </ul>
  );
}

const [typeEntry, propertyEntry] = ["type ", "property "];

/** The entry of the schema that a problem is about is named before it, so its name is not repeated as the value. */
const withoutItsName = (problem: Problem): Problem =>
  [typeEntry, propertyEntry].some((entry) => problem.property === entry + problem.value)
    ? { ...problem, value: "" }
    : problem;

/** What a problem is about: a property of a note, its kind, or an entry of the schema. */
function useSubject() {
  const texts = useTexts();
  const shownName = useShownName();
  return ({ property }: Problem, isOfSchema: boolean): string => {
    if (!isOfSchema) return property === "kind" ? texts.note.kind : shownName(shortened(property));
    if (property === "today") return texts.schema.today;
    if (property.startsWith(typeEntry)) return texts.problems.type(shownName(shortened(property.slice(5))));
    if (property.startsWith(propertyEntry)) return texts.problems.property(shownName(shortened(property.slice(9))));
    return shownName(shortened(property));
  };
}

/** Lists problems, each with what it is about. */
export function ProblemList({
  problems,
  more = 0,
  schema,
  isOfSchema = false,
}: {
  problems: Problem[];
  more?: number;
  schema?: Schema | null | undefined;
  /** They are about the schema itself, not about a note. */
  isOfSchema?: boolean;
}) {
  const texts = useTexts();
  const subjectOf = useSubject();
  return (
    <ul className="list-disc space-y-1 pl-5">
      {problems.map((problem, position) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: two problems can be equal, and they hold no state
        <li key={position} className="break-words">
          <bdi className="inline-block max-w-full overflow-hidden align-bottom font-mono text-xs font-semibold wrap-anywhere">
            {subjectOf(problem, isOfSchema)}
          </bdi>
          {": "}
          <ProblemText problem={isOfSchema ? withoutItsName(problem) : problem} schema={schema} />
        </li>
      ))}
      {more > 0 && <li>{texts.problems.more(more)}</li>}
    </ul>
  );
}
