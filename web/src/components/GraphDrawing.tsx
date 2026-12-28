import { Maximize, ZoomIn, ZoomOut } from "lucide-react";
import { memo, type PointerEvent, type RefObject, useEffect, useLayoutEffect, useRef, useState } from "react";
import { Link } from "react-router";
import { labelHeight, type PlacedGraph, type PlacedNote } from "../graphLayout";
import { useTexts } from "../preferences";
import { coloursOf } from "./kinds";
import { useShownName } from "./Name";

interface Size {
  width: number;
  height: number;
}

/** The point of the graph in the middle of the window, and how large it is drawn. */
interface View {
  x: number;
  y: number;
  scale: number;
}

const margin = 24;
const smallestScale = 0.05;
const largestScale = 3;
const readableScale = 0.7;
const zoomStep = 1.4;
const shortestDrag = 4;

function viewOfAll({ bounds }: PlacedGraph, size: Size): View {
  const fitting = Math.min(size.width / (bounds.width + 2 * margin), size.height / (bounds.height + 2 * margin), 1);
  return {
    x: bounds.left + bounds.width / 2,
    y: bounds.top + bounds.height / 2,
    scale: Math.max(fitting, smallestScale),
  };
}

/** Shows everything if it can be read then, and otherwise the surroundings of the note in the middle. */
function firstView(graph: PlacedGraph, size: Size): View {
  const all = viewOfAll(graph, size);
  return all.scale >= readableScale ? all : { x: 0, y: 0, scale: readableScale };
}

/** Changes the scale, while one point of the window stays where it is. */
function zoomed(view: View, factor: number, dx = 0, dy = 0): View {
  const scale = Math.min(largestScale, Math.max(smallestScale, view.scale * factor));
  return { x: view.x + dx / view.scale - dx / scale, y: view.y + dy / view.scale - dy / scale, scale };
}

function useSize(element: RefObject<Element | null>): Size | null {
  const [size, setSize] = useState<Size | null>(null);
  useLayoutEffect(() => {
    if (!element.current) return;
    const observer = new ResizeObserver(([{ contentRect }]) =>
      setSize({ width: contentRect.width, height: contentRect.height }),
    );
    observer.observe(element.current);
    return () => observer.disconnect();
  }, [element]);
  return size;
}

