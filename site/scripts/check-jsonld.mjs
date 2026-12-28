// Check the HTML that crawlers see, including Starlight's rendering of the head.
import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
import { join, sep } from 'node:path';
import { other, pageUrl, sites } from '../theme/sites.mjs';

const site = sites[sites.current];
const pages = readdirSync('dist', { recursive: true }).filter((file) => file.endsWith('.html') && file !== '404.html');
assert(pages.includes('index.html') && pages.includes(join('en', 'index.html')), 'Missing documentation home page');

for (const file of pages) {
  const html = readFileSync(join('dist', file), 'utf8');
  const blocks = [...html.matchAll(/<script\b[^>]*\btype="application\/ld\+json"[^>]*>([\s\S]*?)<\/script>/gi)];
  assert.equal(blocks.length, 1, file);
  assert(blocks[0].index < html.indexOf('</head>'), file);
  const data = JSON.parse(blocks[0][1]);
  assert.equal(data['@context'], 'https://schema.org', file);
  const locale = file.startsWith('en' + sep) ? 'en' : undefined;
  const home = file === 'index.html' || file === join('en', 'index.html');
  assert.equal(data['@graph']?.length, home ? 2 : 1, file);
  const [article, code] = data['@graph'];
  assert.equal(article['@type'], 'TechArticle', file);
  assert(article.headline.trim() && article.description.trim(), file);
  assert.equal(article.inLanguage, locale ?? 'uk', file);
  assert.equal(article.isPartOf['@type'], 'WebSite', file);
  assert.equal(article.isPartOf.url, pageUrl(sites.current, locale), file);
  const url = pageUrl(sites.current, locale, file.replace(/(^|[\\/])index\.html$/, '').split(sep).join('/').replace(/^en(\/|$)/, ''));
  assert.equal(article.url, url, file);
  assert.equal(article.mainEntityOfPage, url, file);
  if (home) {
    assert.equal(code['@type'], 'SoftwareSourceCode', file);
    assert.equal(code.codeRepository, site.repo, file);
    assert.equal(code.programmingLanguage.name, site.name, file);
    const license = site.license.length > 1
      ? site.license.join(' OR ')
      : `https://spdx.org/licenses/${site.license[0]}.html`;
    assert.equal(code.license, license, file);
    assert.deepEqual(code.relatedLink, [pageUrl(other, locale)], file);
  }
}
console.log(`JSON-LD checked on ${pages.length} documentation pages.`);
