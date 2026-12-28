// Theme adapted from OlexiyOdarchuk/monobank-rs at 7c73aa9cac50805fa9581486b3cb7c07e6b422e5.
// Go uses its GitHub Pages project path. Rust uses the shared domain.
// Every address the site writes (canonical, hreflang, sitemap, og:image, JSON-LD, the
// Rust | Go switch, llms.txt) is built from the values below.
import { localeFolder } from './locales.mjs';

export const sites = {
  current: 'go',
  rust: {
    name: 'Rust',
    title: 'monobank-rs',
    origin: 'https://monobank.ishawyha.dev',
    base: '/rust/',
    repo: 'https://github.com/OlexiyOdarchuk/monobank-rs',
    // SPDX identifiers: a dual licence is two entries.
    license: ['MIT', 'Apache-2.0'],
  },
  go: {
    name: 'Go',
    title: 'go-monobank-sdk',
    origin: 'https://olexiyodarchuk.github.io',
    base: '/go-monobank-sdk/',
    repo: 'https://github.com/OlexiyOdarchuk/go-monobank-sdk',
    license: ['MIT'],
  },
};

/** The other site: the one the switch leads to. */
export const other = sites.current === 'rust' ? 'go' : 'rust';

/**
 * The address of a page on one of the sites. `locale` is Starlight's: `undefined` (or
 * `'root'`) for the default language, `'en'` for English. `path` is below the language
 * folder, without a leading slash: `guides/personal/rates`.
 */
export function pageUrl(key, locale, path = '') {
  const site = sites[key];
  const tail = path ? `${path.replace(/^\/+|\/+$/g, '')}/` : '';
  return `${site.origin}${site.base}${localeFolder(locale)}${tail}`;
}

/**
 * A link from the current site to a page of one site, for the switch: just the path when
 * both sites are on the same host, so the link stays
 * on the host it was opened on; the full address otherwise.
 */
export function linkTo(key, locale, path = '') {
  const url = pageUrl(key, locale, path);
  const here = sites[sites.current];
  return sites[key].origin === here.origin ? url.slice(here.origin.length) : url;
}

/**
 * The path of a page of the current site, for links in pages that both sites have:
 * `sitePath('use-with-ai')` in a Ukrainian page, `sitePath('use-with-ai', 'en')` in an
 * English one. The base is the site's own, so the same page works on the other site.
 */
export function sitePath(slug, locale) {
  return `${sites[sites.current].base}${localeFolder(locale)}${slug.replace(/^\/+|\/+$/g, '')}/`;
}