export function GraphDrawing({ graph, depth }: { graph: PlacedGraph; depth: number }) {
  const texts = useTexts();
  const frame = useRef<SVGSVGElement>(null);
  const size = useSize(frame);
  const [chosen, setChosen] = useState<View | null>(null);
  const drag = useRef({ x: 0, y: 0, isDown: false, hasMoved: false });
  const view = chosen ?? (size && firstView(graph, size));

  // React listens to the wheel in a way that cannot keep the page from scrolling.
  useEffect(() => {
    const element = frame.current;
    const onWheel = (event: WheelEvent) => {
      if (!view || !size || !element) return;
      event.preventDefault();
      const box = element.getBoundingClientRect();
      const lines = event.deltaMode === WheelEvent.DOM_DELTA_PIXEL ? event.deltaY / 16 : event.deltaY;
      const [dx, dy] = [event.clientX - box.left - size.width / 2, event.clientY - box.top - size.height / 2];
      setChosen(zoomed(view, Math.exp(-lines * 0.03), dx, dy));
    };
    element?.addEventListener("wheel", onWheel, { passive: false });
    return () => element?.removeEventListener("wheel", onWheel);
  });

  const move = (event: PointerEvent<SVGSVGElement>) => {
    const { x, y, isDown, hasMoved } = drag.current;
    if (!isDown || !view) return;
    const [dx, dy] = [event.clientX - x, event.clientY - y];
    if (!hasMoved && Math.hypot(dx, dy) < shortestDrag) return;
    if (!hasMoved) event.currentTarget.setPointerCapture(event.pointerId);
    drag.current = { x: event.clientX, y: event.clientY, isDown, hasMoved: true };
    setChosen({ ...view, x: view.x - dx / view.scale, y: view.y - dy / view.scale });
  };

  /** Someone who goes from note to note with the keyboard must see where they are. */
  const showFocused = ({ x, y }: PlacedNote) => {
    if (!view || !size || drag.current.isDown) return;
    const isInside =
      Math.abs(x - view.x) * view.scale < size.width / 2 - margin &&
      Math.abs(y - view.y) * view.scale < size.height / 2 - margin;
    if (!isInside) setChosen({ ...view, x, y });
  };
  const onFocus = useRef(showFocused);
  useEffect(() => {
    onFocus.current = showFocused;
  });

  const buttons = [
    { label: texts.graph.zoomIn, icon: <ZoomIn size={18} />, run: () => view && setChosen(zoomed(view, zoomStep)) },
    {
      label: texts.graph.zoomOut,
      icon: <ZoomOut size={18} />,
      run: () => view && setChosen(zoomed(view, 1 / zoomStep)),
    },
    { label: texts.graph.reset, icon: <Maximize size={18} />, run: () => size && setChosen(viewOfAll(graph, size)) },
  ];
  return (
    <div className="relative">
      <div className="absolute top-2 right-2 flex rounded border bg-background">
        {buttons.map(({ label, icon, run }) => (
          <button key={label} type="button" className="button-icon" title={label} aria-label={label} onClick={run}>
            {icon}
          </button>
        ))}
      </div>
      {/* biome-ignore lint/a11y/useSemanticElements: a drawing cannot be a fieldset */}
      <svg
        ref={frame}
        role="group"
        aria-label={texts.graph.title}
        className="block h-[calc(100dvh-13rem)] min-h-80 w-full cursor-grab touch-none rounded border bg-card select-none active:cursor-grabbing"
        onPointerDown={(event) => {
          if (event.button !== 0) return;
          drag.current = { x: event.clientX, y: event.clientY, isDown: true, hasMoved: false };
        }}
        onPointerMove={move}
        onPointerUp={() => {
          drag.current.isDown = false;
        }}
        onPointerCancel={() => {
          drag.current.isDown = false;
        }}
        onDragStart={(event) => event.preventDefault()}
        onClickCapture={(event) => {
          // The end of a drag is not a click on the note under the pointer.
          if (!drag.current.hasMoved) return;
          drag.current.hasMoved = false;
          event.preventDefault();
          event.stopPropagation();
        }}
      >
        <defs>
          <marker
            id="graph-arrow"
            viewBox="0 0 8 8"
            refX="8"
            refY="4"
            markerWidth="7"
            markerHeight="7"
            orient="auto-start-reverse"
          >
            <path d="M0 0 8 4 0 8Z" className="fill-slate-400 dark:fill-slate-500" />
          </marker>
        </defs>
        {view && size && (
          <g
            transform={`translate(${size.width / 2} ${size.height / 2}) scale(${view.scale}) translate(${-view.x} ${-view.y})`}
          >
            <Notes graph={graph} depth={depth} onFocus={onFocus} />
          </g>
        )}
      </svg>
    </div>
  );
}

/** Drawn once: moving the view only changes what is around it. */
const Notes = memo(function Notes({
  graph,
  depth,
  onFocus,
}: {
  graph: PlacedGraph;
  depth: number;
  onFocus: RefObject<(note: PlacedNote) => void>;
}) {
  const shownName = useShownName();
  return (
    <>
      {graph.links.map(({ key, from, to, isBothWays }) => (
        <line
          key={key}
          x1={from.x}
          y1={from.y}
          x2={to.x}
          y2={to.y}
          className="stroke-slate-400 dark:stroke-slate-500"
          markerEnd="url(#graph-arrow)"
          markerStart={isBothWays ? "url(#graph-arrow)" : undefined}
        />
      ))}
      {graph.notes.map((placed, position) => {
        const { note, label, x, y, width } = placed;
        const isMiddle = position === 0;
        return (
          <Link
            key={note.id}
            to={isMiddle ? `/notes/${note.id}` : `/notes/${note.id}/graph?depth=${depth}`}
            aria-label={shownName(note.title)}
            aria-current={isMiddle ? "true" : undefined}
            onFocus={() => onFocus.current(placed)}
            className="group outline-none"
          >
            <title>{shownName(note.title)}</title>
            <rect
              x={x - width / 2}
              y={y - labelHeight / 2}
              width={width}
              height={labelHeight}
              rx={5}
              strokeWidth={4}
              className={`${coloursOf(note.kind).fill} ${isMiddle ? "stroke-yellow-400" : ""} group-hover:opacity-80 group-focus-visible:stroke-blue-400`}
            />
            {/* Cuts what is wider than the box: some signs are much wider than a letter. */}
            <svg x={x - width / 2} y={y - labelHeight / 2} width={width} height={labelHeight} aria-hidden="true">
              <text
                x="50%"
                y="50%"
                textAnchor="middle"
                dominantBaseline="central"
                className="fill-white font-mono text-[12px]"
              >
                {label}
              </text>
            </svg>
          </Link>
        );
      })}
    </>
  );
});
