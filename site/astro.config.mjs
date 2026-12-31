// @ts-check
import starlight from '@astrojs/starlight';
import { defineConfig } from 'astro/config';
import starlightLinksValidator from 'starlight-links-validator';
import { defaultLocale, locales } from './theme/locales.mjs';
import { other, sites } from './theme/sites.mjs';

const here = sites[sites.current];
const there = sites[other];

export default defineConfig({
  site: here.origin,
  base: here.base,
  trailingSlash: 'always',
  integrations: [
    starlight({
      title: here.title,
      description:
        'Неофіційний Go SDK для API monobank: посібники з робочим кодом, реальні ліміти банку й Agent Skill для ШІ-асистентів.',
      // No plate behind the logo: a black card on the light theme, a white one on the dark.
      logo: {
        light: `./src/assets/brand/${sites.current}-courier-bare-light.svg`,
        dark: `./src/assets/brand/${sites.current}-courier-bare-dark.svg`,
        alt: '',
        replacesTitle: false,
      },
      favicon: '/pictures/favicon.svg',
      // Ukrainian at the site root, English under en/ (theme/locales.mjs).
      defaultLocale,
      locales,
      social: [{ icon: 'github', label: 'GitHub', href: here.repo }],
      editLink: { baseUrl: `${here.repo}/edit/main/site/` },
      customCss: ['./theme/tokens.css', './theme/starlight.css'],
      routeMiddleware: './theme/route-data.ts',
      components: {
        SiteTitle: './theme/SiteTitle.astro',
        LanguageSelect: './theme/LanguageLink.astro',
        // One button, a sun or a moon, instead of the Auto / Light / Dark menu.
        ThemeSelect: './theme/ThemeToggle.astro',
      },
      expressiveCode: {
        // One dark theme in both modes: a code block is a "card" on the page.
        themes: ['github-dark'],
        useStarlightUiThemeColors: false,
        styleOverrides: {
          codeBackground: 'var(--mono-code-bg)',
          borderColor: 'var(--mono-code-border)',
          borderRadius: '0.5rem',
          codeFontFamily: 'var(--sl-font-mono)',
          codeFontSize: '0.875rem',
          codeLineHeight: '1.65',
          frames: {
            editorTabBarBackground: 'var(--mono-code-bg)',
            // A terminal is the same black as other code, its title bar split off by a hairline.
            terminalTitlebarBackground: 'var(--mono-code-bg)',
            terminalBackground: 'var(--mono-code-bg)',
            // A fixed light line: the code is black in both page themes, so one value works for both.
            terminalTitlebarBorderBottomColor: 'rgb(255 255 255 / 0.1)',
            editorActiveTabBackground: 'var(--mono-code-bg)',
            editorActiveTabBorderColor: 'var(--mono-code-border)',
            editorActiveTabIndicatorTopColor: 'var(--mono-chip)',
            editorTabBarBorderBottomColor: 'var(--mono-code-border)',
            frameBoxShadowCssValue: 'none',
          },
        },
      },
      head: [
        { tag: 'meta', attrs: { property: 'og:image:width', content: '1200' } },
        { tag: 'meta', attrs: { property: 'og:image:height', content: '630' } },
        { tag: 'meta', attrs: { name: 'twitter:card', content: 'summary_large_image' } },
      ],
      // The labels are Ukrainian (the default language); English is in `translations`.
      // The order follows the reader: start, the API they call, what to get right before
      // production, then the assistant, the other SDK and the project.
      sidebar: [
        {
          label: 'Початок',
          translations: { en: 'Start' },
          items: [{ autogenerate: { directory: 'start' } }],
        },
        {
          label: 'Персональний API',
          translations: { en: 'Personal API' },
          items: [{ autogenerate: { directory: 'guides/personal' } }],
        },
        {
          label: 'Еквайринг',
          translations: { en: 'Acquiring' },
          items: [{ autogenerate: { directory: 'guides/acquiring' } }],
        },
        {
          label: 'Бізнес (corp-api)',
          translations: { en: 'Business (corp-api)' },
          items: [{ autogenerate: { directory: 'guides/business' } }],
        },
        {
          label: 'API провайдерів',
          translations: { en: 'Providers API' },
          items: [{ autogenerate: { directory: 'guides/corporate' } }],
        },
        {
          label: 'Покупка частинами',
          translations: { en: 'Installments' },
          items: [{ autogenerate: { directory: 'guides/installment' } }],
        },
        {
          label: 'Open Banking',
          items: [{ autogenerate: { directory: 'guides/openbanking' } }],
        },
        {
          label: 'Laravel Go',
          items: [{ autogenerate: { directory: 'guides/laravel' } }],
        },
        {
          label: 'Для продакшну',
          translations: { en: 'In production' },
          items: [{ autogenerate: { directory: 'solutions' } }],
        },
        { slug: 'endpoints' },
        { slug: 'use-with-ai' },
        {
          // The page that the two sites share. Its label names this SDK first.
          slug: 'rust-and-go',
          label: `${here.name} і ${there.name}`,
          translations: { en: `${here.name} and ${there.name}` },
        },
        { slug: 'about' },
      ],
      plugins: [
        starlightLinksValidator({
          errorOnInconsistentLocale: true,
          // Generated files, not pages.
          exclude: [
            `${here.base}llms.txt`,
            `${here.base}llms-full.txt`,
            `${here.base}llms-small.txt`,
            `${here.base}monobank-skill.zip`,
            `${here.base}endpoints-go.json`,
          ],
        }),
      ],
    }),
  ],
});
