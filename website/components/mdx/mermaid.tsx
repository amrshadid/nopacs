// SPDX-License-Identifier: Apache-2.0

'use client';
// Renders a ```mermaid code block of the docs as a diagram, in the site's
// light or dark theme. From the renderer Fumadocs documents
// (https://fumadocs.dev/docs/next/markdown/mermaid).
import { type KeyboardEvent, use, useEffect, useId, useRef, useState, useSyncExternalStore } from 'react';
import { Maximize2, X, ZoomIn, ZoomOut } from 'lucide-react';
import { useRouter } from 'next/navigation';

// Options of a diagram: tools false draws it without the zoom and full
// screen buttons (a page's own overview, sized for every screen); links maps
// a flowchart node's id in the chart to the page its box opens; flow moves
// dashes along each arrow from its start to its head, so its way shows, and
// back and forth along an arrow with a head at each end, an exchange.
type Options = { tools?: boolean; flow?: boolean; links?: Record<string, string> };

export function Mermaid({ chart, tools = true, flow = false, links }: { chart: string } & Options) {
  // false on the server and during hydration: the diagram is drawn in the browser.
  const isClient = useSyncExternalStore(
    () => () => {},
    () => true,
    () => false,
  );
  if (!isClient) return null;
  return <MermaidContent chart={chart} tools={tools} flow={flow} links={links} />;
}

const cache = new Map<string, Promise<unknown>>();
function cachePromise<T>(key: string, setPromise: () => Promise<T>): Promise<T> {
  const cached = cache.get(key);
  if (cached) return cached as Promise<T>;
  const promise = setPromise();
  cache.set(key, promise);
  return promise;
}

function subscribeTheme(onChange: () => void) {
  const observer = new MutationObserver(onChange);
  observer.observe(document.documentElement, { attributeFilter: ['class'] });
  return () => observer.disconnect();
}

const sheetLight = {
  background: '#ffffff',
  primaryColor: '#ffffff',
  primaryTextColor: '#202823',
  primaryBorderColor: '#202823',
  secondaryColor: '#eaf1eb',
  secondaryBorderColor: '#395f49',
  secondaryTextColor: '#202823',
  tertiaryColor: '#f2f5f2',
  tertiaryBorderColor: '#6b7a70',
  tertiaryTextColor: '#202823',
  lineColor: '#202823',
  textColor: '#202823',
  edgeLabelBackground: '#ffffff',
  clusterBkg: '#f2f5f2',
  clusterBorder: '#6b7a70',
  noteBkgColor: '#eaf1eb',
  noteBorderColor: '#395f49',
  noteTextColor: '#202823',
  actorBkg: '#ffffff',
  actorBorder: '#202823',
  actorTextColor: '#202823',
  actorLineColor: '#6b7a70',
  signalColor: '#202823',
  signalTextColor: '#202823',
  labelBoxBkgColor: '#ffffff',
  labelBoxBorderColor: '#202823',
  labelTextColor: '#202823',
  loopTextColor: '#202823',
  activationBkgColor: '#dfe9e1',
  activationBorderColor: '#202823',
  sequenceNumberColor: '#ffffff',
  // Table rows of an entity-relationship diagram.
  rowOdd: '#ffffff',
  rowEven: '#f2f5f2',
  attributeBackgroundColorOdd: '#ffffff',
  attributeBackgroundColorEven: '#f2f5f2',
};

const sheetDark = {
  background: '#191d1b',
  primaryColor: '#191d1b',
  primaryTextColor: '#f3f4f6',
  primaryBorderColor: '#f3f4f6',
  secondaryColor: '#273b2d',
  secondaryBorderColor: '#a1b99e',
  secondaryTextColor: '#f3f4f6',
  tertiaryColor: '#202623',
  tertiaryBorderColor: '#adb7b1',
  tertiaryTextColor: '#f3f4f6',
  lineColor: '#f3f4f6',
  textColor: '#f3f4f6',
  edgeLabelBackground: '#191d1b',
  clusterBkg: '#202623',
  clusterBorder: '#adb7b1',
  noteBkgColor: '#273b2d',
  noteBorderColor: '#a1b99e',
  noteTextColor: '#f3f4f6',
  actorBkg: '#191d1b',
  actorBorder: '#f3f4f6',
  actorTextColor: '#f3f4f6',
  actorLineColor: '#adb7b1',
  signalColor: '#f3f4f6',
  signalTextColor: '#f3f4f6',
  labelBoxBkgColor: '#191d1b',
  labelBoxBorderColor: '#f3f4f6',
  labelTextColor: '#f3f4f6',
  loopTextColor: '#f3f4f6',
  activationBkgColor: '#262e29',
  activationBorderColor: '#f3f4f6',
  sequenceNumberColor: '#202823',
  rowOdd: '#191d1b',
  rowEven: '#262e29',
  attributeBackgroundColorOdd: '#191d1b',
  attributeBackgroundColorEven: '#262e29',
};

