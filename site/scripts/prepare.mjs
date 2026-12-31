// Runs before `astro dev` and `astro build`.
//
// 1. Copies the brand pictures from ../assets/brand, the only place they live, into
//    src/assets/brand, and writes the favicon from the courier. The copies are git-ignored.
//    The animations of ../assets/animations go to public/animations the same way.
// 2. Packs skills/monobank into public/monobank-skill.zip (the "Use with AI" page links it).
// 3. Copies the endpoint map to public/ and checks the counterparts of the pages.
// 4. Writes public/llms.txt, llms-full.txt and llms-small.txt from the English pages.
// The link-preview pictures (public/og-*.png) are committed. monobank-rs renders them with
// `npm run make-og` of its site.
import { copyFile, mkdir, readFile, readdir, writeFile } from 'node:fs/promises';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { sites } from '../theme/sites.mjs';
import { endpointRows } from '../lib/endpoints.mjs';
import { buildLlms } from './build-llms.mjs';
import { buildSkillZip } from './build-skill-zip.mjs';
import { checkCounterparts } from './rust-pages.mjs';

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

// The animations (assets/animations, written by monobank-rs) are served as they
// are, so the page can ask for `#still` and the browser keeps one copy of each file.
const animations = join(site, '..', 'assets', 'animations');
const served = join(site, 'public', 'animations');
await mkdir(served, { recursive: true });
const moving = (await readdir(animations)).filter((f) => f.endsWith('.svg'));
for (const name of moving) await copyFile(join(animations, name), join(served, name));

const zipped = await buildSkillZip();

// The endpoint map, published as it is: the Rust site reads it too.
await copyFile(join(site, 'src', 'data', 'endpoints-go.json'), join(site, 'public', 'endpoints-go.json'));
const counterparts = await checkCounterparts();
const llmsPages = await buildLlms(endpointRows());
console.log(`prepare: copied ${used.length} pictures and ${moving.length} animations and wrote the favicon, packed ${zipped} files of the skill, wrote llms.txt from ${llmsPages} pages, ${counterparts} pages have a counterpart`);
