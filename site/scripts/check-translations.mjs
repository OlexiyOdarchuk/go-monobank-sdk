// Lists the pages whose two languages have drifted: one was changed in git after the other.
//
//     node scripts/check-translations.mjs
//
// The Ukrainian pages are the root of the docs collection and the English ones are in en/
// (theme/locales.mjs). A page and its translation share the path below that. For each pair
// the script compares the date of the last commit that touched each file and lists the pair
// when the dates differ, saying which side is older. A page that exists in one language only
// is listed too. A warning, not a failure: it exits 0, because the other language of a guide
// can follow the next day. In GitHub Actions the lines are annotations on the files; the
// checkout must have the whole history (`fetch-depth: 0`), or every file looks equally old.
import { execFileSync } from 'node:child_process';
import { readdirSync } from 'node:fs';
import { dirname, join, relative } from 'node:path';
import { fileURLToPath } from 'node:url';
import { locales } from '../theme/locales.mjs';

const site = join(dirname(fileURLToPath(import.meta.url)), '..');
const repo = join(site, '..');
const docs = join(site, 'src', 'content', 'docs');
const other = Object.keys(locales).find((key) => key !== 'root') ?? 'en';

/** Page paths below `dir`, without the folders of the other languages. */
function pages(dir, skip = []) {
  const found = [];
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    if (entry.isDirectory()) {
      if (dir === docs && skip.includes(entry.name)) continue;
      found.push(...pages(join(dir, entry.name), skip).map((p) => `${entry.name}/${p}`));
    } else if (/\.mdx?$/.test(entry.name)) found.push(entry.name);
  }
  return found;
}

/** Unix time of the last commit that touched the file; undefined if it has none yet. */
function lastCommit(path) {
  const out = execFileSync('git', ['log', '-1', '--format=%ct', '--', path], { cwd: repo, encoding: 'utf8' }).trim();
  return out === '' ? undefined : Number(out);
}

const root = new Set(pages(docs, Object.keys(locales).filter((key) => key !== 'root')));
const translated = new Set(pages(join(docs, other)));
const notes = [];
const note = (file, message) => notes.push({ file: relative(repo, file), message });

for (const path of [...root].sort()) {
  const here = join(docs, path);
  const there = join(docs, other, path);
  if (!translated.has(path)) {
    note(here, `no ${other} version of this page`);
    continue;
  }
  const a = lastCommit(here);
  const b = lastCommit(there);
  if (a === undefined || b === undefined || a === b) continue;
  const when = (t) => new Date(t * 1000).toISOString().slice(0, 16).replace('T', ' ');
  const [older, newer] = a < b ? [here, there] : [there, here];
  const [from, to] = a < b ? [a, b] : [b, a];
  note(older, `last changed ${when(from)} UTC, before ${relative(repo, newer)} (${when(to)}): update it so the two say the same`);
}
for (const path of [...translated].sort()) {
  if (!root.has(path)) note(join(docs, other, path), 'no Ukrainian version of this page');
}

if (notes.length === 0) {
  console.log('Translations: every page is in both languages and was last changed together.');
} else {
  const annotate = process.env.GITHUB_ACTIONS === 'true';
  for (const { file, message } of notes) {
    console.log(annotate ? `::warning file=${file}::${message}` : `${file}: ${message}`);
  }
  console.log(`Translations: ${notes.length} page(s) to look at (a warning, not a failure).`);
}
