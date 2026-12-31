// Page-head additions that depend on the page's language, on `sites.mjs` or on the build
// environment. Part of the shared theme: the Go site copies it unchanged. Everything else
// the head needs (canonical, hreflang with x-default, og:title, og:description,
// og:site_name, the sitemap link) Starlight already writes from `site`, `locales` and the
// page's front matter.
import { defineRouteMiddleware } from '@astrojs/starlight/route-data';
import config from 'virtual:starlight/user-config';
import { other, pageUrl, sites } from './sites.mjs';

/** Open Graph wants language_TERRITORY; Starlight writes the bare language. */
const OG_LOCALE: Record<string, string> = { en: 'en_US', uk: 'uk_UA' };
const ogLocale = (lang: string): string => OG_LOCALE[lang] ?? lang;

/** Whether the page is the home page of its language: the root's id is empty, English is `en`. */
const isHome = (id: string): boolean => id === '' || Object.keys(config.locales ?? {}).includes(id);

/**
 * What search engines read from the home page: the SDK as a piece of source code, and a
 * link to the other SDK. The two are equals (maintainer, 2026-12-17), so each site links
 * to the other with `relatedLink`; neither says it is based on the other.
 */
function sourceCode(locale: string | undefined, lang: string, description: string) {
  const here = sites[sites.current];
  return {
    '@type': 'SoftwareSourceCode',
    name: here.title,
    description,
    url: pageUrl(sites.current, locale),
    inLanguage: lang,
    codeRepository: here.repo,
    programmingLanguage: { '@type': 'ComputerLanguage', name: here.name },
    // A list reads as "all of them apply": a dual licence is one SPDX expression instead.
    license: here.license.length > 1
      ? here.license.join(' OR ')
      : `https://spdx.org/licenses/${here.license[0]}.html`,
    relatedLink: [pageUrl(other, locale)],
  };
}

/** Search results cut a title at about 60 characters. */
const TITLE_MAX = 60;

/**
 * Starlight writes `<title>` as "page | site". The site's name goes when the page title
 * already holds it (the home page) or when it would push the title past `TITLE_MAX`.
 */
function pageTitle(title: string, siteTitle: string): string {
  const full = `${title} | ${siteTitle}`;
  return title.includes(siteTitle) || full.length > TITLE_MAX ? title : full;
}

export const onRequest = defineRouteMiddleware((context) => {
  const route = context.locals.starlightRoute;
  const lang = route.lang;

  // Replace Starlight's `og:locale` rather than add a second one.
  const head = route.head.filter(
    (tag) => !(tag.tag === 'meta' && tag.attrs?.property === 'og:locale'),
  );
  const title = head.find((tag) => tag.tag === 'title');
  if (title) {
    title.content = pageTitle(route.entry.data.title, sites[sites.current].title);
  }
  head.push({ tag: 'meta', attrs: { property: 'og:locale', content: ogLocale(lang) } });
  for (const locale of Object.values(config.locales ?? {})) {
    if (locale && locale.lang !== lang) {
      head.push({ tag: 'meta', attrs: { property: 'og:locale:alternate', content: ogLocale(locale.lang) } });
    }
  }

  // The link-preview picture, and what it shows for people who cannot see it. A page
  // can name its own in the front matter (`ogImage: pair`); the rest have the site's.
  const pair = route.entry.data.ogImage === 'pair';
  const picture = pair ? `og-pair-${lang}.png` : `og-${sites.current}.png`;
  const url = `${sites[sites.current].origin}${sites[sites.current].base}${picture}`;
  const alt = context.locals.t(pair ? 'ogImageAltPair' : `ogImageAlt.${sites.current}`);
  head.push({ tag: 'meta', attrs: { property: 'og:image', content: url } });
  head.push({ tag: 'meta', attrs: { name: 'twitter:image', content: url } });
  head.push({ tag: 'meta', attrs: { property: 'og:image:alt', content: alt } });
  head.push({ tag: 'meta', attrs: { name: 'twitter:image:alt', content: alt } });

  // The generated 404 page is not an article.
  if (route.entry.id !== '404') {
    const { title, description } = route.entry.data;
    const canonical = head.find((tag) => tag.tag === 'link' && tag.attrs?.rel === 'canonical');
    const pageAddress = canonical?.attrs?.href;
    const article = {
      '@type': 'TechArticle',
      url: pageAddress,
      mainEntityOfPage: pageAddress,
      headline: title,
      description,
      inLanguage: lang,
      isPartOf: { '@type': 'WebSite', url: pageUrl(sites.current, route.locale) },
    };
    const graph = isHome(route.entry.id)
      ? [article, sourceCode(route.locale, lang, description ?? '')]
      : [article];
    head.push({
      tag: 'script',
      attrs: { type: 'application/ld+json' },
      content: JSON.stringify({ '@context': 'https://schema.org', '@graph': graph }).replace(/</g, '\\u003c'),
    });
  }

  // Search Console ownership. Set the GOOGLE_SITE_VERIFICATION variable of the repository
  // (the workflow passes it to the build); unset or empty, nothing is written.
  const verification = process.env.GOOGLE_SITE_VERIFICATION?.trim();
  if (verification) {
    head.push({ tag: 'meta', attrs: { name: 'google-site-verification', content: verification } });
  }

  route.head = head;
});
