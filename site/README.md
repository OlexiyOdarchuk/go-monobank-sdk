# The documentation site

Starlight pages for <https://monobank.ishawyha.dev/go/>, Ukrainian at the root and English
under `en/`. Node 22.23.4 or later in the 22 series.

```sh
npm ci --ignore-scripts
npm run dev                # open the /go/ path of the server
npm run check:contrast
npm run build              # every page, links, counterparts, JSON-LD
```

- **Pages** are in `src/content/docs/`, with the English one under `en/` at the same path.
  `counterpart` in the front matter is the page of the Rust site that the header switch opens,
  for example `guides/personal/rates`. It must be in `src/data/rust-pages.json`;
  `npm run update-rust-pages` reads that list again from the Rust site.
- **Code** is not typed into the pages. `<Example example="examples/docs/rates_test.go#convert" />`
  shows a region of a Go file (`// region: convert` ... `// endregion`), and
  `#ExampleNewBasket` the body of that function. CI compiles the files.
- **The endpoint map** is `src/data/endpoints-go.json`. A new client method needs an entry with
  its HTTP method and path; `go run ./site/scripts/endpoints` from the repository root checks the
  file against the sources, and `-write` puts it in order and fills in the links to the bank's
  documentation.
- **The note about the next release** and the marks in the endpoint map are switched off in
  `release.mjs`.
- `npm run build` also writes `llms.txt`, `llms-full.txt`, `llms-small.txt` from the English
  pages and packs `skills/monobank` into `monobank-skill.zip`.

The theme (`theme/`), the components and the build scripts come from
[monobank-rs](https://github.com/OlexiyOdarchuk/monobank-rs); `theme/sites.mjs` names the commit
and what differs. See [LICENSE-theme](LICENSE-theme) and the
[picture credits](../assets/brand/CREDITS.md).

`.github/workflows/site.yml` builds the site on pull requests. It publishes to GitHub Pages only
from `main` and only when the repository variable `DEPLOY_SITE` is `true`.
