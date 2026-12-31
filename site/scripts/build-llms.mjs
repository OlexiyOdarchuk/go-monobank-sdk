// Writes public/llms.txt, public/llms-full.txt and public/llms-small.txt from the English
// pages. The files are for AI assistants, so they are English whatever the site's default
// language is. (The starlight-llms-txt plugin cannot do this: it takes the default
// language's pages, which here is Ukrainian.)
//
// The pages are read as source, not as rendered HTML, and only a small set of MDX is
// understood; anything else fails the build, so a new component cannot silently turn into
// junk in the text:
//
//   - `import` lines and one-line {/* comments */} are dropped;
//   - <Example example="path/file.go#region" /> becomes a go code block, the same text
//     the page shows (lib/regions.mjs);
//   - <Only site="rust">...</Only> keeps the block when it is for sites.current;
//   - <EndpointMap /> lists each HTTP method and path with its SDK links;
//   - <NextRelease /> becomes the note about the next release (release.mjs), if there is one;
//   - <TwoWays /> becomes two links (two-ways.mjs);
//   - <figure>...</figure> (pictures) is dropped;
//   - <a href={sitePath('slug')}>text</a> (a page of this site) and
//     <a href={pageUrl('go', 'en')}>text</a> (a page of either site) become Markdown links;
//   - :::caution[Title] ... ::: becomes a quotation;
//   - links to the site (`/go/en/...`) and relative links become full URLs.
import { readFileSync } from 'node:fs';
import { mkdir, readdir, readFile, writeFile } from 'node:fs/promises';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { endpointRows, goLink } from '../lib/endpoints.mjs';
import { note } from '../release.mjs';
import llms from '../llms.config.mjs';
import { extract, parseReference } from '../lib/regions.mjs';
import { pageUrl, sites } from '../theme/sites.mjs';
import { twoWays } from '../two-ways.mjs';

const site = join(dirname(fileURLToPath(import.meta.url)), '..');
const root = join(site, '..');
const pages = join(site, 'src', 'content', 'docs', 'en');
const here = sites[sites.current];

/** Where each group of pages comes in the text; the rest of the order is `sidebar.order`. */
const ORDER = ['start', 'guides', 'solutions', 'use-with-ai', 'rust-and-go', 'about'];

async function walk(dir, prefix = '') {
  const found = [];
  for (const entry of await readdir(dir, { withFileTypes: true })) {
    if (entry.isDirectory()) found.push(...(await walk(join(dir, entry.name), `${prefix}${entry.name}/`)));
    else if (/\.mdx?$/.test(entry.name)) found.push({ id: `${prefix}${entry.name.replace(/\.mdx?$/, '')}`, file: join(dir, entry.name) });
  }
  return found;
}

function frontMatter(id, text) {
  const m = /^---\n([\s\S]*?)\n---\n/.exec(text);
  if (!m) throw new Error(`${id}: no front matter`);
  const quoted = (key) => {
    const line = new RegExp(`^${key}: (".*")$`, 'm').exec(m[1]);
    if (!line) throw new Error(`${id}: \`${key}\` must be one double-quoted line`);
    return JSON.parse(line[1]);
  };
  const order = /^sidebar:\n(?:  .*\n)*?  order: (\d+)/m.exec(`${m[1]}\n`);
  return { title: quoted('title'), description: quoted('description'), order: order ? Number(order[1]) : 99, body: text.slice(m[0].length) };
}

