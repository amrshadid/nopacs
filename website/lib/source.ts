// SPDX-License-Identifier: Apache-2.0

import { llms, loader } from 'fumadocs-core/source';
import { docsRoute, siteUrl } from './shared';
import { defineDocs } from 'fumadocs-mdx/macro';
import { metaSchema, pageSchema } from 'fumadocs-core/source/schema';
import { applyMdxPreset } from 'fumadocs-mdx/config';
import { remarkMdxMermaid } from 'fumadocs-core/mdx-plugins/remark-mdx-mermaid';
import { remarkGithubAlerts } from './remark/github-alerts';

const docs = defineDocs({
  dir: 'content/docs',
  docs: {
    // summary: the line a search engine shows under the page's link, at most
    // 160 characters (written by scripts/sync-docs.mjs); the description is
    // the opening paragraph shown under the title, which may run longer.
    schema: pageSchema.extend({ summary: pageSchema.shape.description }),
    // ```mermaid blocks become diagrams; GitHub's > [!NOTE] alerts, callouts.
    mdxOptions: applyMdxPreset({
      remarkPlugins: (defaults) => [remarkGithubAlerts, remarkMdxMermaid, ...defaults],
    }),
    postprocess: {
      includeProcessedMarkdown: true,
    },
  },
  meta: {
    schema: metaSchema,
  },
});

// See https://fumadocs.dev/docs/headless/source-api for more info
export const source = loader({
  baseUrl: docsRoute,
  source: docs.toFumadocsSource(),
  plugins: [],
});

// llms.txt and llms-full.txt, for language models (https://llmstxt.org).
// Links are absolute, with the base path the site is served under: a reader
// of the file alone (an assistant given its URL) has no page to resolve a
// relative link against, and a root-relative one would miss the base path.
export const docsLlms = llms(source, {
  // A page's own links to the site ("](/docs/...)", "](/images/...)") are
  // made absolute too.
  renderPage: async (page) => `# ${page.data.title} (${siteUrl}${page.url}/)

${(await page.data.getText('processed')).replaceAll('](/', `](${siteUrl}/`)}`,
  // The one-line summary, not the opening paragraph, keeps the index short.
  renderDescription: (node, ctx) => {
    if (node.type !== 'page') return '';
    const page = source.getNodePage(node, ctx.lang);
    return page?.data.summary ?? page?.data.description ?? '';
  },
  // A markdown copy of a page is served under /llms.mdx; a page by its URL.
  renderUrl: (item) =>
    /^\/.*\.(md|txt)$/.test(item.url) ? `${siteUrl}/llms.mdx${item.url}` : `${siteUrl}${item.url}`,
});
