import { useId, type SVGProps } from 'react';

// The NoPACs mark: an N and a P sharing one stem, drawn as the marks of the
// site's family are: solid ink above the red section line, hatched below it.
// The colors follow the site's theme, so the mark turns with dark mode.
export function Logo(props: SVGProps<SVGSVGElement>) {
  // Several marks can be on one page; each needs ids of its own.
  const id = useId().replace(/:/g, '');
  const ink = 'var(--color-fd-foreground)';
  const glyph = `${id}g`;
  return (
    <svg viewBox="0 0 32 32" role="img" aria-label="NoPACs" {...props}>
      <defs>
        <path
          id={glyph}
          fillRule="evenodd"
          d="M4.5 27V5H9.2L14.8 16.6V5H19.2V27H14.6L8.9 15.4V27Z M19.2 5H23.4C26.8 5 28.6 7.3 28.6 10.2C28.6 13.1 26.8 15.4 23.4 15.4H19.2Z M19.2 8.4H22.9C24.1 8.4 24.7 9.1 24.7 10.2C24.7 11.3 24.1 12 22.9 12H19.2Z"
        />
        <pattern id={`${id}h`} width="3" height="3" patternUnits="userSpaceOnUse" patternTransform="rotate(45)">
          <line x1="0" y1="0" x2="0" y2="3" stroke={ink} strokeWidth="1" />
        </pattern>
        <clipPath id={`${id}a`}>
          <rect width="32" height="16" />
        </clipPath>
        <clipPath id={`${id}b`}>
          <rect y="16" width="32" height="16" />
        </clipPath>
      </defs>
      <rect width="32" height="32" fill="var(--color-fd-background)" />
      <use href={`#${glyph}`} fill={ink} clipPath={`url(#${id}a)`} />
      <use href={`#${glyph}`} fill={`url(#${id}h)`} clipPath={`url(#${id}b)`} />
      <use href={`#${glyph}`} fill="none" stroke={ink} strokeWidth="1" clipPath={`url(#${id}b)`} />
      <line x1="1.5" y1="16" x2="30.5" y2="16" stroke="var(--color-fd-primary)" strokeWidth="1.6" strokeDasharray="5 1.5 1.5 1.5" />
    </svg>
  );
}
