import { useParams, useSearchParams } from "react-router";
import { api } from "../api/client";
import { Failure, Loading, usePageTitle } from "../components/basics";
import { GraphDrawing } from "../components/GraphDrawing";
import { useShownName } from "../components/Name";
import { NoteHeading } from "../components/NoteHeading";
import { useAnswer } from "../components/useAnswer";
import { layOut } from "../graphLayout";
import { useTexts } from "../preferences";
import { openNotes } from "../session";

const depths = [1, 2, 3];
const usualDepth = 2;

/** The notes around a note. A click on one of them shows what is around that one. */
export function GraphPage() {
  const texts = useTexts();
  const shownName = useShownName();
  const { id = "" } = useParams();
  const [parameters, setParameters] = useSearchParams();
  const asked = Number(parameters.get("depth"));
  const depth = depths.includes(asked) ? asked : usualDepth;
  const { answer, error, isCurrent, askAgain } = useAnswer(`${id} ${depth}`, async (signal) => {
    await openNotes.settle(id); // Its latest text can have other links.
    return layOut(await api.graph(id, depth, signal), shownName);
  });
  const note = answer?.notes[0].note;
  usePageTitle(note ? `${texts.graph.title}: ${shownName(note.title)}` : texts.graph.title);

  return (
    <>
      <NoteHeading heading={texts.graph.title} note={note} />
      <div className="mb-2 flex flex-wrap items-center gap-x-4 gap-y-1 text-sm">
        <label className="flex items-center gap-2">
          {texts.graph.depth}
          <select
            value={depth}
            onChange={(event) => setParameters({ depth: event.target.value }, { replace: true })}
            className="field"
          >
            {depths.map((depth) => (
              <option key={depth}>{depth}</option>
            ))}
          </select>
        </label>
        {answer && isCurrent && (
          <p role="status" className="text-muted-foreground">
            {answer.notes.length === 1 && !answer.hasMoreNotes && texts.graph.alone}
            {answer.hasMoreNotes && texts.graph.shown(answer.notes.length)}{" "}
            {answer.hasMoreLinks && texts.graph.shownLinks(answer.links.length)}
          </p>
        )}
      </div>
      {error !== null && <Failure error={error} onRetry={askAgain} />}
      {!isCurrent && <Loading />}
      {answer && isCurrent && error === null && <GraphDrawing graph={answer} depth={depth} />}
    </>
  );
}
