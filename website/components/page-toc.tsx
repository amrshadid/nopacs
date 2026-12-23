// SPDX-License-Identifier: Apache-2.0

'use client';
// The "On this page" list beside a page, moved only when it has to.
//
// Fumadocs' own list scrolls the section being read to its middle on every
// heading change. On a long page (the command reference has over two hundred
// entries) that made the list slide under the reader all the time, or, where
// a browser cut the many short smooth scrolls short, lag behind the page. This
// list keeps still while the marked section moves down through it; when the
// mark reaches the last visible row (or goes above the first), one smooth
// scroll brings it back to near the top, so the reader sees the list move and
// where it went. Reduced motion: the same move, at once.
//
// The look is Fumadocs' own: the same container, items and classes as its
// default list, without its scroll provider (whose absence is what turns its
// centering off).
import { useEffect, useRef } from 'react';
import { Text } from 'lucide-react';
import { useActiveAnchor, useTOCItems } from 'fumadocs-ui/components/toc';
import { TOCItem, TOCItems } from 'fumadocs-ui/components/toc/default';

// How close to an edge the mark may come before the list moves, and where
// the move puts it, in pixels from the top of the list's box.
const EDGE = 40;
const LAND = 72;

function follow(box: HTMLElement, id: string) {
  const link = box.querySelector<HTMLAnchorElement>(`a[href="#${CSS.escape(id)}"]`);
  if (!link) return;
  const b = box.getBoundingClientRect();
  const r = link.getBoundingClientRect();
  if (r.top >= b.top + EDGE && r.bottom <= b.bottom - EDGE) return;
  const reduce = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
  box.scrollTo({ top: box.scrollTop + (r.top - b.top) - LAND, behavior: reduce ? 'instant' : 'smooth' });
}

/** The page's table of contents, in place of Fumadocs' default one. */
export function PageTOC({ thumbBox = false }: { thumbBox?: boolean }) {
  const items = useTOCItems();
  const active = useActiveAnchor();
  const box = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (active && box.current) follow(box.current, active);
  }, [active]);

  if (items.length === 0) {
    return <div id="nd-toc-placeholder" className="hidden xl:layout:[--fd-toc-width:268px]" />;
  }
  return (
    <div
      id="nd-toc"
      className="sticky top-(--fd-docs-row-1) h-[calc(var(--fd-docs-height)-var(--fd-docs-row-1))] flex flex-col [grid-area:toc] w-(--fd-toc-width) pt-12 pe-4 pb-2 xl:layout:[--fd-toc-width:268px] max-xl:hidden"
    >
      <h3 id="toc-title" className="inline-flex items-center gap-1.5 text-sm text-fd-muted-foreground">
        <Text className="size-4" />
        On this page
      </h3>
      <div
        ref={box}
        className="relative min-h-0 text-sm overflow-x-clip overflow-y-auto overscroll-contain [scrollbar-width:none] mask-[linear-gradient(to_bottom,transparent,white_16px,white_calc(100%-16px),transparent)] py-3 ms-px"
      >
        <TOCItems thumbBox={thumbBox}>
          {items.map((item) => (
            <TOCItem key={item.url} item={item} />
          ))}
        </TOCItems>
      </div>
    </div>
  );
}
