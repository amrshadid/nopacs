// SPDX-License-Identifier: Apache-2.0

'use client';

import { useEffect } from 'react';

// Spotlight lets a soft light follow the pointer over each area the selector
// names (a set of cards, gaps and all): it sets --spot-x and --spot-y, the
// pointer's place in the window, on the area under it, and the site's styles
// draw the light there, past the area's edges too. One listener on the
// document serves every area, and a touch screen, with no pointer to
// follow, never sets them.
export function Spotlight({ selector }: { selector: string }) {
  useEffect(() => {
    let frame = 0;
    const move = (e: PointerEvent) => {
      if (e.pointerType === 'touch') return;
      const area = (e.target as Element | null)?.closest<HTMLElement>(selector);
      if (!area) return;
      cancelAnimationFrame(frame);
      // Once a frame at most: a pointer reports far more often than the
      // screen draws.
      frame = requestAnimationFrame(() => {
        area.style.setProperty('--spot-x', `${e.clientX}px`);
        area.style.setProperty('--spot-y', `${e.clientY}px`);
      });
    };
    document.addEventListener('pointermove', move, { passive: true });
    return () => {
      cancelAnimationFrame(frame);
      document.removeEventListener('pointermove', move);
    };
  }, [selector]);
  return null;
}
