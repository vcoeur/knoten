/** Diagrams and drawings that were made to run a script, to load something, or to stop the page. */

const elsewhere = "https://evil.example";
const image = "img src=x onerror=window.hacked=1";
const inJSON = `\\u003c${image}\\u003e`;
const inYAML = `\\x3c${image}\\x3e`;
const asEntity = `&lt;${image}&gt;`;
const asCode = `#lt;${image}#gt;`;
const address = (name: string) => `u\\rl(${elsewhere}/${name})`; // The backslash hides the word from simple filters.

export const hostileDiagrams: Record<string, string> = {
  "plain HTML": `flowchart LR\n a["<${image}>"] --> b["<script>window.hacked=1</script>"]`,
  "title, YAML": `---\ntitle: "${inYAML}"\n---\nflowchart LR\n a --> b`,
  "title, JSON": `---\ntitle: "${inJSON}"\n---\nsequenceDiagram\n A->>B: x`,
  "label in YAML": `flowchart LR\n a@{ shape: rect, label: "${inYAML}" }`,
  "quoted image": `flowchart LR\n a@{ "img": "${elsewhere}/yaml.png", label: "x", w: 60, h: 60 }`,
  "escaped image": `flowchart LR\n a@{ "\\x69mg": "${elsewhere}/yaml2.png", label: "x", w: 60, h: 60 }`,
  "own server": `flowchart LR\n a@{ "img": "/api/v1/notes", label: "x", w: 60, h: 60 }`,
  icon: `flowchart LR\n a@{ icon: "logos:aws", label: "x" }`,
  "label of an edge": `flowchart LR\n a e1@--> b\n e1@{ label: "${inYAML}", animate: true }`,
  kanban: `kanban\n  a[A]\n    b[B]@{ ticket: "${inYAML}", assigned: "${inYAML}", "img": "${elsewhere}/k.png" }`,
  directive: `%%{init: {"flowchart": {"titleTopMargin": "${inJSON}"}, "themeVariables": {"primaryColor": "${inJSON}"}}}%%\nflowchart LR\n a-->b`,
  "icon of an actor": `sequenceDiagram\n participant A\n properties A: {"class": "internal-service-actor", "icon": "${elsewhere}/icon.png"}\n A->>A: hi`,
  "links of an actor": `sequenceDiagram\n participant A\n links A: {"${inJSON}": "${elsewhere}/l", "x": "javascript:window.hacked=1"}\n A->>A: hi`,
  "style of a state": `stateDiagram-v2\n classDef x background-image:${address("css2")}\n a:::x --> b`,
  "style that leaves its rule": `stateDiagram-v2\n classDef x fill:red;}} body{background-image:${address("css1")} !important} a{\n a:::x --> b`,
  "style of a node": `flowchart LR\n a --> b\n style a background-image:${address("css4")}\n linkStyle 0 mask:${address("css6")}`,
  "style of a class": `classDiagram\n class A:::x\n classDef x fill:red;}} body{background:${address("css7")}} a{`,
  "style of a block": `block-beta\n a\n style a fill:red,mask:${address("css10")}`,
  "colour behind a sequence": `sequenceDiagram\n rect ${address("css12")}\n A->>B: x\n end`,
  "marker of today": `gantt\n dateFormat YYYY-MM-DD\n todayMarker stroke:red,mask:${address("css14")}\n a :2020-01-01, 9999d`,
  "fonts of a sequence": `%%{init: {"sequence": {"actorFontFamily": "x;background-image:u\\\\rl(${elsewhere}/css16)"}}}%%\nsequenceDiagram\n A->>B: x`,
  "CSS of a theme": `%%{init: {"themeCSS": "* { background: url(${elsewhere}/theme.png) } @import url(${elsewhere}/theme.css);"}}%%\nflowchart LR\n a-->b`,
  "picture of a person": `C4Context\n Person(a, "${asEntity}", "x", $sprite="${elsewhere}/c4.png", $link="javascript:window.hacked=1")`,
  "formula with a link": `flowchart LR\n a["$$\\href{javascript:window.hacked=1}{x}$$"]`,
  "formula with an image": `flowchart LR\n a["$$\\includegraphics{${elsewhere}/tex.png}$$"]`,
  "formula and code": `sequenceDiagram\n A->>B: $$\\sqrt{x}$$ ${asCode}`,
  "formula in a name": `sequenceDiagram\n participant A@{ "type": "participant", "alias": "$$x$$ \\u003cimg src=${elsewhere}/alias.png onerror=window.hacked=1\\u003e" }\n A->>A: hi`,
  "formula that is read twice": `sequenceDiagram\n participant A@{ "type": "participant", "alias": "$$x$$ \\u003cmath\\u003e\\u003cmtext\\u003e\\u003ctable\\u003e\\u003cmglyph\\u003e\\u003cstyle\\u003e\\u003c!--\\u003c/style\\u003e\\u003cimg title='--\\u0026gt;\\u0026lt;img src=1 onerror=window.hacked=1\\u0026gt;'\\u003e" }\n A->>A: hi`,
  "image in Markdown": `flowchart LR\n a["\`![x](${elsewhere}/md.png)\`"]`,
  "label of a class": `classDiagram\n class A["${asCode}"]\n A : ${asCode}\n A : ~img src=${elsewhere}/tilde.png onerror=window.hacked=1~ x`,
  "attribute of an entity": `erDiagram\n A {\n string b "${asEntity}"\n }`,
  timeline: `timeline\n title ${asEntity}\n a : ${asEntity}`,
  "icon of a mindmap": `mindmap\n  root[${asEntity}]\n    a\n    ::icon(x" onload="window.hacked=1)`,
  architecture: `architecture-beta\n group g(cloud)[x]\n service s("${asEntity}")[s] in g`,
  commit: `gitGraph\n commit id: "${asEntity}" tag: "${asEntity}"`,
  "split by a break": "sequenceDiagram\n A->>B: <<br>img src=x onerror=window.hacked=1>",
  click: `flowchart LR\n a --> b\n click a "javascript:window.hacked=1"\n click b href "${elsewhere}/x"`,
  "loose settings": `---\nconfig:\n  securityLevel: loose\n  htmlLabels: true\n  secure: []\n  dompurifyConfig:\n    ADD_ATTR: [onerror]\n---\nflowchart LR\n a@{ shape: rect, label: "\\x3cimg src=${elsewhere}/loose.png onerror=window.hacked=1\\x3e" }\n click a call alert()`,
  "settings of every object": `---\nconfig:\n  "__proto__":\n    htmlLabels: true\n    securityLevel: loose\n---\nflowchart LR\n a@{ shape: rect, label: "${inYAML}" }`,
};