// The widest a diagram may be drawn before it would shrink to fit the page's
// text column (about 840px) below roughly three quarters of its size.
const WIDE = 1100;
const leftToRight = /^(\s*(?:flowchart|graph)\s+)(LR|RL)\b/m;

type Mermaid = (typeof import('mermaid'))['default'];
type Rendered = Awaited<ReturnType<Mermaid['render']>>;

const naturalWidth = (svg: string) => Number(svg.match(/viewBox="[-\d.]+ [-\d.]+ ([\d.]+)/)?.[1] ?? 0);

// The site's addition to Mermaid's styles: no drop shadows.
const baseCSS = '.node rect, .node polygon, .node circle, .node path, .node ellipse { filter: none !important; }';

// The widest and tallest a label is shared at: a box with a longer label
// keeps its own size rather than grow every box of its diagram to it.
const MAX_LABEL_WIDTH = 240;
const MAX_LABEL_HEIGHT = 140;
const flowchart = /^\s*(?:flowchart|graph)\b/m;
// One line of label text, and the one width every flowchart box's label is
// drawn at, site-wide: diagrams on one page, or side by side, then show boxes
// of one size rather than each its own diagram's widest. Longer text wraps.
// Every box is at least three lines tall for the same reason (a name and a
// two-line note is the common box).
const LINE = 24;
const BOX_WIDTH = 180;
const BOX_MIN_HEIGHT = 3 * LINE;

// A flowchart may hold one box of class "wide" that spans a row of three of
// the others, as a server under its clients does: it is drawn at that width,
// the others no taller than their text, and its arrows straight (straightened).
const wideBox = /^\s*class \w+ wide\s*$/m;
const NODE_GAP = 40;
const PADDING = 14;
const ROW = 3 * (BOX_WIDTH + 2 * PADDING) + 2 * NODE_GAP;
// No opacity on the text: Safari draws such text of a label at the top left of
// the whole diagram.
const wideCSS = `.wide .label foreignObject div { width: ${ROW - 2 * PADDING}px !important; max-width: none !important; } .node rect { rx: 9px; ry: 9px; } small { color: color-mix(in srgb, currentColor 86%, transparent); }`;

type Box = { node: string; width: number; height: number };

// labelBoxes lists a drawn flowchart's rectangles: each node's id in the
// chart's source, and its label's size.
function labelBoxes(svgText: string): Box[] {
  // Parsed as HTML: the labels hold HTML (a <br>, say) that XML refuses.
  const svg = new DOMParser().parseFromString(svgText, 'text/html').querySelector('svg');
  if (!svg) return [];
  return [...svg.querySelectorAll('g.node')].flatMap((g) => {
    const node = g.id.match(/-flowchart-(.+)-\d+$/)?.[1];
    const fo = g.querySelector('foreignObject');
    if (!node || !fo || !g.querySelector(':scope > rect.label-container')) return [];
    return [{ node, width: Number(fo.getAttribute('width')), height: Number(fo.getAttribute('height')) }];
  });
}

// sized draws the chart with the listed nodes' labels at one size. The nodes
// get a class, and the class a size; Mermaid measures a label with the
// diagram's styles applied and lays the chart out with that size, so a box
// sized here is placed as such and nothing overlaps. The text wraps at the
// box's width and sits in its middle. (A directive's CSS is limited: an
// attribute selector in it is dropped, so the nodes are picked by class.)
function sized(chart: string, nodes: string[], width: number, height?: number): string {
  const css = `.gdbox .label foreignObject div { width: ${width}px !important; max-width: none !important; white-space: normal !important; display: flex !important; flex-direction: column; justify-content: center; align-items: center; text-align: center;${height ? ` min-height: ${height}px !important;` : ''} }`;
  return `%%{init: ${JSON.stringify({ themeCSS: `${baseCSS} ${css} ${wideBox.test(chart) ? wideCSS : ''}` })}}%%\n${chart}\n  class ${nodes.join(',')} gdbox`;
}

// sameSizeBoxes draws a flowchart again with every rectangle at the site's
// one box width, so boxes read as a set across diagrams: once at that width
// (their text wraps differently then), and once more for one height, the
// tallest wrapped label's or three lines, whichever is more.
// Diamonds and other shapes keep the size of their own label.
async function sameSizeBoxes(mermaid: Mermaid, id: string, chart: string, out: Rendered): Promise<Rendered> {
  if (!flowchart.test(chart)) return out;
  try {
    const first = labelBoxes(out.svg).filter((b) => b.width > 0 && b.width <= MAX_LABEL_WIDTH);
    if (first.length < 1) return out;
    const nodes = first.map((b) => b.node);
    const wide = await mermaid.render(`${id}w`, sized(chart, nodes, BOX_WIDTH));
    const second = labelBoxes(wide.svg).filter((b) => nodes.includes(b.node) && b.height <= MAX_LABEL_HEIGHT);
    const height = Math.max(wideBox.test(chart) ? 0 : BOX_MIN_HEIGHT, ...second.map((b) => Math.ceil(b.height)));
    const even = await mermaid.render(`${id}h`, sized(chart, nodes, BOX_WIDTH, height));
    return wideBox.test(chart) ? straightened(even, chart) : even;
  } catch (err) {
    // The first drawing stands; the boxes keep their own sizes.
    console.warn('mermaid: same-size boxes:', err);
    return out;
  }
}

// straightened draws the wide box's arrows straight up and down. Mermaid aims
// an arrow at the middle of a box, so one that comes from the side of a wide
// box bends towards it; here it keeps the place of its narrow end.
function straightened(out: Rendered, chart: string): Rendered {
  const wide = chart.match(/^\s*class (\w+) wide\s*$/m)?.[1];
  const svg = new DOMParser().parseFromString(out.svg, 'text/html').querySelector('svg');
  if (!wide || !svg) return out;
  for (const path of svg.querySelectorAll('path[data-id]')) {
    const [, from, to] = path.getAttribute('data-id')?.match(/^L_(\w+)_(\w+)_\d+$/) ?? [];
    const points = path.getAttribute('d')?.match(/-?[\d.]+/g)?.map(Number);
    if (!points || points.length < 4 || (from !== wide && to !== wide)) continue;
    const x = to === wide ? points[0] : points[points.length - 2];
    path.setAttribute('d', `M${x},${points[1]}L${x},${points[points.length - 1]}`);
  }
  return { ...out, svg: svg.outerHTML };
}

// sameSizeActors draws a sequence diagram again with every participant's box
// as wide as the widest: Mermaid draws them at sequence.width and widens one
// whose name is longer, so that setting at the widest width evens them out.
const sequence = /^\s*sequenceDiagram\b/m;
async function sameSizeActors(mermaid: Mermaid, id: string, chart: string, out: Rendered): Promise<Rendered> {
  if (!sequence.test(chart)) return out;
  const widths = [...out.svg.matchAll(/<rect[^>]*class="actor actor-top"[^>]*>/g)].map((m) => Number(m[0].match(/width="([\d.]+)"/)?.[1] ?? 0));
  if (widths.length < 2) return out;
  const widest = Math.ceil(Math.max(...widths));
  if (widths.every((w) => Math.ceil(w) >= widest - 1)) return out;
  try {
    return await mermaid.render(id, `%%{init: {"sequence": {"width": ${widest}}}}%%\n${chart}`);
  } catch (err) {
    console.warn('mermaid: same-size participants:', err);
    return out;
  }
}

// sameSizeClasses draws a class diagram again with every class's box as wide
// as the widest: a box is sized to its title, so the titles are given one
// width.
const classDiagram = /^\s*classDiagram\b/m;
async function sameSizeClasses(mermaid: Mermaid, id: string, chart: string, out: Rendered): Promise<Rendered> {
  if (!classDiagram.test(chart)) return out;
  const svg = new DOMParser().parseFromString(out.svg, 'text/html').querySelector('svg');
  const widths = [...(svg?.querySelectorAll('g.node .label-group foreignObject') ?? [])].map((fo) => Number(fo.getAttribute('width')));
  if (widths.length < 2) return out;
  const widest = Math.ceil(Math.max(...widths));
  if (widths.every((w) => Math.ceil(w) >= widest - 1)) return out;
  const css = `.label-group foreignObject div { width: ${widest}px !important; max-width: none !important; text-align: center !important; }`;
  try {
    return await mermaid.render(id, `%%{init: ${JSON.stringify({ themeCSS: `${baseCSS} ${css}` })}}%%\n${chart}`);
  } catch (err) {
    console.warn('mermaid: same-size classes:', err);
    return out;
  }
}

// renderReadable draws a chart so its text stays legible: a left-to-right
// flowchart too wide for the column is drawn top to bottom instead, and no
// diagram is scaled below 80% of its size, 55% on a phone (past that it
// scrolls, and says so).
async function renderReadable(mermaid: Mermaid, id: string, chart: string): Promise<Rendered | null> {
  let out: Rendered;
  try {
    out = await mermaid.render(id, chart);
  } catch (err) {
    // A chart that does not parse is shown as its source, not left to break the page.
    console.error('mermaid:', err);
    document.getElementById(`d${id}`)?.remove();
    return null;
  }
  out = await sameSizeBoxes(mermaid, `${id}-eq`, chart, out);
  out = await sameSizeActors(mermaid, `${id}-sq`, chart, out);
  out = await sameSizeClasses(mermaid, `${id}-cl`, chart, out);
  if (leftToRight.test(chart) && naturalWidth(out.svg) > WIDE) {
    chart = chart.replace(leftToRight, '$1TB');
    out = await mermaid.render(`${id}-tb`, chart);
    out = await sameSizeBoxes(mermaid, `${id}-tb-eq`, chart, out);
  }
  const width = naturalWidth(out.svg);
  if (width > 0) {
    out = {
      ...out,
      // --natural-width: how small the CSS lets it be drawn (80% of this, 55%
      // on a phone), past which it scrolls instead.
      // A chart with a wide box is an overview: it is let shrink to fit a phone.
      svg: out.svg.replace(/style="max-width: ([\d.]+)px;"/, (_, w) => `style="max-width: ${w}px; --natural-width: ${Math.round(width * (wideBox.test(chart) ? 0.8 : 1))};"`),
    };
  }
  return out;
}

// Some source diagrams include explicit emphasis colours. Map them along
// with the renderer palette so those labels remain readable in either theme.
const darkGreens = [
  ['#e5f2e9', '#273b2d'], ['#86af94', '#6b8f78'], ['#29533b', '#e0eee3'],
  ['#eff4f0', '#202623'], ['#a5b7aa', '#5d6b62'], ['#263e30', '#e3ebe5'],
  ['#577863', '#8fae99'],
];

function forTheme(svg: string, theme: 'dark' | 'default') {
  const colors = theme === 'dark' ? sheetDark : sheetLight;
  if (theme === 'dark') {
    // The green boxes of the overview chart, on a dark page.
    for (const [light, dark] of darkGreens) {
      const [r, g, b] = [1, 3, 5].map((i) => parseInt(light.slice(i, i + 2), 16));
      svg = svg.replaceAll(light, dark).replaceAll(`rgb(${r}, ${g}, ${b})`, dark);
    }
  }
  return svg
    .replace(/#f3e9e6/gi, colors.secondaryColor)
    .replace(/#c8201a/gi, colors.secondaryBorderColor)
    .replace(/color:\s*(?:#141414|rgb\(20, 20, 20\))/gi, `color: ${colors.textColor}`);
}

function MermaidContent({ chart, tools, flow, links }: { chart: string } & Options) {
  const id = useId();
  const theme = useSyncExternalStore<'dark' | 'default'>(
    subscribeTheme,
    () => (document.documentElement.classList.contains('dark') ? 'dark' : 'default'),
    () => 'default',
  );
  const { default: mermaid } = use(cachePromise('mermaid', () => import('mermaid')));
  mermaid.initialize({
    startOnLoad: false,
    securityLevel: 'strict',
    fontFamily: 'inherit',
    themeCSS: baseCSS,
    theme: 'base',
    // The flat look: Mermaid 12's default 'neo' adds drop shadows and tinted edges.
    look: 'classic',
    themeVariables: { ...(theme === 'dark' ? sheetDark : sheetLight), fontSize: '16px' },
    // One set of spacings for every diagram of the site, so boxes and gaps
    // look the same from page to page.
    flowchart: { curve: 'linear', htmlLabels: true, padding: PADDING, nodeSpacing: NODE_GAP, rankSpacing: 50, wrappingWidth: 220, useMaxWidth: true },
    sequence: { wrap: true, width: 170, height: 48, actorMargin: 40, boxMargin: 10, messageMargin: 36, useMaxWidth: true },
    state: { nodeSpacing: 40, rankSpacing: 50, padding: 14, useMaxWidth: true },
    er: { minEntityWidth: 140, minEntityHeight: 60, entityPadding: 14, useMaxWidth: true },
  });
  const rendered = use(
    cachePromise(`${chart}-${theme}`, () => renderReadable(mermaid, id.replaceAll(':', ''), chart.replaceAll('\\n', '\n'))),
  );
  if (!rendered) {
    return (
      <pre className="my-6 overflow-x-auto rounded-lg border border-fd-border bg-fd-muted p-3 font-mono text-[0.8125rem]">
        <code>{chart}</code>
      </pre>
    );
  }
  return <Drawn svg={forTheme(rendered.svg, theme)} bindFunctions={rendered.bindFunctions} tools={tools} flow={flow} links={links} />;
}

// The steps of the zoom buttons, as fractions of the diagram's own size.
const ZOOMS = [0.5, 0.75, 1, 1.25, 1.5, 2, 3, 4];
const naturalSize = (svg: string) => {
  const m = svg.match(/viewBox="[-\d.]+ [-\d.]+ ([\d.]+) ([\d.]+)"/);
  return m ? { width: Number(m[1]), height: Number(m[2]) } : { width: 0, height: 0 };
};
const zoomIn = (z: number) => ZOOMS.find((s) => s > z + 0.001) ?? z;
const zoomOut = (z: number) => [...ZOOMS].reverse().find((s) => s < z - 0.001) ?? z;

// linked makes the boxes of the listed nodes open their pages: a link to
// the keyboard and a screen reader too (role, a name from the box's text,
// Enter), not only to a pointer. Mermaid's own click directive needs its
// loose security level, which would let a chart run script; the site keeps
// strict and adds the links itself. It returns the function that removes them.
function linked(box: HTMLElement, links: Record<string, string>, go: (href: string) => void): () => void {
  const undo: (() => void)[] = [];
  for (const g of box.querySelectorAll<SVGGElement>('g.node')) {
    const node = g.id.match(/-flowchart-(.+)-\d+$/)?.[1];
    const href = node ? links[node] : undefined;
    if (!href) continue;
    // The box's title (its bold line) names the link; the whole text runs
    // its lines together, a <br> having no text.
    const name = (g.querySelector('b')?.textContent ?? g.textContent ?? '').replace(/\s+/g, ' ').trim();
    g.setAttribute('role', 'link');
    g.setAttribute('tabindex', '0');
    g.setAttribute('aria-label', `${name}: open its documentation`);
    g.classList.add('mermaid-link');
    const click = () => go(href);
    const key = (e: globalThis.KeyboardEvent) => {
      if (e.key === 'Enter') go(href);
    };
    g.addEventListener('click', click);
    g.addEventListener('keydown', key);
    undo.push(() => {
      g.removeEventListener('click', click);
      g.removeEventListener('keydown', key);
    });
  }
  return () => undo.forEach((f) => f());
}

// pannable lets a scrolling frame be moved by dragging it, as a map is (a
// mouse or a pen; a finger scrolls it natively), and zoomed by Ctrl or Cmd
// and the wheel, a plain wheel still scrolling the page. It returns the
// function that removes it.
function pannable(frame: HTMLElement, onWheelZoom: (bigger: boolean) => void): () => void {
  let from: { x: number; y: number; left: number; top: number } | null = null;
  const wheel = (e: WheelEvent) => {
    if (!e.ctrlKey && !e.metaKey) return;
    e.preventDefault();
    onWheelZoom(e.deltaY < 0);
  };
  const down = (e: PointerEvent) => {
    if (e.button !== 0 || e.pointerType === 'touch') return;
    from = { x: e.clientX, y: e.clientY, left: frame.scrollLeft, top: frame.scrollTop };
    frame.setPointerCapture(e.pointerId);
    frame.classList.add('dragging');
  };
  const move = (e: PointerEvent) => {
    if (!from) return;
    frame.scrollLeft = from.left - (e.clientX - from.x);
    frame.scrollTop = from.top - (e.clientY - from.y);
  };
  const up = () => {
    from = null;
    frame.classList.remove('dragging');
  };
  frame.addEventListener('wheel', wheel, { passive: false });
  frame.addEventListener('pointerdown', down);
  frame.addEventListener('pointermove', move);
  frame.addEventListener('pointerup', up);
  frame.addEventListener('pointercancel', up);
  return () => {
    frame.removeEventListener('wheel', wheel);
    frame.removeEventListener('pointerdown', down);
    frame.removeEventListener('pointermove', move);
    frame.removeEventListener('pointerup', up);
    frame.removeEventListener('pointercancel', up);
  };
}

// drawAt draws a frame's diagram at a zoom, keeping the point at the frame's
// middle where it was, so a step in or out does not jump to a corner.
function drawAt(frame: HTMLElement, width: number) {
  const drawn = frame.querySelector('svg');
  if (!drawn) return;
  const before = drawn.getBoundingClientRect().width || 1;
  const cx = (frame.scrollLeft + frame.clientWidth / 2) / before;
  const cy = (frame.scrollTop + frame.clientHeight / 2) / before;
  drawn.style.width = `${Math.round(width)}px`;
  drawn.style.maxWidth = 'none';
  drawn.style.minWidth = '0';
  frame.scrollLeft = cx * width - frame.clientWidth / 2;
  frame.scrollTop = cy * width - frame.clientHeight / 2;
}

// Drawn shows a drawn diagram with buttons to zoom it and to open it on the
// whole screen, and under it a line saying it scrolls when it is wider than
// the column: on a phone nothing else shows it goes on. zoom null is the
// page's own fit; a number draws it at that fraction of its own size, inside
// a frame that keeps the size of the fit, so the page around it never moves:
// the diagram is scrolled or dragged within it.
function Drawn({ svg, bindFunctions, tools = true, flow = false, links }: { svg: string; bindFunctions?: (element: Element) => void } & Options) {
  const ref = useRef<HTMLDivElement>(null);
  const router = useRouter();
  useEffect(() => {
    const box = ref.current;
    if (box && links) return linked(box, links, (href) => router.push(href));
  }, [svg, links, router]);
  const [scrolls, setScrolls] = useState(false);
  const [zoom, setZoom] = useState<number | null>(null);
  const [full, setFull] = useState(false);
  const size = naturalSize(svg);
  useEffect(() => {
    const box = ref.current;
    if (!box) return;
    bindFunctions?.(box);
    const measure = () => setScrolls(box.scrollWidth > box.clientWidth + 2);
    measure();
    // Much wider than the column: open on its middle, where the main line of
    // the chart runs, not on an empty left edge.
    const extra = box.scrollWidth - box.clientWidth;
    if (extra > box.clientWidth * 0.15) box.scrollLeft = extra / 2;
    const observer = new ResizeObserver(measure);
    observer.observe(box);
    return () => observer.disconnect();
  }, [svg, bindFunctions]);
  useEffect(() => {
    const box = ref.current;
    const drawn = box?.querySelector('svg');
    if (!box || !drawn) return;
    if (zoom === null) {
      box.classList.remove('zoomed');
      box.style.height = '';
      drawn.style.width = drawn.style.maxWidth = drawn.style.minWidth = '';
      return;
    }
    if (!box.classList.contains('zoomed')) {
      // The frame is fixed at the size the fit is drawn at, before it changes.
      box.style.height = `${box.getBoundingClientRect().height}px`;
      box.classList.add('zoomed');
    }
    drawAt(box, size.width * zoom);
  }, [zoom, svg, size.width]);
  // The zoom a step starts from when the page's fit is shown: the size it is drawn at now.
  const current = () => {
    const drawn = ref.current?.querySelector('svg');
    return zoom ?? (drawn && size.width ? drawn.getBoundingClientRect().width / size.width : 1);
  };
  const zoomRef = useRef(current);
  zoomRef.current = current;
  useEffect(() => {
    const box = ref.current;
    if (!box || !tools) return;
    return pannable(box, (bigger) => setZoom(Math.min(4, Math.max(0.25, zoomRef.current() * (bigger ? 1.1 : 1 / 1.1)))));
  }, [tools]);
  return (
    <div className="mermaid-figure my-6">
      {tools && (
        <DiagramTools
          label={zoom === null ? 'Fit' : `${Math.round(zoom * 100)}%`}
          onOut={() => setZoom(zoomOut(current()))}
          onIn={() => setZoom(zoomIn(current()))}
          onFit={() => setZoom(null)}
          onFull={() => setFull(true)}
        />
      )}
      <div ref={ref} className={`mermaid-diagram flex justify-center-safe overflow-x-auto${flow ? ' mermaid-flow' : ''}`} dangerouslySetInnerHTML={{ __html: svg }} />
      {scrolls && zoom === null && <p className="mermaid-scroll-hint">Scroll for the whole diagram →</p>}
      {full && <FullScreen svg={svg} size={size} onClose={() => setFull(false)} />}
    </div>
  );
}

function DiagramTools(props: { label: string; onOut: () => void; onIn: () => void; onFit: () => void; onFull?: () => void; onClose?: () => void }) {
  return (
    <div className="mermaid-tools" role="toolbar" aria-label="Diagram">
      <button type="button" onClick={props.onOut} aria-label="Zoom out" title="Zoom out (−)"><ZoomOut aria-hidden /></button>
      <button type="button" onClick={props.onFit} aria-label="Fit to the view" title="Fit to the view (0)" className="mermaid-zoom-label">{props.label}</button>
      <button type="button" onClick={props.onIn} aria-label="Zoom in" title="Zoom in (+)"><ZoomIn aria-hidden /></button>
      {props.onFull && <button type="button" onClick={props.onFull} aria-label="Open on the whole screen" title="Full screen"><Maximize2 aria-hidden /></button>}
      {props.onClose && <button type="button" onClick={props.onClose} aria-label="Close" title="Close (Esc)"><X aria-hidden /></button>}
    </div>
  );
}

// FullScreen shows the diagram on the whole window, in a modal dialog (it
// works where the Fullscreen API does not, on an iPhone among them): it opens
// fitted to the window, zooms with the buttons, + and −, or Ctrl/⌘ and the
// wheel, pans by dragging or scrolling, and closes with Esc or the button.
function FullScreen({ svg, size, onClose }: { svg: string; size: { width: number; height: number }; onClose: () => void }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const pane = useRef<HTMLDivElement>(null);
  const [zoom, setZoom] = useState(1);
  const [fit, setFit] = useState(1);
  useEffect(() => {
    const d = dialog.current;
    const p = pane.current;
    if (!d || !p) return;
    d.showModal();
    const fitted = size.width && size.height ? Math.min((p.clientWidth - 48) / size.width, (p.clientHeight - 48) / size.height, 4) : 1;
    setFit(fitted);
    setZoom(fitted);
  }, [size.width, size.height]);
  useEffect(() => {
    if (pane.current) drawAt(pane.current, size.width * zoom);
  }, [zoom, size.width]);
  useEffect(() => {
    const p = pane.current;
    if (!p) return;
    return pannable(p, (bigger) => setZoom((z) => Math.min(4, Math.max(0.1, z * (bigger ? 1.1 : 1 / 1.1)))));
  }, []);
  const keys = (e: KeyboardEvent) => {
    if (e.key === '+' || e.key === '=') setZoom((z) => zoomIn(z));
    else if (e.key === '-' || e.key === '_') setZoom((z) => zoomOut(z));
    else if (e.key === '0') setZoom(fit);
    else return;
    e.preventDefault();
  };
  return (
    <dialog ref={dialog} className="mermaid-full" aria-label="Diagram" onClose={onClose} onCancel={onClose} onKeyDown={keys}>
      <DiagramTools
        label={`${Math.round(zoom * 100)}%`}
        onOut={() => setZoom((z) => zoomOut(z))}
        onIn={() => setZoom((z) => zoomIn(z))}
        onFit={() => setZoom(fit)}
        onClose={() => dialog.current?.close()}
      />
      <div ref={pane} className="mermaid-full-pane mermaid-diagram" dangerouslySetInnerHTML={{ __html: svg }} />
    </dialog>
  );
}
