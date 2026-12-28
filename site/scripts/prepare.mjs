import { copyFile, mkdir, readFile, readdir, writeFile } from 'node:fs/promises';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { sites } from '../theme/sites.mjs';
import { buildSkillZip } from './build-skill-zip.mjs';

const site = join(dirname(fileURLToPath(import.meta.url)), '..');
const brand = join(site, '..', 'assets', 'brand');
// Pictures the site uses, with no plate behind them: this SDK's courier (the header logo
// and the home page) and the shared passing picture, each with a black card for the
// light theme and a white card for the dark one. The other site's are not copied.
const used = [
  `${sites.current}-courier-bare-light.svg`,
  `${sites.current}-courier-bare-dark.svg`,
  'passing-air-bare-light.svg',
  'passing-air-bare-dark.svg',
];

const assets = join(site, 'src', 'assets', 'brand');
await mkdir(assets, { recursive: true });
for (const name of used) await copyFile(join(brand, name), join(assets, name));

// The favicon: the courier without its motion lines, cut to a square around the
// character and the card so that it reads at 16 px. The card stays black in every
// browser theme: a tab icon is one mark, it does not follow the page's theme.
// The drawing is the bare file's, unchanged.
const favicon = (await readFile(join(brand, `${sites.current}-courier-bare.svg`), 'utf8'))
  .replace(/^(<svg[^>]*?)viewBox="[^"]*"/, '$1viewBox="90 -305 1080 1080"');
if (!favicon.includes('viewBox="90 -305')) {
  throw new Error(`${sites.current}-courier-bare.svg changed its root element; update the favicon in scripts/prepare.mjs`);
}
const pictures = join(site, 'public', 'pictures');
await mkdir(pictures, { recursive: true });
await writeFile(join(pictures, 'favicon.svg'), favicon);

const zipped = await buildSkillZip();

// Read the method next to the marker, so renaming the method also
// updates its reference link. A detached marker is a build failure.
// Pagination helpers delegate to methods already in the map.
const helpers = new Set([
  'personal.TransactionsRange', 'personal.TransactionsRangeIter',
  'corporate.TransactionsRange', 'corporate.TransactionsRangeIter',
  'business.ContactsAll', 'business.StatementAll', 'business.SearchContactsAll',
  'acquiring.SubscriptionListAll', 'acquiring.SubscriptionPaymentsAll',
]);
const endpoints = [];
const packages = ['acquiring', 'bank', 'business', 'corporate', 'installment', 'jar', 'openbanking', 'personal'];
for (const pkg of packages) {
  const dir = join(site, '..', pkg);
  for (const file of (await readdir(dir)).sort()) {
    if (!file.endsWith('.go') || file.endsWith('_test.go')) continue;
    const lines = (await readFile(join(dir, file), 'utf8')).split('\n');
    for (const [i, line] of lines.entries()) {
      const call = /^func \(\w+ \*?Client\) ([A-Z]\w*)\(\w+ context\.Context/.exec(line);
      if (call && !helpers.has(pkg + '.' + call[1]) && !lines[i-1]?.startsWith('//monobank:endpoint')) {
        throw new Error(`Missing endpoint marker in ${pkg}/${file}:${i+1}`);
      }
      if (!line.startsWith('//monobank:endpoint')) continue;
      const route = /^\/\/monobank:endpoint (GET|POST|PATCH|PUT|DELETE) (\/\S+)$/.exec(line);
      const fn = /^func \(\w+ \*?Client\) ([A-Z]\w*)\(/.exec(lines[i+1]);
      if (!route || !fn) throw new Error(`Malformed endpoint in ${pkg}/${file}:${i+1}`);
      const item = `Client.${fn[1]}`;
      const api = ['bank', 'jar'].includes(pkg) ? 'personal' : pkg;
      const url = `https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/${pkg}#${item}`;
      endpoints.push({api, method:route[1], path:route[2], package:pkg, item, url});
    }
  }
  if (!endpoints.some(e => e.package === pkg)) throw new Error(`No endpoints for ${pkg}`);
}
endpoints.sort((a,b) => a.package.localeCompare(b.package) || a.path.localeCompare(b.path));
await writeFile(join(site,'public/endpoints-go.json'), JSON.stringify(endpoints, null, 2)+'\n');

const {origin,base,title} = sites.go;
const llms = [`# ${title}`, '', '> Unofficial Go SDK for monobank. Examples use Go 1.26 and the v2 module path.', '', '## Guides', ''];
const pages = join(site, 'src/content/docs');
const files = (await readdir(pages, {recursive:true})).filter(f => f.endsWith('.mdx')).sort();
for (const file of files) {
  if (file.startsWith('en/')) {
    await readFile(join(pages, file.slice(3)));
    continue;
  }
  const english = await readFile(join(pages, 'en', file),'utf8');
  const name = /^title: (.+)$/m.exec(english)?.[1];
  if (!name) throw new Error('Missing title: '+file);
  const path = file.replace(/(index)?\.mdx$/, '').replace(/(.)$/, '$1/');
  llms.push(`- [${JSON.parse(name)}](${origin}${base}en/${path})`);
}
llms.push('', '## Reference', '', `- [Endpoint index](${origin}${base}endpoints-go.json)`,
  `- [Agent Skill](${sites.go.repo}/blob/main/skills/monobank/SKILL.md)`,
  '- [Go reference](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2)', '');
await writeFile(join(site,'public/llms.txt'),llms.join('\n'));
console.log(`${files.length} pages, ${endpoints.length} methods, ${zipped} skill files`);
