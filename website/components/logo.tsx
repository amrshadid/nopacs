// SPDX-License-Identifier: Apache-2.0

import { useId } from 'react';

// The mark: three stacked layers, the first whole. Its colors are the
// stylesheet's (.mark-N-from and -to), so it follows the page's light or dark
// theme, which an image file cannot: it knows only the system's. The same
// The layers settle into place once when a page opens, and again under the
// pointer (.mark-layer). The same shapes are in docs/images/nopacs.svg and
// nopacs-dark.svg; app/icon.svg is a bolder cut of them for a browser's tab.
export function Logo({ className }: { className?: string }) {
  const id = useId();
  return (
    <svg viewBox="28 20 200 216" className={`mark ${className ?? ''}`} aria-hidden focusable="false">
      <defs>
        <linearGradient id={`${id}0`} gradientUnits="userSpaceOnUse" x1="44" y1="36" x2="212" y2="141">
          <stop className="mark-0-from" />
          <stop offset="1" className="mark-0-to" />
        </linearGradient>
        <linearGradient id={`${id}1`} gradientUnits="userSpaceOnUse" x1="44" y1="130" x2="212" y2="181">
          <stop className="mark-1-from" />
          <stop offset="1" className="mark-1-to" />
        </linearGradient>
        <linearGradient id={`${id}2`} gradientUnits="userSpaceOnUse" x1="44" y1="169" x2="212" y2="220">
          <stop className="mark-2-from" />
          <stop offset="1" className="mark-2-to" />
        </linearGradient>
      </defs>
      <g fill="none" strokeWidth="16" strokeLinecap="round" strokeLinejoin="round">
        <path className="mark-layer" stroke={`url(#${id}0)`} d="M 128 36 L 212 88.7 L 128 141 L 44 88.7 Z" />
        <path className="mark-layer" stroke={`url(#${id}1)`} d="M 45 129.5 L 128 180.5 L 211 129.5" />
        <path className="mark-layer" stroke={`url(#${id}2)`} d="M 45 169 L 128 220 L 211 169" />
      </g>
    </svg>
  );
}
