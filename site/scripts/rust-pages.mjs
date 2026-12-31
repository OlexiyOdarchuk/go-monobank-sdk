// The pages of the Rust site, for the "Rust | Go" switch: a page whose `counterpart` is not
// one of them fails the build, so the switch has no dead link.
//
// src/data/rust-pages.json is a copy of what the Rust site has. After pages were added or
// renamed there: `npm run update-rust-pages` (needs the network), then commit the file.
import { readFile, readdir, writeFile } from 'node:fs/promises';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { pageUrl } from '../theme/sites.mjs';

const site = join(dirname(fileURLToPath(import.meta.url)), '..');
const list = join(site, 'src', 'data', 'rust-pages.json');
const docs = join(site, 'src', 'content', 'docs');

/** Throws when a page names a counterpart that the Rust site does not have. */
export async function checkCounterparts() {
  const known = new Set(JSON.parse(await readFile(list, 'utf8')));
  let count = 0;
  for (const file of (await readdir(docs, { recursive: true })).filter((f) => /\.mdx?$/.test(f))) {
    const page = /^counterpart: (.*)$/m.exec(await readFile(join(docs, file), 'utf8'))?.[1];
    if (page === undefined) continue;
    if (!known.has(page)) throw new Error(`${file}: the Rust site has no page "${page}" (src/data/rust-pages.json)`);
    count += 1;
  }
  return count;
}

async function update() {
  const get = async (url) => {
    const answer = await fetch(url);
    if (!answer.ok) throw new Error(`${url}: HTTP ${answer.status}`);
    return answer.text();
  };
  const locations = (xml) => [...xml.matchAll(/<loc>([^<]+)<\/loc>/g)].map((m) => m[1]);
  const pages = [];
  for (const map of locations(await get(`${pageUrl('rust')}sitemap-index.xml`))) pages.push(...locations(await get(map)));
  // A page counts when it is in both languages.
  const paths = (locale) => pages.filter((p) => p.startsWith(pageUrl('rust', locale))).map((p) => p.slice(pageUrl('rust', locale).length, -1));
  const english = new Set(paths('en'));
  const both = paths().filter((p) => p !== '' && english.has(p)).sort();
  if (both.length === 0) throw new Error('the sitemap of the Rust site has no pages');
  await writeFile(list, `${JSON.stringify(both, null, 2)}\n`);
  console.log(`rust-pages.json: ${both.length} pages`);
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  if (process.argv.includes('--update')) await update();
  else console.log(`${await checkCounterparts()} pages have a counterpart on the Rust site`);
}
