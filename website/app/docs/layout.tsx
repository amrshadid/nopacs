// SPDX-License-Identifier: Apache-2.0

import type { Node, Root } from 'fumadocs-core/page-tree';
import { source } from '@/lib/source';
import { DocsLayout } from 'fumadocs-ui/layouts/docs';
import { baseOptions } from '@/lib/layout.shared';
import { SidebarFollow } from '@/components/sidebar-follow';

// The sidebar's groups (Use, Deploy, ...) are headings in the navigation
// file; here each heading and the pages under it become one folder that
// opens and closes. Fumadocs opens the folder that holds the page being read.
function grouped(tree: Root): Root {
  const children: Node[] = [];
  let folder: Extract<Node, { type: 'folder' }> | undefined;
  for (const node of tree.children) {
    if (node.type === 'separator') {
      folder = { type: 'folder', name: node.name, children: [] };
      children.push(folder);
    } else if (folder) {
      folder.children.push(node);
    } else {
      children.push(node);
    }
  }
  return { ...tree, children };
}

export default function Layout({ children }: LayoutProps<'/docs'>) {
  return (
    <DocsLayout tree={grouped(source.getPageTree())} {...baseOptions()}>
      <SidebarFollow />
      {children}
    </DocsLayout>
  );
}