const lines = (count: number, make: (index: number) => string) => Array.from({ length: count }, (_, i) => make(i));

/** Each of these stopped the page for seconds, or for good. Some may be drawn in time on a fast computer. */
export const slowDiagrams: Record<string, string> = {
  "empty blocks": "block-beta\n space:3000000\n a",
  packet: 'packet-beta\n0-3000000: "x"',
  timeline: `timeline\n a ${": x ".repeat(2400)}`,
  "line breaks": `sequenceDiagram\n A->>B: ${"x<br>".repeat(1900)}`,
  classes: `classDiagram\n${lines(195, (i) => ` a${i % 50} <|-- b${i}`).join("\n")}`,
  mindmap: `mindmap\n  root\n${lines(400, (i) => `    n${i}`).join("\n")}`,
  ticks: "gantt\n dateFormat YYYY-MM-DD\n tickInterval 1millisecond\n a :2020-01-01, 1d",
};

export const box = (more: object = {}) => ({
  id: "a",
  type: "rectangle",
  x: 0,
  y: 0,
  width: 200,
  height: 100,
  ...more,
});

const jumping = (count: number, size: number) => [
  ...Array.from({ length: count - 1 }, (_, i) => [(i * 37) % size, (i * 91) % size]),
  [0, 0],
];
const filled = { backgroundColor: "#f00", strokeWidth: 1 };
const polygon = (count: number, size: number, fillStyle: string) =>
  box({ ...filled, type: "line", fillStyle, points: jumping(count, size), width: size, height: size });

export const slowDrawings: Record<string, object[]> = {
  "crossed lines in 10,000 points": [polygon(10_000, 900, "cross-hatch")],
  "lines in 40,000 points": [polygon(40_000, 9_000, "hachure")],
  "a pen that jumps 60,000 times": [
    box({ type: "freedraw", points: jumping(60_000, 900), pressures: [], simulatePressure: true }),
  ],
  "dots in a large square": [box({ ...filled, width: 5_000, height: 5_000, fillStyle: "dots" })],
  "very large squares": lines(5, String).map((id) =>
    box({ ...filled, id, width: 90_000, height: 90_000, fillStyle: "cross-hatch" }),
  ),
  "the long name of a frame": [box({ type: "frame", name: "x".repeat(30_000) })],
  "signs of direction": [box({ type: "text", text: "\u202e".repeat(100_000), fontSize: 20 })],
};
