// Fails when a page of the English llms-full.txt has a run of Cyrillic lines: a sign
// that Ukrainian text leaked into an `en/` page. Counted per page, not for the whole
// file, so the limit does not loosen as the site grows. English pages legitimately
// carry a few bank terms and sample values (at most 4 lines on one page so far); a
// leaked Ukrainian guide carries dozens.
//
// Usage: node site/scripts/check-llms-cyrillic.mjs site/dist/llms-full.txt
import { readFileSync } from 'node:fs';

const LIMIT = 10;
const file = process.argv[2] ?? 'site/dist/llms-full.txt';
const cyrillic = /[\u0400-\u04ff]/;

// build-llms.mjs writes each page as `# title`, `> description`, `Source: <url>`, body.
const pages = readFileSync(file, 'utf8').split('\nSource: ').slice(1);
const counted = pages.map((page) => {
  const lines = page.split('\n');
  return { url: lines[0], count: lines.filter((line) => cyrillic.test(line)).length };
});
const bad = counted.filter((page) => page.count >= LIMIT);

const most = Math.max(0, ...counted.map((page) => page.count));
console.log(`${pages.length} pages; the most Cyrillic lines on one page: ${most} (limit ${LIMIT})`);
for (const page of bad) console.log(`${page.url}: ${page.count} lines with Cyrillic`);
if (pages.length === 0 || bad.length > 0) process.exit(1);
