// The site's languages. Ukrainian is the default and is served at the site root; English
// is under `en/`. The bank is Ukrainian, so the default is too. Shared by every site that
// copies this folder; the Go site uses the same layout.
export const locales = {
  root: { label: 'Українська', lang: 'uk' },
  en: { label: 'English', lang: 'en' },
};

/** The short names on the language switch, as on the hub page: «УКР | EN». */
export const shortLabels = { uk: 'УКР', en: 'EN' };

/** Starlight's name for the locale served at the root of the site. */
export const defaultLocale = 'root';

/**
 * The folder a locale lives in below the site's base, with a trailing slash: `''` for the
 * root locale (Starlight reports it as `undefined`), `'en/'` for English.
 */
export const localeFolder = (locale) => (locale && locale !== 'root' ? `${locale}/` : '');
