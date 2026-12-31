// The endpoint map: src/data/endpoints-go.json, one entry for each method of a client. The
// file is checked against the Go sources by scripts/endpoints/main.go.
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { newMethods } from '../release.mjs';
import { sites } from '../theme/sites.mjs';

/** Whether the last release does not have the method. */
export const isNew = (entry) => newMethods.has(`${entry.package}.${entry.item}`);

// pkg.go.dev shows the last release, so a newer method is linked to the source of its package.
export const goLink = (entry) =>
  isNew(entry)
    ? `${sites.go.repo}/tree/main/${entry.package}`
    : `https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/${entry.package}#${entry.item}`;

/** One row for each API, HTTP method and path, with every Go method that calls it. */
export function endpointRows() {
  // The build runs in site/. (import.meta.url points into the build output, not here.)
  const entries = JSON.parse(readFileSync(resolve(process.cwd(), 'src/data/endpoints-go.json'), 'utf8'));
  for (const name of newMethods) {
    if (!entries.some((e) => `${e.package}.${e.item}` === name)) throw new Error(`release.mjs: no method ${name} in the endpoint map`);
  }
  const rows = new Map();
  for (const entry of entries) {
    const { api, method, path } = entry;
    const key = `${api} ${method} ${path}`;
    if (!rows.has(key)) rows.set(key, { api, method, path, items: [] });
    const row = rows.get(key);
    row.items.push(entry);
    row.bank ??= entry.bank;
  }
  return [...rows.values()];
}
