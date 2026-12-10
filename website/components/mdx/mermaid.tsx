'use client';
// Renders a ```mermaid code block of the docs as a diagram, in the site's
// light or dark theme. From the renderer Fumadocs documents
// (https://fumadocs.dev/docs/next/markdown/mermaid).
import { use, useEffect, useId, useRef, useState, useSyncExternalStore } from 'react';

export function Mermaid({ chart }: { chart: string }) {
  // false on the server and during hydration: the diagram is drawn in the browser.
  const isClient = useSyncExternalStore(
    () => () => {},
    () => true,
    () => false,
  );
  if (!isClient) return null;
  return <MermaidContent chart={chart} />;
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
  primaryTextColor: '#19324c',
  primaryBorderColor: '#19324c',
  secondaryColor: '#e9f1ff',
  secondaryBorderColor: '#3566b4',
  secondaryTextColor: '#19324c',
  tertiaryColor: '#f2f6fb',
  tertiaryBorderColor: '#556e89',
  tertiaryTextColor: '#19324c',
  lineColor: '#19324c',
  textColor: '#19324c',
  edgeLabelBackground: '#ffffff',
  clusterBkg: '#f2f6fb',
  clusterBorder: '#556e89',
  noteBkgColor: '#e9f1ff',
  noteBorderColor: '#3566b4',
  noteTextColor: '#19324c',
  actorBkg: '#ffffff',
  actorBorder: '#19324c',
  actorTextColor: '#19324c',
  actorLineColor: '#556e89',
  signalColor: '#19324c',
  signalTextColor: '#19324c',
  labelBoxBkgColor: '#ffffff',
  labelBoxBorderColor: '#19324c',
  labelTextColor: '#19324c',
  loopTextColor: '#19324c',
  activationBkgColor: '#dce8f6',
  activationBorderColor: '#19324c',
  sequenceNumberColor: '#ffffff',
  // Table rows of an entity-relationship diagram.
  rowOdd: '#ffffff',
  rowEven: '#f2f6fb',
  attributeBackgroundColorOdd: '#ffffff',
  attributeBackgroundColorEven: '#f2f6fb',
};

const sheetDark = {
  background: '#152237',
  primaryColor: '#152237',
  primaryTextColor: '#e7efff',
  primaryBorderColor: '#e7efff',
  secondaryColor: '#203758',
  secondaryBorderColor: '#90baff',
  secondaryTextColor: '#e7efff',
  tertiaryColor: '#141514',
  tertiaryBorderColor: '#b0c0d6',
  tertiaryTextColor: '#e7efff',
  lineColor: '#e7efff',
  textColor: '#e7efff',
  edgeLabelBackground: '#152237',
  clusterBkg: '#141514',
  clusterBorder: '#b0c0d6',
  noteBkgColor: '#203758',
  noteBorderColor: '#90baff',
  noteTextColor: '#e7efff',
  actorBkg: '#152237',
  actorBorder: '#e7efff',
  actorTextColor: '#e7efff',
  actorLineColor: '#b0c0d6',
  signalColor: '#e7efff',
  signalTextColor: '#e7efff',
  labelBoxBkgColor: '#152237',
  labelBoxBorderColor: '#e7efff',
  labelTextColor: '#e7efff',
  loopTextColor: '#e7efff',
  activationBkgColor: '#203049',
  activationBorderColor: '#e7efff',
  sequenceNumberColor: '#19324c',
  rowOdd: '#152237',
  rowEven: '#203049',
  attributeBackgroundColorOdd: '#152237',
  attributeBackgroundColorEven: '#203049',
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
  return `%%{init: ${JSON.stringify({ themeCSS: `${baseCSS} ${css}` })}}%%\n${chart}\n  class ${nodes.join(',')} gdbox`;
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
    const height = Math.max(BOX_MIN_HEIGHT, ...second.map((b) => Math.ceil(b.height)));
    return await mermaid.render(`${id}h`, sized(chart, nodes, BOX_WIDTH, height));
  } catch (err) {
    // The first drawing stands; the boxes keep their own sizes.
    console.warn('mermaid: same-size boxes:', err);
    return out;
  }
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
      svg: out.svg.replace(/style="max-width: ([\d.]+)px;"/, (_, w) => `style="max-width: ${w}px; --natural-width: ${Math.round(width)};"`),
    };
  }
  return out;
}

// Some source diagrams include explicit emphasis colours. Map them along
// with the renderer palette so those labels remain readable in either theme.
function forTheme(svg: string, theme: 'dark' | 'default') {
  const colors = theme === 'dark' ? sheetDark : sheetLight;
  return svg
    .replace(/#f3e9e6/gi, colors.secondaryColor)
    .replace(/#c8201a/gi, colors.secondaryBorderColor)
    .replace(/color:\s*(?:#141414|rgb\(20, 20, 20\))/gi, `color: ${colors.textColor}`);
}

function MermaidContent({ chart }: { chart: string }) {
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
    flowchart: { curve: 'linear', htmlLabels: true, padding: 14, nodeSpacing: 40, rankSpacing: 50, wrappingWidth: 220, useMaxWidth: true },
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
  return <Drawn svg={forTheme(rendered.svg, theme)} bindFunctions={rendered.bindFunctions} />;
}

// Drawn shows a drawn diagram, and under it a line saying it scrolls when it
// is wider than the column: on a phone nothing else shows it goes on.
function Drawn({ svg, bindFunctions }: { svg: string; bindFunctions?: (element: Element) => void }) {
  const ref = useRef<HTMLDivElement>(null);
  const [scrolls, setScrolls] = useState(false);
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
  return (
    <div className="my-6">
      <div ref={ref} className="mermaid-diagram flex justify-center-safe overflow-x-auto" dangerouslySetInnerHTML={{ __html: svg }} />
      {scrolls && <p className="mermaid-scroll-hint">Scroll for the whole diagram →</p>}
    </div>
  );
}