function toMarkdown(id, body, url, endpoints) {
  let text = body.replace(/\r\n/g, '\n');
  text = text.replace(/^import .*\n/gm, '');
  text = text.replace(/<Only site="(\w+)">\n?([\s\S]*?)<\/Only>\n?/g, (_, which, inner) =>
    which === sites.current ? inner : '',
  );
  text = text.replace('<EndpointMap />', () => endpoints.map(row => {
    const method = `${row.method} ${row.path}`;
    const bank = row.bank ? `[${method}](${row.bank})` : method;
    const go = row.items.map(e => `[${e.package}.${e.item}](${goLink(e)})`);
    return `- ${row.api} ${bank}: ${go.join(', ')}`;
  }).join('\n'));
  text = text.replace(/^<NextRelease \/>$/gm, note.en ? `> ${note.en}` : '');
  text = text.replace(/^<TwoWays \/>$/gm, twoWays.en.map((way) =>
    `- [${way.title}](${pageUrl(sites.current, 'en', way.slug)}): ${way.description}`).join('\n'));
  text = text.replace(/^\{\/\*.*\*\/\}\n/gm, '');
  text = text.replace(/<figure[\s\S]*?<\/figure>\n?/g, '');
  const helpers = { sitePath: (slug, locale) => pageUrl(sites.current, locale, slug), pageUrl };
  text = text.replace(/<a href=\{(\w+)\(([^)]*)\)\}>([^<]*)<\/a>/g, (_, name, args, label) => {
    const helper = helpers[name];
    if (!helper) throw new Error(`${id}: build-llms.mjs does not know ${name}()`);
    const values = args.split(',').map((a) => a.trim()).filter(Boolean).map((a) => {
      const quoted = /^'([^']*)'$/.exec(a);
      if (!quoted) throw new Error(`${id}: arguments of ${name}() must be 'quoted strings'`);
      return quoted[1];
    });
    return `[${label}](${helper(...values)})`;
  });
  text = text.replace(/<Example example="([^"]+)"(?: title="[^"]*")? \/>/g, (_, reference) => {
    const ref = parseReference(reference);
    const source = readFileSync(join(root, ref.path), 'utf8');
    return `\`\`\`go\n${extract(source, ref.region, ref.path)}\n\`\`\``;
  });
  text = text.replace(/^:::(\w+)(?:\[([^\]]*)\])?\n([\s\S]*?)\n:::$/gm, (_, kind, title, inner) => {
    const head = `**${kind[0].toUpperCase()}${kind.slice(1)}${title ? `: ${title}` : ''}**`;
    return [head, '', ...inner.split('\n')].map((line) => (line ? `> ${line}` : '>')).join('\n');
  });
  // What is left outside code must be plain Markdown.
  const prose = text.replace(/^```[\s\S]*?^```/gm, '').replace(/`[^`\n]*`/g, '');
  const left = /<\/?(?:[A-Z][A-Za-z]*|figure|img|a)\b/.exec(prose);
  if (left) throw new Error(`${id}: build-llms.mjs does not understand \`${left[0]}\`; teach it or avoid it in the page`);
  text = text.replace(/\]\(([^)\s]+)\)/g, (whole, target) => {
    if (/^(?:[a-z]+:|#)/i.test(target)) return whole;
    return `](${target.startsWith('/') ? `${here.origin}${target}` : new URL(target, url).href})`;
  });
  return text.trim();
}

/** Builds the three files. Returns how many pages are in llms-full.txt. */
export async function buildLlms(endpoints) {
  const loaded = [];
  for (const { id, file } of await walk(pages)) {
    if (id === 'index') continue; // the home page is cards; llms.txt says the same in its summary
    const fm = frontMatter(id, await readFile(file, 'utf8'));
    const url = pageUrl(sites.current, 'en', id);
    loaded.push({ id, url, ...fm, markdown: toMarkdown(id, fm.body, url, endpoints) });
  }
  const group = (id) => {
    const index = ORDER.indexOf(id.split('/')[0]);
    return index === -1 ? ORDER.length : index;
  };
  loaded.sort((a, b) => group(a.id) - group(b.id) || a.order - b.order || a.id.localeCompare(b.id));

  const render = (list) =>
    list
      .map((p) => `# ${p.title}\n\n> ${p.description}\n\nSource: ${p.url}\n\n${p.markdown}`)
      .join('\n\n');
  const small = loaded.filter((p) => !llms.smallExclude.includes(p.id));

  const fullUrl = `${here.origin}${here.base}llms-full.txt`;
  const smallUrl = `${here.origin}${here.base}llms-small.txt`;
  const index = [
    `# ${llms.projectName}`,
    `> ${llms.summary}`,
    ...llms.details,
    '## Pages',
    loaded.map((p) => `- [${p.title}](${p.url}): ${p.description}`).join('\n'),
    '## Whole text',
    [
      `- [llms-full.txt](${fullUrl}): every page above, as one Markdown file`,
      `- [llms-small.txt](${smallUrl}): the same without the pages about the project itself`,
    ].join('\n'),
    '## Optional',
    llms.optionalLinks.map((l) => `- [${l.label}](${l.url})`).join('\n'),
  ].join('\n\n');

  await mkdir(join(site, 'public'), { recursive: true });
  const out = (name, text) => writeFile(join(site, 'public', name), `${text}\n`);
  await out('llms.txt', index);
  await out(
    'llms-full.txt',
    `<SYSTEM>This is the full documentation of ${llms.projectName}, an unofficial Go SDK for the monobank APIs.</SYSTEM>\n\n${render(loaded)}`,
  );
  await out(
    'llms-small.txt',
    `<SYSTEM>This is the abridged documentation of ${llms.projectName}, an unofficial Go SDK for the monobank APIs.</SYSTEM>\n\n${render(small)}`,
  );
  return loaded.length;
}

// Run directly: `node scripts/build-llms.mjs`.
if (process.argv[1] === fileURLToPath(import.meta.url)) {
  console.log(`build-llms: ${await buildLlms(endpointRows())} pages`);
}
