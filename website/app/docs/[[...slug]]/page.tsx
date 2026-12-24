// SPDX-License-Identifier: Apache-2.0

import { PageTOC } from '@/components/page-toc';
import { source } from '@/lib/source';
import {
  DocsBody,
  DocsDescription,
  DocsPage,
  DocsTitle,
  MarkdownCopyButton,
  ViewOptionsPopover,
} from 'fumadocs-ui/layouts/docs/page';
import { notFound } from 'next/navigation';
import { getMDXComponents } from '@/components/mdx';
import type { Metadata } from 'next';
import { createRelativeLink } from 'fumadocs-ui/mdx';
import { basePath, gitConfig, siteUrl } from '@/lib/shared';

export default async function Page(props: PageProps<'/docs/[[...slug]]'>) {
  const params = await props.params;
  const page = source.getPage(params.slug);
  if (!page) notFound();

  const MDX = page.data.body;
  const markdownUrl = `${basePath}/llms.mdx${page.url}.md`;
  // Where the page comes from in the repository: docs/ for most pages; the
  // conformance statement and the generated index have other sources.
  const sourcePath =
    {
      'reference/conformance': 'CONFORMANCE.md',
      'develop/contributing': 'CONTRIBUTING.md',
      'develop/security': 'SECURITY.md',
      'develop/code-of-conduct': 'CODE_OF_CONDUCT.md',
      index: 'website/scripts/sync-docs.mjs',
    }[page.path.replace(/\.md$/, '')] ?? `docs/${page.path}`;

  // Structured data a search engine reads: the page as a technical article,
  // and its place under the documentation. "<" is escaped so no text of a
  // page can close the script element.
  const url = `${siteUrl}${page.url}/`;
  const jsonLd = {
    '@context': 'https://schema.org',
    '@graph': [
      {
        '@type': 'TechArticle',
        headline: page.data.title,
        description: page.data.summary ?? page.data.description,
        url,
        inLanguage: 'en',
        isPartOf: { '@type': 'WebSite', name: 'nopacs', url: `${siteUrl}/` },
        about: { '@type': 'SoftwareApplication', name: 'nopacs', applicationCategory: 'HealthApplication' },
      },
      {
        '@type': 'BreadcrumbList',
        itemListElement: [
          { '@type': 'ListItem', position: 1, name: 'nopacs', item: `${siteUrl}/` },
          { '@type': 'ListItem', position: 2, name: 'Documentation', item: `${siteUrl}/docs/` },
          ...(page.url === '/docs' ? [] : [{ '@type': 'ListItem', position: 3, name: page.data.title, item: url }]),
        ],
      },
    ],
  };

  return (
    <DocsPage
      className={page.url === '/docs' ? 'docs-index' : undefined}
      toc={page.data.toc}
      full={page.data.full}
      // A still marker on the one section being read (the top one in view, or
      // the one a search or a link jumped to), not a sliding thumb.
      // The list beside the page moves only when the marked section reaches
      // its edge (components/page-toc.tsx).
      tableOfContent={{ single: true, component: <PageTOC /> }}
      tableOfContentPopover={{ list: { thumbBox: false } }}
    >
      <script
        type="application/ld+json"
        dangerouslySetInnerHTML={{ __html: JSON.stringify(jsonLd).replaceAll('<', '\\u003c') }}
      />
      <DocsTitle className="article-title">{page.data.title}</DocsTitle>
      <DocsDescription className="article-intro">{page.data.description}</DocsDescription>
      <div className="article-tools flex flex-wrap items-center gap-2">
        <MarkdownCopyButton markdownUrl={markdownUrl} />
        <ViewOptionsPopover
          markdownUrl={markdownUrl}
          githubUrl={`https://github.com/${gitConfig.user}/${gitConfig.repo}/blob/${gitConfig.branch}/${encodeURI(sourcePath)}`}
        />
      </div>
      <DocsBody>
        <MDX
          components={getMDXComponents({
            // this allows you to link to other pages with relative file paths
            a: createRelativeLink(source, page),
          })}
        />
      </DocsBody>
    </DocsPage>
  );
}

export async function generateStaticParams() {
  return source.generateParams();
}

export async function generateMetadata(props: PageProps<'/docs/[[...slug]]'>): Promise<Metadata> {
  const params = await props.params;
  const page = source.getPage(params.slug);
  if (!page) notFound();

  const url = `${siteUrl}${page.url}/`;
  const description = page.data.summary ?? page.data.description;
  return {
    title: page.data.title,
    description,
    alternates: { canonical: url },
    openGraph: {
      type: 'article',
      url,
      title: `${page.data.title} · nopacs`,
      description,
      siteName: 'nopacs',
      images: [{ url: `${siteUrl}/og.png`, width: 1200, height: 630, alt: 'nopacs: a medical imaging archive in Go' }],
    },
    twitter: {
      card: 'summary_large_image',
      title: `${page.data.title} · nopacs`,
      description,
      images: [`${siteUrl}/og.png`],
    },
  };
}
