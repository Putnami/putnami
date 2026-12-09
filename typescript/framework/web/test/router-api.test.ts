import { describe, expect } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { ENTRIES, type Entry, exportedNames, exportsNamingReactRouter } from './utils/package-api';

const routerApi = {
  feature: 'typescript/web-application-delivery',
  requirement: 'router-api',
} as const;

/** The hooks React Router offers that the framework's router does not keep. */
const DROPPED_HOOKS = [
  'useBlocker',
  'useBeforeUnload',
  'useRoutes',
  'useOutlet',
  'useOutletContext',
  'useNavigationType',
  'useLinkClickHandler',
  'useResolvedPath',
  'useFormAction',
  'useSubmit',
];

const entries = Object.keys(ENTRIES) as Entry[];

describe('the router API', () => {
  specTest(
    'names no React Router type in any export of the package',
    { ...routerApi, check: 'no-public-export-names-a-react-router-type' },
    () => {
      const found = entries.flatMap((entry) => exportsNamingReactRouter(entry).map((use) => `${entry} ${use}`));

      expect(found).toEqual([]);
    },
    30_000,
  );

  specTest(
    'exports none of the hooks its router drops',
    { ...routerApi, check: 'the-dropped-router-hooks-are-not-exported' },
    () => {
      for (const entry of entries) {
        expect(exportedNames(entry).filter((name) => DROPPED_HOOKS.includes(name))).toEqual([]);
      }
    },
    30_000,
  );
});
