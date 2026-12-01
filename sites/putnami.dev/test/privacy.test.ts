import { describe, expect, it } from 'bun:test';
import { Glob } from 'bun';
import { readFileSync } from 'node:fs';
import { specTest } from '@putnami/spectest';
import { joinPath } from '@putnami/utils';
import { siteEvents } from '../src/analytics';

const FEATURE = 'putnami-dev/cookieless-audience-measurement';
const REQUIREMENT = 'what-the-site-records-is-what-the-notice-says';

const SRC_ROOT = joinPath(import.meta.dir, '..', 'src');
const PRIVACY_DIR = joinPath(SRC_ROOT, 'app', 'privacy');
const LOCALES_ROOT = joinPath(import.meta.dir, '..', 'locales');

/** The notice as the page renders it: its markup and its default-locale messages. */
const privacySource = (): string =>
  ['page.tsx', 'privacy.messages.ts'].map((file) => readFileSync(joinPath(PRIVACY_DIR, file), 'utf8')).join('\n');

/** Each translated notice, by locale: every catalog has to state the same facts. */
const translatedNotices = (): [string, string][] =>
  [...new Glob('*/privacy.json').scanSync({ cwd: LOCALES_ROOT })].map((file) => [
    file.split('/')[0] as string,
    readFileSync(joinPath(LOCALES_ROOT, file), 'utf8'),
  ]);

/**
 * Every action name the site moves, read from the source rather than from a
 * list a maintainer keeps in their head: `track('name'` and `useTrack()`
 * calls, plus the declarative `data-track` attributes.
 */
function trackedNames(): Set<string> {
  const names = new Set<string>();
  for (const file of new Glob('**/*.{ts,tsx}').scanSync({ cwd: SRC_ROOT })) {
    if (file === 'analytics.ts') {
      continue;
    }
    const source = readFileSync(joinPath(SRC_ROOT, file), 'utf8');
    for (const match of source.matchAll(/\btrack\(\s*(?:useContext<[^>]+>\(\)\s*,\s*)?'([a-z0-9_]+)'/g)) {
      names.add(match[1] as string);
    }
    for (const match of source.matchAll(/data-track='([a-z0-9_]+)'/g)) {
      names.add(match[1] as string);
    }
  }
  return names;
}

describe('the audience-measurement notice', () => {
  specTest(
    'names every action the site declares',
    { feature: FEATURE, requirement: REQUIREMENT, check: 'the-notice-names-every-declared-action' },
    () => {
      const page = privacySource();

      // The notice is the only place a visitor can read what is recorded, so
      // a new action that never reaches it is collection nobody was told about.
      for (const name of Object.keys(siteEvents)) {
        expect(page).toContain(name);
      }
      expect(translatedNotices().length).toBeGreaterThan(0);
      for (const [, notice] of translatedNotices()) {
        for (const name of Object.keys(siteEvents)) {
          expect(notice).toContain(name);
        }
      }
    },
  );

  specTest(
    'declares every action the site actually tracks',
    { feature: FEATURE, requirement: REQUIREMENT, check: 'every-tracked-action-is-declared' },
    () => {
      const declared = new Set(Object.keys(siteEvents));
      const tracked = trackedNames();

      // An undeclared name throws at the call site server-side and is dropped
      // on arrival from the browser — a click that silently measures nothing.
      expect(tracked.size).toBeGreaterThan(0);
      for (const name of tracked) {
        expect(declared).toContain(name);
      }
    },
  );

  specTest(
    'states that only totals are kept, in every catalog',
    { feature: FEATURE, requirement: REQUIREMENT, check: 'the-notice-states-that-only-counters-are-kept' },
    () => {
      const page = privacySource();

      // The site composes no database, so the plugin keeps counts and nothing
      // else: every catalog says so and names no retention period.
      expect(page).toContain('No individual event is kept');
      expect(page).not.toContain('database, which we operate');
      for (const [locale, notice] of translatedNotices()) {
        expect(`${locale}: ${notice}`).not.toMatch(/\b(90|760)\b/);
      }
    },
  );

  specTest(
    'declares no database, so the plugin counts in metrics',
    { feature: FEATURE, requirement: REQUIREMENT, check: 'the-site-declares-no-database' },
    () => {
      const main = readFileSync(joinPath(SRC_ROOT, 'main.ts'), 'utf8');
      const requirements = JSON.parse(
        readFileSync(joinPath(import.meta.dir, '..', 'infra', 'requirements.json'), 'utf8'),
      ) as { databases?: unknown[] };

      // Composing `sql()` is what selects the Postgres sink; without it the
      // analytics plugin stores nothing, which is what the notice states.
      expect(requirements.databases ?? []).toEqual([]);
      expect(main).not.toContain('.use(sql(');
      expect(main).not.toContain('@putnami/database');
    },
  );

  it('gives a visitor a way to reach the controller', () => {
    expect(privacySource()).toContain('mailto:contact@putnami.com');
  });

  it('is linked from every page', () => {
    expect(readFileSync(joinPath(SRC_ROOT, 'components', 'footer.tsx'), 'utf8')).toContain("to='/privacy'");
  });
});
