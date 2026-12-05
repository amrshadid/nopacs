// Checks that every link in the built llms.txt and llms-full.txt names a
// file the built site holds, so a language model given the index is never
// sent to a page that is not there (a link without the base path the site is
// served under, for one). Run after `next build`, from website/.
import { readFile, stat } from 'node:fs/promises';
import { join } from 'node:path';

const site = 'https://amrshadid.github.io/nopacs/';
const problems = [];
let links = 0;
for (const file of ['llms.txt', 'llms-full.txt']) {
  const text = await readFile(join('out', file), 'utf8');
  for (const [, url] of text.matchAll(/\]\((https?:\/\/[^)\s]+)\)/g)) {
    if (!url.startsWith(site)) continue;
    links++;
    let path = join('out', decodeURI(url.slice(site.length).split('#')[0]));
    if (path.endsWith('/')) path = join(path, 'index.html');
    try {
      await stat(path);
    } catch {
      problems.push(`${file}: ${url} names no file of the built site`);
    }
  }
  if (/\]\(\/[^)]*\)/.test(text)) problems.push(`${file}: a link relative to the root, which misses the base path`);
}
if (problems.length) {
  console.error(problems.join('\n'));
  process.exit(1);
}
console.log(`check-llms: ${links} links resolve in the built site`);
