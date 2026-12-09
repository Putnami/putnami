import { describe, expect, it } from 'bun:test';
import { Glob } from 'bun';
import { readFileSync } from 'node:fs';
import { createMetricsSink, type EventRow, PAGE_VIEWS_METRIC } from '@putnami/analytics';
import { setCollector, TelemetryCollector } from '@putnami/application';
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

/**
 * Each translated notice, by locale: the `text` of every message, which is
 * what the page renders. The catalog also holds the English `source` of each
 * message, so a check against the raw file would pass on the English alone.
 */
const translatedNotices = (): [string, string][] =>
  [...new Glob('*/privacy.json').scanSync({ cwd: LOCALES_ROOT })].map((file) => {
    const catalog = JSON.parse(readFileSync(joinPath(LOCALES_ROOT, file), 'utf8')) as Record<string, { text?: string }>;
    return [
      file.split('/')[0] as string,
      Object.values(catalog)
        .map((message) => message.text ?? '')
        .join('\n'),
    ];
  });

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

/**
 * What the notice says for each attribute of `analytics.page_views`, by
 * locale: the phrase a reader finds the attribute under.
 */
const NOTICE_MARKERS: Record<string, Record<string, string>> = {
  route: { en: 'the route of the page', fr: 'la route de la page' },
  referrer_type: { en: 'the kind of site you arrived from', fr: 'le type de site d’où vous venez' },
  referrer_host: { en: 'its host name', fr: 'son nom d’hôte' },
  utm_source: { en: '<code>utm_source</code>', fr: '<code>utm_source</code>' },
  utm_campaign: { en: '<code>utm_campaign</code>', fr: '<code>utm_campaign</code>' },
  device_type: { en: 'your device type', fr: 'votre type d’appareil' },
  status_class: { en: "the class of the server's answer", fr: 'la classe de la réponse du serveur' },
};

/** The attribute names the metrics sink labels one page view with. */
async function pageViewAttributes(): Promise<string[]> {
  const collector = new TelemetryCollector();
  setCollector(collector);
  try {
    const sink = createMetricsSink({
      config: { serverPageViews: true, maxPathKeysPerDay: 2000 },
      isServerPageView: () => true,
      now: () => new Date('2026-12-01T12:00:00.000Z'),
    });
    await sink.write([
      {
        eventId: '0193e0a0-0000-7000-8000-000000000001',
        name: 'page_view',
        source: 'server',
        route: '/docs/[slug]',
        referrer: 'https://example.com/post',
        referrerType: 'other',
        utmSource: 'newsletter',
        utmCampaign: 'launch',
        country: null,
        deviceType: 'desktop',
        statusCode: 200,
        renderMs: null,
        engagementMs: 0,
      } as EventRow,
    ]);
    const names = new Set<string>();
    for (const bucket of collector.drainAll()) {
      for (const series of bucket.counterSeries ?? []) {
        if (series.name === PAGE_VIEWS_METRIC) {
          for (const key of Object.keys(series.attributes)) names.add(key);
        }
      }
    }
    return [...names].sort();
  } finally {
    setCollector(undefined);
  }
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

  specTest(
    'names every attribute a page view is counted by, in every catalog',
    { feature: FEATURE, requirement: REQUIREMENT, check: 'the-notice-names-every-page-view-attribute' },
    async () => {
      const page = privacySource();
      const notices = translatedNotices();
      const emitted = await pageViewAttributes();

      // Read from the sink the site composes, so an attribute a new version
      // adds fails here until the notice tells the visitor about it.
      expect(emitted.length).toBeGreaterThan(0);
      for (const attribute of emitted) {
        const markers = NOTICE_MARKERS[attribute];
        if (attribute === 'country') {
          // The country is `__none__` unless production names a trusted header.
          const prod = readFileSync(joinPath(import.meta.dir, '..', 'conf', 'env.prod.yaml'), 'utf8');
          expect(prod).not.toMatch(/^\s*countryHeader:\s*(?!""|''|#|$)\S/m);
          continue;
        }
        expect({ attribute, named: markers !== undefined }).toEqual({ attribute, named: true });
        expect(page).toContain((markers as Record<string, string>)['en']);
        for (const [locale, notice] of notices) {
          const marker = (markers as Record<string, string>)[locale];
          expect({ locale, attribute, marker: marker !== undefined }).toEqual({ locale, attribute, marker: true });
          expect(notice).toContain(marker as string);
        }
      }
    },
  );

  it('gives a visitor a way to reach the controller', () => {
    expect(privacySource()).toContain('mailto:contact@putnami.com');
  });

  it('is linked from every page', () => {
    expect(readFileSync(joinPath(SRC_ROOT, 'components', 'footer.tsx'), 'utf8')).toContain("to='/privacy'");
  });
});
