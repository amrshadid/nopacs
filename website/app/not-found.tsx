// SPDX-License-Identifier: Apache-2.0

import Link from 'next/link';
import type { Metadata } from 'next';
import { HomeLayout } from 'fumadocs-ui/layouts/home';
import { baseOptions } from '@/lib/layout.shared';

export const metadata: Metadata = {
  title: 'Page not found',
  robots: { index: false },
};

const ways = [
  { title: 'Home', href: '/', note: 'what nopacs is, and how to install it' },
  { title: 'Why nopacs', href: '/docs/start/why', note: 'what it takes off your hands, and what to build on it' },
  { title: 'Install', href: '/docs/start/install', note: 'the two programs, from source or as a container' },
  { title: 'By role', href: '/docs/use/by-role', note: 'what an administrator, operator, writer or reader does' },
  { title: 'Command line', href: '/docs/use/command-line', note: 'every command and option' },
  { title: 'API', href: '/docs/api/overview', note: 'gRPC, Connect, JSON, DICOMweb and the clients' },
  { title: 'Source and contributing', href: '/docs/develop/source', note: 'a tour of the code, and how to help' },
];

export default function NotFound() {
  return (
    <HomeLayout {...baseOptions()}>
      <main className="mx-auto w-full max-w-3xl px-5 py-16">
        <h1 className="article-title">Page not found</h1>
        <p className="article-intro my-5">Search the documentation or use one of these pages.</p>
        <ul className="divide-y divide-fd-border">
          {ways.map(({ title, href, note }) => (
            <li key={href} className="py-3"><Link href={href} className="font-semibold text-fd-primary">{title}</Link>
              <p className="text-sm text-fd-muted-foreground">{note}</p>
            </li>
          ))}
        </ul>
      </main>
    </HomeLayout>
  );
}
