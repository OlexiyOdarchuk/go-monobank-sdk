// The two sites as pages see them, so a page can say "this SDK" and "the other one" without
// naming either: `import { here, there, pageUrl, sitePath } from '~theme/here.mjs'` in an .mdx file.
import { other, pageUrl, sitePath, sites } from './sites.mjs';

/** This site: `name` ("Rust"), `title` ("monobank-rs"), `repo`, ... */
export const here = sites[sites.current];
/** The other site, with the same fields. */
export const there = sites[other];

export { pageUrl, sitePath };
