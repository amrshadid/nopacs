// SPDX-License-Identifier: Apache-2.0

import defaultMdxComponents from 'fumadocs-ui/mdx';
import type { MDXComponents } from 'mdx/types';
import type { ImgHTMLAttributes } from 'react';
import { basePath } from '@/lib/shared';
import { Mermaid } from './mdx/mermaid';

// A plain image that carries the site's base path: next/image does not add it
// to a file in public/ when the site is exported, and the docs' own images
// live there.
// The MDX build turns a Markdown image into an imported file, an object whose
// src is the file's URL, so both forms are read.
type Source = string | Blob | { src: string } | undefined;
function Img({ src, alt, ...props }: Omit<ImgHTMLAttributes<HTMLImageElement>, 'src'> & { src?: Source }) {
  const raw = typeof src === 'object' && src !== null && 'src' in src ? src.src : src;
  const url = typeof raw === 'string' && raw.startsWith('/') && !raw.startsWith(`${basePath}/`) ? `${basePath}${raw}` : raw;
  // eslint-disable-next-line @next/next/no-img-element
  return <img src={url} alt={alt ?? ''} loading="lazy" className="h-auto max-w-full rounded-lg border border-fd-border" {...props} />;
}

export function getMDXComponents(components?: MDXComponents) {
  return {
    ...defaultMdxComponents,
    Mermaid,
    img: Img,
    ...components,
  } satisfies MDXComponents;
}

export const useMDXComponents = getMDXComponents;

declare global {
  type MDXProvidedComponents = ReturnType<typeof getMDXComponents>;
}
