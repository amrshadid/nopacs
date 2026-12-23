// SPDX-License-Identifier: Apache-2.0

'use client';
// Keeps the sidebar as the reader left it.
//
// The page being read: after a search result or a link in the text opens
// another page, Fumadocs marks it in the sidebar but scrolls before its folder
// has finished opening, so the page can sit cut off at the edge or out of
// view. This brings it into view once the folder is open, at once and not
// animated: a smooth scroll on every page change read as the menu rolling
// under the pointer. A page chosen in the sidebar itself is already where the
// reader looked, so the sidebar is left exactly as it is.
//
// Closed stays closed: Fumadocs holds the collapsed sidebar in memory only, so
// a page that loads afresh (or comes back from the home page) opened it again.
// The choice is kept in localStorage and restored.
import { usePathname } from 'next/navigation';
import { useEffect, useRef } from 'react';
import { useSidebar } from 'fumadocs-ui/layouts/docs/slots/sidebar';

const COLLAPSED = 'nopacs:sidebar-collapsed';

function scroller(el: Element): HTMLElement | null {
  for (let p = el.parentElement; p; p = p.parentElement) {
    const { overflowY } = getComputedStyle(p);
    if ((overflowY === 'auto' || overflowY === 'scroll') && p.scrollHeight > p.clientHeight) return p;
  }
  return null;
}

function reveal() {
  // The page's own entry, not a section link at the top ("Packages") that is
  // marked current for every page under it.
  const here = location.pathname.replace(/\/$/, '');
  const link = [...document.querySelectorAll<HTMLAnchorElement>('#nd-sidebar a[aria-current="page"]')].find(
    (a) => new URL(a.href).pathname.replace(/\/$/, '') === here,
  );
  if (!link) return;
  const box = scroller(link);
  if (!box) return;
  const r = link.getBoundingClientRect();
  const b = box.getBoundingClientRect();
  // Wholly in view with a margin: leave the sidebar where the reader put it.
  if (r.top >= b.top + 24 && r.bottom <= b.bottom - 24) return;
  box.scrollTo({ top: box.scrollTop + (r.top - b.top) - (b.height - r.height) / 2, behavior: 'instant' });
}

export function SidebarFollow() {
  const pathname = usePathname();
  const fromSidebar = useRef(false);
  const { collapsed, setCollapsed } = useSidebar();
  const restored = useRef(false);

  useEffect(() => {
    if (restored.current) {
      try {
        localStorage.setItem(COLLAPSED, collapsed ? '1' : '0');
      } catch {
        // Storage refused (private mode): the choice lasts for this page only.
      }
      return;
    }
    restored.current = true;
    try {
      if (localStorage.getItem(COLLAPSED) === '1' && !collapsed) setCollapsed(true);
    } catch {
      // As above.
    }
  }, [collapsed, setCollapsed]);

  useEffect(() => {
    // A click inside the sidebar marks the next page change as the reader's
    // own choice there.
    const sidebar = document.getElementById('nd-sidebar');
    const mark = (e: Event) => {
      if ((e.target as Element | null)?.closest('a')) fromSidebar.current = true;
    };
    sidebar?.addEventListener('click', mark, true);
    return () => sidebar?.removeEventListener('click', mark, true);
  }, []);

  useEffect(() => {
    if (fromSidebar.current) {
      fromSidebar.current = false;
      return;
    }
    // Once soon, and again after a folder's opening animation has ended.
    const timers = [100, 400].map((ms) => window.setTimeout(reveal, ms));
    return () => timers.forEach((t) => window.clearTimeout(t));
  }, [pathname]);
  return null;
}
