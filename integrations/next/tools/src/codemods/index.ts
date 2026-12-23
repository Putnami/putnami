// The codemods, in the order a migration runs them on the files it writes
// into the project. Each is idempotent: a second run changes nothing.
import { clientEnv } from './client-env';
import type { CodemodContext } from './context';
import { fetchCache } from './fetch-cache';
import { nextImports } from './next-imports';
import { nextIntl } from './next-intl';
import { pages } from './pages';
import { reactTypes } from './react-types';
import { routeHandlers } from './route-handlers';
import { serverOnly } from './server-only';

export type Codemod = { name: string; description: string; run: (ctx: CodemodContext) => void };

export const CODEMODS: Codemod[] = [
  {
    name: 'route-handlers',
    description:
      'route handlers become endpoints; NextResponse and NextRequest their Fetch counterparts; segment config dropped',
    run: routeHandlers,
  },
  {
    name: 'pages',
    description:
      'page, error and not-found default exports become page(), error() and notFound().render(); awaited params read with hooks',
    run: pages,
  },
  {
    name: 'next-imports',
    description: 'next/link, next/image, next/form and next/script become their @putnami/web or HTML counterparts',
    run: nextImports,
  },
  {
    name: 'next-intl',
    description: 'next-intl becomes use-intl, its core, and NextIntlClientProvider its IntlProvider',
    run: nextIntl,
  },
  { name: 'client-env', description: 'process.env reads of client modules are guarded', run: clientEnv },
  {
    name: 'fetch-cache',
    description: 'fetch(url, { next: { revalidate } }) becomes fetchWithRevalidate(url, seconds)',
    run: fetchCache,
  },
  { name: 'server-only', description: 'import "server-only" is removed', run: serverOnly },
  { name: 'react-types', description: 'useRef<T>() is given an initial value for the React 19 types', run: reactTypes },
];
