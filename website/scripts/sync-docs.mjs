// Copies the guides in ../docs, and the conformance statement, into
// content/docs, where Fumadocs reads them.
//
// docs/ stays the one source: it reads as it is on GitHub, and this site is
// built from it. For each page:
//   - its first "# " heading becomes the page title;
//   - the line of links right under it (the breadcrumb that helps on GitHub,
//     which the site's sidebar replaces) is dropped;
//   - the paragraph after that, when it is plain prose, becomes the page
//     description shown under the title;
//   - a link to another page becomes a link to that page on the site (anchors
//     kept), a link to CONFORMANCE.md, CONTRIBUTING.md, SECURITY.md or CODE_OF_CONDUCT.md becomes that page, an image
//     under docs/images is copied to public/images and linked from there, and
//     a link to any other file of the repository points at it on GitHub.
// It also writes the navigation (meta.json) from the groups below and the
// index page that lists them. A page that no group names is shown under
// "Other pages" and reported, so a new page is never lost.
import { copyFile, mkdir, readdir, readFile, rm, writeFile } from 'node:fs/promises';
import { dirname, join, posix, relative } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const repoRoot = join(here, '..', '..');
const docsDir = join(repoRoot, 'docs');
const out = join(here, '..', 'content', 'docs');
const publicImages = join(here, '..', 'public', 'images');
const github = 'https://github.com/amrshadid/nopacs';
const branch = 'develop';

// The pages that are not pages: the index of the docs on GitHub, whose
// content the home page and the index page below replace.
const notPages = new Set(['README']);

// Three pages are written separately and may not exist yet: their navigation
// entries are skipped, with a warning, until the files appear, and links to
// them are accepted. Any other entry that names no page fails the build.
const optional = new Set(['use/by-role', 'start/remote-cli', 'reference/api', 'develop/source']);

// Files at the repository root that are pages of the site, by page name.
const rootPages = {
  'CONFORMANCE.md': 'reference/conformance',
  'CONTRIBUTING.md': 'develop/contributing',
  'SECURITY.md': 'develop/security',
  'CODE_OF_CONDUCT.md': 'develop/code-of-conduct',
};

