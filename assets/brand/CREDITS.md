# Artwork credits

The pictures in this folder are compositions of existing artwork. None of the characters was drawn for this project.

- **Ferris the crab**: by Karen Rustad Tölva, from <https://rustacean.net>, dedicated to the public domain (CC0). Taken from `rustacean-flat-happy.svg`. In the pictures here, the two claws are rotated so that they hold the card.
- **The gophers**: from [MariaLetta/free-gophers-pack](https://github.com/MariaLetta/free-gophers-pack), CC0. Characters 61 and 75 are used. In character 61 the banknote the gopher holds is replaced by the card. The Go gopher was originally designed by Renée French (CC BY 4.0). The pack's drawings are based on her design.
- **The card, signal and motion lines**: made for this project. "mono" is written in our own type, not the bank's logotype. The pictures contain no monobank logo or other monobank artwork, because this SDK is unofficial and is not made by monobank.

The `*-bare` files (`rust-courier`, `go-courier`, `passing-air`) are the same drawings with the card's colours, the motion lines and the gopher's ground shadow behind CSS custom properties (`--card-bg`, `--card-fg`, `--card-chip`, `--card-edge`, `--ink-lines`, `--shadow`, `--shadow-opacity`; black card, dark lines and a black shadow by default), so a page shows a black card on a light background and a white one on a dark background, with no plate behind the characters. On the dark theme every effect around the characters is white: the motion lines and the dotted flight path (`--ink-lines`) in full white, the shadow a white at 0.3 opacity (`--shadow`, `--shadow-opacity`; a fill-opacity, not an 8-digit hex colour, which older SVG renderers do not read). The variable files carry only the light defaults; the page sets the dark values. `*-bare-light.svg` (black card) and `*-bare-dark.svg` (white card) have the colours fixed, for an `<img>`. The variable `*-bare.svg` files are used in two places: `passing-air-bare.svg` is pasted into the hub pages (`edge/scripts/inline-art.mjs`), and the courier ones are the source of each docs site's favicon (`site/scripts/prepare.mjs`). `scripts/brand-bare.mjs` writes all of them from the originals; run it after an original changes (`--check` tells whether they are up to date).

| File | Used for |
|---|---|
| `rust-courier.svg` | Rust site logo, favicon and social preview |
| `go-courier.svg` | Go site logo, favicon and social preview (go-monobank-sdk) |
| `passing-air.svg` | The "Rust and Go" page on both sites and its social preview |
| `passing-air-favicon.svg` | The hub's favicon (`monobank.ishawyha.dev`): `passing-air-bare` cut square, the black card in every browser theme. Written by `scripts/brand-bare.mjs`; the PNG and ICO versions come from `edge/scripts/make-favicons.mjs` |

## Animations

`../animations/hero-*.svg` moves these same drawings: Ferris and the gopher of
`passing-air-bare.svg`, with the same credits as above. Ferris's claws and eyes and the
gopher's arms and pupils turn around their joints and are not redrawn. The gopher's legs and feet, the
card and the motion lines are made for this project. The word "mono" on the card is a path
of Geologica 600, not text. Each SVG names the authors in a comment. The files are copied
unchanged from monobank-rs, where `site/animations/build.mjs` writes them.

## Fonts

The typefaces are in `assets/fonts/`, with their licences, sources and hashes in its README: Geologica (SIL OFL 1.1, Copyright 2020 The Geologisk Project Authors per the licence file in `google/fonts`, "The Geologica Project Authors" per the font's own metadata, <https://github.com/googlefonts/geologica>; designed by Monokrom, Sindre Bremnes and Frode Helland) for headings and text, and Roboto Mono (SIL OFL 1.1, Copyright 2015 The Roboto Mono Project Authors, <https://github.com/googlefonts/robotomono>) for code. Neither declares a Reserved Font Name; both files are subsets cut from the `google/fonts` repository.
