// SPDX-License-Identifier: Apache-2.0

import type { BaseLayoutProps } from 'fumadocs-ui/layouts/shared';
import { BookOpen, Braces, GitPullRequest, Rocket, ScrollText, SquareTerminal } from 'lucide-react';
import { Logo } from '@/components/logo';
import { appName, gitConfig } from './shared';

export function baseOptions(): BaseLayoutProps {
  return {
    nav: {
      title: (
        <span className="inline-flex items-center gap-2 text-base font-semibold tracking-tight">
          <Logo className="size-7" />
          <span className="brand-name">{appName}</span><span className="brand-docs">Docs</span>
        </span>
      ),
    },
    links: [
      { text: 'Guides', url: '/docs', icon: <BookOpen />, active: 'none' },
      { text: 'Install', url: '/docs/start/install', icon: <Rocket />, active: 'nested-url' },
      { text: 'Commands', url: '/docs/use/command-line', icon: <SquareTerminal />, active: 'nested-url' },
      { text: 'API', url: '/docs/api/overview', icon: <Braces />, active: 'nested-url' },
      { text: 'Conformance', url: '/docs/reference/conformance', icon: <ScrollText />, active: 'nested-url' },
      { text: 'Contribute', url: '/docs/develop/contributing', icon: <GitPullRequest />, active: 'nested-url' },
    ],
    githubUrl: `https://github.com/${gitConfig.user}/${gitConfig.repo}`,
  };
}
