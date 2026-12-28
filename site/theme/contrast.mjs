// Checks the text colours of tokens.css against WCAG AA (4.5:1 for text).
//
//     node theme/contrast.mjs
//
// It reads tokens.css, so a change of the accent (the Go site's blue, for instance) is
// checked as it is. The accent's readable shades are computed here the way the CSS
// computes them (OKLCH lightness clamped), and the static fallbacks are checked too.
import { readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const css = readFileSync(join(dirname(fileURLToPath(import.meta.url)), 'tokens.css'), 'utf8');

/** Custom properties declared in the block that starts with `selector`. */
function block(selector) {
  const start = css.indexOf(`${selector} {`);
  const body = css.slice(start, css.indexOf('}', start));
  const map = {};
  for (const m of body.matchAll(/(--[\w-]+):\s*(#[0-9a-fA-F]{6})\s*;/g)) map[m[1]] = m[2];
  return map;
}
const root = block(':root');
const light = { ...root, ...block(":root[data-theme='light']") };
const dark = root;

const srgb = (hex) => [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16) / 255);
const linear = (c) => (c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4);
const luminance = (rgb) => {
  const [r, g, b] = rgb.map(linear);
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
};
const ratio = (a, b) => {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x);
  return (hi + 0.05) / (lo + 0.05);
};

// sRGB <-> OKLCH (Björn Ottosson's matrices), for the accent's derived shades.
const toOklab = (rgb) => {
  const [r, g, b] = rgb.map(linear);
  const l = Math.cbrt(0.4122214708 * r + 0.5363325363 * g + 0.0514459929 * b);
  const m = Math.cbrt(0.2119034982 * r + 0.6806995451 * g + 0.1073969566 * b);
  const s = Math.cbrt(0.0883024619 * r + 0.2817188376 * g + 0.6299787005 * b);
  return [
    0.2104542553 * l + 0.793617785 * m - 0.0040720468 * s,
    1.9779984951 * l - 2.428592205 * m + 0.4505937099 * s,
    0.0259040371 * l + 0.7827717662 * m - 0.808675766 * s,
  ];
};
const fromOklab = ([L, a, b]) => {
  const l = (L + 0.3963377774 * a + 0.2158037573 * b) ** 3;
  const m = (L - 0.1055613458 * a - 0.0638541728 * b) ** 3;
  const s = (L - 0.0894841775 * a - 1.291485548 * b) ** 3;
  const lin = [
    4.0767416621 * l - 3.3077115913 * m + 0.2309699292 * s,
    -1.2684380046 * l + 2.6097574011 * m - 0.3413193965 * s,
    -0.0041960863 * l - 0.7034186147 * m + 1.707614701 * s,
  ];
  const gamma = (c) => (c <= 0.0031308 ? 12.92 * c : 1.055 * c ** (1 / 2.4) - 0.055);
  return lin.map((c) => Math.min(1, Math.max(0, gamma(c))));
};
// Mirrors `oklch(from accent <lightness> min(c, <cap>) h)` of tokens.css.
const shade = (hex, clamp, chromaCap) => {
  const [L, a, b] = toOklab(srgb(hex));
  const chroma = Math.hypot(a, b);
  const scale = chroma > chromaCap ? chromaCap / chroma : 1;
  return fromOklab([clamp(L), a * scale, b * scale]);
};
const hexOf = (rgb) => '#' + rgb.map((c) => Math.round(c * 255).toString(16).padStart(2, '0')).join('');

let failed = 0;
function check(mode, name, fg, bgName, bg, min = 4.5) {
  const value = ratio(fg, bg);
  const ok = value >= min;
  if (!ok) failed += 1;
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${mode.padEnd(5)} ${name.padEnd(30)} on ${bgName.padEnd(10)} ${value.toFixed(2)}`);
}

for (const [mode, tokens, clamp, cap] of [
  ['light', light, (L) => Math.min(L, 0.49), 0.15],
  ['dark', dark, (L) => Math.max(L, 0.74), 0.17],
]) {
  const accentText = shade(tokens['--mono-accent'], clamp, cap);
  console.log(`${mode}: accent text is ${hexOf(accentText)}`);
  for (const bgName of ['--mono-bg', '--mono-bg-raised', '--mono-bg-sunken']) {
    const bg = srgb(tokens[bgName]);
    for (const name of ['--mono-text-strong', '--mono-text', '--mono-text-soft']) {
      check(mode, name, srgb(tokens[name]), bgName, bg);
    }
    check(mode, 'accent text (computed)', accentText, bgName, bg);
    check(mode, '--mono-accent-text-fallback', srgb(tokens['--mono-accent-text-fallback']), bgName, bg);
  }
  const wash = srgb(tokens['--mono-bg']).map((c, i) => c * 0.86 + srgb(tokens['--mono-accent'])[i] * 0.14);
  check(mode, 'accent text on its wash', accentText, 'wash', wash);
}
// Text on a solid accent fill (primary buttons), and the code blocks (dark in both modes).
check('both', 'ink on the accent fill', srgb(root['--mono-card']), '--mono-accent', srgb(root['--mono-accent']));
check('both', 'code text (#e6edf3) on code bg', srgb('#e6edf3'), '--mono-code-bg', srgb(root['--mono-code-bg']));

if (failed > 0) {
  console.error(`\n${failed} pair(s) under 4.5:1`);
  process.exit(1);
}
