# Go SDK documentation

Use Node 22.23.4 or later in the 22 series. From this folder run
`npm ci` and `npm run dev`. Open the server's `/go-monobank-sdk/` path.
Run `npm run check:contrast` and `npm run build` before submitting changes.
Preview the production search index with `npm run preview`.

Keep Ukrainian pages in `src/content/docs/` and their English translations
under `en/` with the same path. Set `counterpart` to the Rust slug without
a locale or surrounding slashes. Use an empty string for the other home page.
Embed a Go program with `<Example file="examples/rates/main.go" />` or
add a `region` with the exact name of a Go example function in a test file.
The workflow compiles the original files. The build checks internal links,
example names and structured data.

Place a marker such as `// monobank:endpoint GET /bank/currency` on the
first line inside each public Client endpoint. Run gofmt. The build reads the method
name and writes `endpoints-go.json`, used by both language editions.
It also prepares the pictures, skill archive and `llms.txt`.
Restart the dev server after changing generated inputs.

The theme, brand assets and build utilities come from
[monobank-rs](https://github.com/OlexiyOdarchuk/monobank-rs/tree/7c73aa9cac50805fa9581486b3cb7c07e6b422e5).
See [LICENSE-theme](LICENSE-theme) and [picture credits](../assets/brand/CREDITS.md).
The Go project uses the GitHub Pages project path configured in `theme/sites.mjs`.

Select GitHub Actions as the publishing source in Settings → Pages before
the first deployment. Only pushes to main and manual runs on main publish.