// The navigation: four readers, then the reference and the contributor's
// pages. Each page appears once. A "---Name---" entry is a heading in the
// sidebar; `blurb` is the line under the group's heading on the index page.
const groups = [
  {
    title: 'Use',
    blurb: 'The words first, then each task as a flow, with the command line and the interactive program.',
    pages: [
      'start/why',
      'concepts/archive',
      'use/by-role',
      'use/command-line',
      'use/receiving',
      'use/uploading',
      'use/searching',
      'use/reading',
      'use/export',
      'use/links',
      'use/packages',
      'use/datasets',
      'use/study-links',
      'use/sending',
      'use/importing',
      'use/transferring',
      'use/pulling',
      'use/correcting',
      'use/profiles',
      'use/pixel-templates',
      'use/defacing',
      'use/routing',
      'use/query-retrieve',
      'use/commitment',
      'use/worklist',
      'use/study-complete',
      'use/recipes/xnat-in-front',
      'use/recipes/viewer-behind-a-login',
    ],
  },
  {
    title: 'Deploy',
    blurb: 'Install the programs or the image, choose a database, make a first archive, check the server is up.',
    pages: [
      'start/install',
      'start/connect',
      'start/remote-cli',
      'start/first-archive',
      'operate/containerization',
      'operate/database',
      'operate/running',
      'operate/health',
      'operate/logging',
    ],
  },
  {
    title: 'Administer',
    blurb: 'Settings, backup, replicas, storage, retention, upgrades, and what to do when something is wrong.',
    pages: [
      'operate/settings',
      'operate/signals',
      'operate/backup',
      'operate/standby',
      'operate/replicas',
      'operate/moving-off-a-storage',
      'operate/scrub-coverage',
      'operate/encryption-at-rest',
      'operate/key-rotation',
      'use/retention',
      'operate/upgrading',
      'operate/troubleshooting',
    ],
  },
  {
    title: 'Runbooks',
    blurb: 'One job a page, in the order a new site needs them: the commands, the check that it worked, and how to undo it.',
    pages: [
      'operate/runbooks/01-install-for-production',
      'operate/runbooks/02-tenant-and-access',
      'operate/runbooks/03-attach-a-storage',
      'operate/runbooks/04-test-a-profile',
      'operate/runbooks/05-receiver-and-first-study',
      'operate/runbooks/06-read-search-download',
      'operate/runbooks/07-daily-checks',
      'operate/runbooks/08-back-up-and-restore',
      'operate/runbooks/09-upgrade',
      'operate/runbooks/10-identifier-found',
    ],
  },
  {
    title: 'API and integration',
    blurb: 'Build on nopacs: the gRPC and Connect API and every method in it, the Python and TypeScript clients, DICOMweb, FHIR, webhooks and the MCP server.',
    pages: [
      'api/overview',
      'api/integration',
      'reference/api',
      'api/clients',
      'api/reception-walkthrough',
      'api/errors',
      'api/dicomweb',
      'use/fhir',
      'use/webhooks',
      'use/mcp',
      'use/ask-your-archive',
    ],
  },
  {
    title: 'In depth',
    blurb: 'The lifecycle, the security model, de-identification and its limits, what was measured, what is supported, and the conformance statement.',
    pages: [
      'concepts/lifecycle',
      'concepts/security',
      'concepts/deidentification',
      'reference/deidentification-support',
      'concepts/originals',
      'reference/evidence',
      'reference/requirements',
      'reference/service-levels',
      'reference/support-policy',
      'reference/compatibility',
      'reference/conformance',
    ],
  },
  {
    title: 'Reference',
    blurb: 'Every command, setting, variable, error, event and metric.',
    pages: [
      'reference/commands',
      'reference/settings',
      'reference/screens',
      'reference/environment',
      'reference/errors',
      'reference/events',
      'reference/metrics',
      'reference/log',
    ],
  },
  {
    title: 'Source and contributing',
    blurb: 'A tour of the source, how to send a change, the architecture and databases, testing and the gates, and guides to extending nopacs.',
    pages: [
      'develop/source',
      'develop/contributing',
      'develop/architecture',
      'develop/database',
      'develop/testing',
      'develop/gates',
      'develop/guides/api-method',
      'develop/guides/database-driver',
      'develop/guides/storage-driver',
      'develop/guides/event-type',
      'develop/guides/migration',
      'develop/security',
      'develop/code-of-conduct',
    ],
  },
];

async function walk(dir, ext) {
  const found = [];
  for (const entry of await readdir(dir, { withFileTypes: true })) {
    const path = join(dir, entry.name);
    if (entry.isDirectory()) found.push(...(await walk(path, ext)));
    else if (!ext || entry.name.endsWith(ext)) found.push(path);
  }
  return found;
}

// The site route of a page, from its path under docs/ without ".md".
function pageURL(page) {
  return page === 'index' ? '/docs' : `/docs/${page}`;
}

const imageFiles = new Set(); // paths under docs/images, to copy

