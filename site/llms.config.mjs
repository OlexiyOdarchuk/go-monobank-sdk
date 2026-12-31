// What llms.txt says about this SDK (scripts/build-llms.mjs writes the files). In English on
// purpose: the files are for assistants, and English works best for them.
import { sites } from './theme/sites.mjs';

const here = sites[sites.current];

export default {
  projectName: here.title,
  summary:
    'An unofficial Go SDK for the monobank APIs (personal, providers, corp-api, acquiring, installments, Open Banking, public jars). Guides with working code, the limits the bank really enforces, and rules for writing correct integrations. Not made by or affiliated with monobank.',
  details: [
    `These pages are the documentation of the unofficial SDK ${here.title}, written by its authors. They are not monobank's documentation: the bank's own is at https://api.monobank.ua/docs/ and https://monobank.ua/api-docs/acquiring.`,
    'Go 1.26 or newer, module github.com/OlexiyOdarchuk/go-monobank-sdk/v2. The reference of every item is on https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2. An Agent Skill with the same rules is in the repository, in skills/monobank.',
  ],
  optionalLinks: [
    {
      label: 'Agent Skill (rules and examples for assistants)',
      url: `${here.repo}/tree/main/skills/monobank`,
    },
    { label: 'Endpoint map as JSON', url: `${here.origin}${here.base}endpoints-go.json` },
    { label: 'Architecture of the SDK', url: `${here.repo}/blob/main/ARCHITECTURE.md` },
    { label: 'Repository', url: here.repo },
  ],
  // Pages left out of llms-small.txt: about the project, not about writing code.
  smallExclude: ['about', 'rust-and-go'],
};