// rewriteLinks resolves the relative links and images of a file at repoPath
// (a path from the repository root, posix style). Fenced code is left alone.
function rewriteLinks(text, repoPath, pages) {
  const problems = [];
  const one = (whole, label, target, title) => {
    if (/^(?:[a-z][a-z0-9+.-]*:|#|\/)/i.test(target)) return whole;
    const [path, hash = ''] = target.split(/(?=#)/);
    const resolved = posix.normalize(posix.join(posix.dirname(repoPath), path));
    const keep = (url) => `${label}(${url}${title})`;
    if (rootPages[resolved]) return keep(`${pageURL(rootPages[resolved])}${hash}`);
    if (resolved === 'docs/README.md' || resolved === 'docs' || resolved === 'docs/') return keep(`/docs${hash}`);
    if (resolved.startsWith('docs/images/')) {
      imageFiles.add(resolved.slice('docs/images/'.length));
      return keep(`/images/${resolved.slice('docs/images/'.length)}`);
    }
    if (resolved.startsWith('docs/') && resolved.endsWith('.md')) {
      const page = resolved.slice('docs/'.length, -3);
      if (!pages.has(page)) problems.push(`${repoPath}: link to ${target} names no page`);
      return keep(`${pageURL(page)}${hash}`);
    }
    if (resolved.startsWith('..')) return whole;
    const kind = path.endsWith('/') ? 'tree' : 'blob';
    return keep(`${github}/${kind}/${branch}/${resolved}${hash}`);
  };
  const re = /(!?\[[^\]]*\])\(([^)\s]+)((?:\s+"[^"]*")?)\)/g;
  // The odd parts of the split are the fenced blocks.
  const body = text
    .split(/(^[ \t]*(?:```|~~~)[^\n]*\n[\s\S]*?\n[ \t]*(?:```|~~~)[ \t]*$)/m)
    .map((part, i) => (i % 2 ? part : part.replace(re, one)))
    .join('');
  return { body, problems };
}

// dropBreadcrumb removes the paragraph of page links right under the title.
function dropBreadcrumb(text) {
  return text.replace(/^\[(?:Documentation index|Back to [^\]]*)\]\([^\n]*(?:\n(?!\n)[^\n]*)*\n+/m, '');
}

// plain turns a line of markdown into plain text for a description.
function plain(text) {
  return text
    .replace(/\s*\n\s*/g, ' ')
    .replace(/\*\*(.+?)\*\*|__(.+?)__/g, '$1$2')
    .replace(/(^|[^\w*])[*_]([^*_\s][^*_]*?)[*_](?![\w*])/g, '$1$2')
    .replace(/`([^`]+)`/g, '$1');
}

// Search engines cut a page's summary at about 160 characters.
const summaryLimit = 160;

// sentences returns the leading whole sentences of text that fit in limit
// characters, or nothing when even the first does not fit.
function sentences(text, limit) {
  let kept = '';
  for (const s of text.match(/[^.!?]+[.!?]+(?=\s|$)|[^.!?]+$/g) ?? []) {
    const next = kept + s;
    if (next.trim().length > limit) break;
    kept = next;
  }
  return kept.trim();
}

// toPage turns a markdown file into a Fumadocs page: front matter from its
// heading and lead paragraph, links rewritten.
function toPage(text, repoPath, pages) {
  // Publish the lowercase name in prose while preserving literal commands and output.
  text = text.replace(/^`{3}[^\n]*\n[\s\S]*?^`{3}[ \t]*$|^~{3}[^\n]*\n[\s\S]*?^~{3}[ \t]*$|`[^`\n]+`|\bNoPAC[sS]\b/gm,
    (part) => /^NoPAC[sS]$/.test(part) ? 'nopacs' : part);
  const heading = text.match(/^# (.+)$/m);
  if (!heading) throw new Error(`${repoPath} has no "# " heading for its title`);
  // The summary a search engine shows under the page's link: an HTML comment
  // "<!-- description: ... -->" anywhere in the page (GitHub does not show
  // it), else the opening paragraph's first sentences.
  const stated = text.match(/^<!-- description: ([\s\S]+?) -->\n?/m);
  if (stated) text = text.replace(stated[0], '');
  let body = dropBreadcrumb(text.slice(text.indexOf(heading[0]) + heading[0].length).replace(/^\s+/, ''));
  // The conformance statement opens with a table, then the breadcrumb.
  body = body.replace(/^\s+/, '');
  let description = '';
  const lead = body.match(/^([^\n]+(?:\n[^\n]+)*)\n(?:\n|$)/);
  // A lead paragraph of plain prose: no list, table, code, link or heading.
  if (lead && lead[1].length <= 400 && !/^[-*|>#`<!]|\]\(|^\d+\./m.test(lead[1])) {
    description = plain(lead[1]);
    body = body.slice(lead[0].length).replace(/^\s+/, '');
  }
  const title = heading[1].replaceAll('`', '');
  const front = [`title: ${JSON.stringify(title)}`];
  if (description) front.push(`description: ${JSON.stringify(description)}`);
  const summary = stated ? plain(stated[1].trim()) : sentences(description, summaryLimit);
  const problems = [];
  if (!summary) problems.push(`${repoPath}: no summary for search engines; add "<!-- description: ... -->"`);
  else if (summary.length > summaryLimit)
    problems.push(`${repoPath}: its summary has ${summary.length} characters, more than ${summaryLimit}`);
  if (summary) front.push(`summary: ${JSON.stringify(summary)}`);
  const rewritten = rewriteLinks(body, repoPath, pages);
  return {
    title,
    text: `---\n${front.join('\n')}\n---\n\n${rewritten.body}`,
    problems: [...rewritten.problems, ...problems],
  };
}

await rm(out, { recursive: true, force: true });
await rm(publicImages, { recursive: true, force: true });

// Every page, by its name under docs/ without ".md".
const sources = new Map();
for (const file of await walk(docsDir, '.md')) {
  const page = relative(docsDir, file).split('\\').join('/').slice(0, -3);
  if (!notPages.has(page)) sources.set(page, { text: await readFile(file, 'utf8'), repoPath: `docs/${page}.md` });
}
for (const [file, page] of Object.entries(rootPages)) {
  sources.set(page, { text: await readFile(join(repoRoot, file), 'utf8'), repoPath: file });
}
const names = new Set(sources.keys());

const titles = new Map();
const problems = [];
for (const [page, { text, repoPath }] of sources) {
  const made = toPage(text, repoPath, new Set([...names, ...optional, 'index']));
  const target = join(out, `${page}.md`);
  await mkdir(dirname(target), { recursive: true });
  await writeFile(target, made.text);
  titles.set(page, made.title);
  problems.push(...made.problems);
}

for (const image of imageFiles) {
  await mkdir(dirname(join(publicImages, image)), { recursive: true });
  await copyFile(join(docsDir, 'images', image), join(publicImages, image));
}

// Each page once: the groups' pages exist, none twice, and the rest go to a
// group of their own.
for (const group of groups) {
  group.pages = group.pages.filter((page) => {
    if (names.has(page) || !optional.has(page)) return true;
    console.warn(`sync-docs: ${page} does not exist yet; left out of the navigation`);
    return false;
  });
}
const placed = new Set();
for (const group of groups) {
  for (const page of group.pages) {
    if (!names.has(page)) problems.push(`navigation names ${page}, which is not a page`);
    if (placed.has(page)) problems.push(`navigation lists ${page} twice`);
    placed.add(page);
  }
}
const others = [...names].filter((p) => !placed.has(p)).sort();
const navigation = others.length
  ? [...groups, { title: 'Other pages', blurb: 'Pages no group of the navigation names yet.', pages: others }]
  : groups;
if (others.length) console.warn(`sync-docs: pages placed in no group: ${others.join(', ')}`);

if (problems.length) {
  console.error(problems.join('\n'));
  process.exit(1);
}

// The index of the docs: the groups and their pages, from the navigation.
const index = [
  '---',
  'title: "Documentation"',
  'description: "Guides and reference for building on the nopacs imaging backend and operating an archive."',
  '---',
  '',
  '## Start here',
  '',
  'Choose the workflow you want to try with public or synthetic data.',
  '',
  '- [Create your first archive](/docs/start/first-archive)',
  '- [Connect your application](/docs/api/integration)',
  '- [Set up a DICOMweb viewer](/docs/api/dicomweb)',
  '- [Receive a signed webhook](/docs/use/webhooks)',
  '',
  '**Not a cleared medical device.** nopacs has no regulatory clearance as a medical device. A site that uses it in',
  'clinical care is responsible for its own validation and for the regulatory obligations where it operates.',
  '',
  ...navigation.flatMap((group) => [
    `## ${group.title}`,
    '',
    group.blurb,
    '',
    ...group.pages.map((page) => `- [${titles.get(page)}](${pageURL(page)})`),
    '',
  ]),
].join('\n');
await writeFile(join(out, 'index.' + 'md'), index);

await writeFile(
  join(out, 'meta.json'),
  `${JSON.stringify(
    {
      title: 'nopacs',
      pages: ['index', ...navigation.flatMap((group) => [`---${group.title}---`, ...group.pages.map((p) => `./${p}`)])],
    },
    null,
    2,
  )}\n`,
);
console.log(`sync-docs: ${names.size} pages from docs/ and the root files, ${imageFiles.size} images`);
