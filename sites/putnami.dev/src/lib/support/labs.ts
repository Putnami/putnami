/**
 * Labs: the surfaces that are not stable yet, grouped out of the main
 * navigation so a newcomer can tell them from the supported core.
 *
 * This module names each Labs surface and the catalog subject that carries its
 * status. It never restates a status: the generated `/docs/labs` page and the
 * banner on every Labs page read it from the reviewed catalog.
 * Client-safe: a pure function of the catalog it is handed.
 */
import { LANGUAGES, MONOREPO_TOOLS, type RunTarget } from '../tools';
import { type SupportCatalog, type SupportStatus, type SupportSubject, statusLabel, statusOf } from './catalog';
import { UNCLASSIFIED_LABEL } from './languages';

/** Docs section of Labs. The `NN-` prefix orders it and derives `/docs/labs`. */
export const LABS_SECTION = '13-labs';

/** URL prefix of every Labs page. */
export const LABS_PATH = 'labs';

/** One Labs surface: one extension, one section of Labs. */
export interface LabsSurface {
  /** Section slug under `/docs/labs`. */
  slug: string;
  name: string;
  /** One sentence on what it does. */
  summary: string;
  subject: SupportSubject;
}

/** The Labs surfaces that each have one extension and one section. */
export const LABS_SURFACES: readonly LabsSurface[] = [
  {
    slug: 'spec-driven-development',
    name: 'Spec-driven development',
    summary: 'Features, specs and decisions recorded next to the code, and checked by the build.',
    subject: { kind: 'package', id: '@putnami/sdd' },
  },
  {
    slug: 'agent-workflows',
    name: 'Agent workflows',
    summary: 'Skills that let a coding agent plan, build, check and review a change.',
    subject: { kind: 'package', id: '@putnami/contributor' },
  },
  {
    slug: 'observe',
    name: 'Observe',
    summary: 'Reads a repository you already have, and reports what each change affects in your CI.',
    subject: { kind: 'package', id: '@putnami/observe' },
  },
];

/** Stack extensions: every language other than the three full extensions. */
export const STACK_EXTENSIONS: readonly RunTarget[] = LANGUAGES.filter((target) =>
  target.href.startsWith('/docs/labs/'),
);

/** The verbs the Labs index shows for each language, in its column order. */
export const LANGUAGE_VERBS = ['lint', 'test', 'build', 'serve', 'image'] as const;

/** One verb of the Labs index: `image` is the container image the `package` job builds. */
export type LanguageVerb = (typeof LANGUAGE_VERBS)[number];

/** One language on the Labs index, with the verbs its extension runs. */
export interface LabsLanguage extends RunTarget {
  verbs: readonly LanguageVerb[];
}

/** The extensions that run a language from its sources, with no build step. */
const NO_BUILD_STEP: ReadonlySet<string> = new Set(['@putnami/python', '@putnami/ruby', '@putnami/php']);

/**
 * The languages of the Labs index: Python, then each stack extension. Each
 * extension's manifest declares these verbs; a test reads the manifests.
 */
export const LABS_LANGUAGES: readonly LabsLanguage[] = LANGUAGES.filter(
  (target) => target.extension === '@putnami/python' || STACK_EXTENSIONS.includes(target),
).map((target) => ({
  ...target,
  verbs: LANGUAGE_VERBS.filter((verb) => verb !== 'build' || !NO_BUILD_STEP.has(target.extension)),
}));

/** The catalog status of each extension a page names, by extension id. */
export type TargetStatuses = Readonly<Record<string, SupportStatus | undefined>>;

/**
 * The catalog status of each subject, by its id. A subject the catalog does
 * not classify has no entry.
 */
export function catalogStatuses(
  catalog: SupportCatalog,
  subjects: readonly SupportSubject[],
): Record<string, SupportStatus> {
  const statuses: Record<string, SupportStatus> = {};
  for (const subject of subjects) {
    const status = statusOf(catalog, subject);
    if (status) statuses[subject.id] = status;
  }
  return statuses;
}

/** The catalog status of each extension the Labs index names, by extension id. */
export function labsIndexStatuses(catalog: SupportCatalog): Record<string, SupportStatus> {
  return catalogStatuses(catalog, [
    ...LABS_SURFACES.map((surface) => surface.subject),
    ...LABS_LANGUAGES.map((language) => language.supportSubject),
    ...MONOREPO_TOOLS.map((tool) => tool.supportSubject),
  ]);
}

/** Targets that share one catalog status, in the order of the first of them. */
export interface StatusGroup<T extends RunTarget = RunTarget> {
  targets: readonly T[];
  status: SupportStatus | undefined;
}

/**
 * Split targets by the status the catalog gives them, so a page shows one tag
 * per group and a promotion moves a target to its own group on the next build.
 */
export function groupByStatus<T extends RunTarget>(targets: readonly T[], statuses: TargetStatuses): StatusGroup<T>[] {
  const groups = new Map<SupportStatus | undefined, T[]>();
  for (const target of targets) {
    const status = statuses[target.extension];
    groups.set(status, [...(groups.get(status) ?? []), target]);
  }
  return [...groups].map(([status, members]) => ({ targets: members, status }));
}

/**
 * The catalog subject whose status a Labs page carries, from its URL path
 * (without `/docs/`). Pages that span several subjects, such as an index with
 * a status table, return `undefined`: their table carries each status.
 */
export function labsSubjectFor(urlPath: string): SupportSubject | undefined {
  const segments = urlPath.split('/').filter(Boolean);
  if (segments[0] !== LABS_PATH || segments.length < 2) return undefined;
  const surface = LABS_SURFACES.find((candidate) => candidate.slug === segments[1]);
  if (surface) return surface.subject;
  const href = `/docs/${segments.slice(0, 3).join('/')}`;
  const target = [...STACK_EXTENSIONS, ...MONOREPO_TOOLS].find((candidate) => candidate.href === href);
  return target?.supportSubject;
}

/** Whether a URL path (without `/docs/`) is a Labs page. */
export function isLabsPath(urlPath: string): boolean {
  return urlPath === LABS_PATH || urlPath.startsWith(`${LABS_PATH}/`);
}

function label(catalog: SupportCatalog, subject: SupportSubject): string {
  const status = statusOf(catalog, subject);
  return status ? statusLabel(status) : UNCLASSIFIED_LABEL;
}

function targetRows(catalog: SupportCatalog, targets: readonly RunTarget[]): string[] {
  return targets.map(
    (target) =>
      `| [${target.name}](${target.href}) | \`${target.extension}\` | ${label(catalog, target.supportSubject)} |`,
  );
}

/**
 * Render the published `/docs/labs` page from the reviewed catalog: every Labs
 * surface with the status the catalog gives its extension.
 */
export function renderLabsPage(catalog: SupportCatalog): string {
  const python: SupportSubject = { kind: 'package', id: '@putnami/python' };
  const lines: string[] = [
    '# Labs',
    '',
    'Labs holds what works today but is not stable yet. A release can change it',
    'without a migration path. The status column comes from the support catalog',
    'each time the site is built. [Support status](/docs/support) says what each',
    'status commits to.',
    '',
    'To start with the CLI, TypeScript and Go, read',
    '[Getting started](/docs/getting-started).',
    '',
    '| Surface | What it does | Extension | Status |',
    '| --- | --- | --- | --- |',
    ...LABS_SURFACES.map(
      (surface) =>
        `| [${surface.name}](/docs/${LABS_PATH}/${surface.slug}) | ${surface.summary} | \`${surface.subject.id}\` | ${label(catalog, surface.subject)} |`,
    ),
    `| [Python](/docs/frameworks/python) | Python services and libraries in a workspace, after an explicit opt-in. | \`${python.id}\` | ${label(catalog, python)} |`,
    '',
    '## Stack extensions',
    '',
    'A stack extension runs a language with the build tools it already uses,',
    'such as Cargo for Rust or Gradle and Maven for Java.',
    '[Languages and monorepo tools](/docs/labs/languages) lists every language',
    'Putnami runs.',
    '',
    '| Language | Extension | Status |',
    '| --- | --- | --- |',
    ...targetRows(catalog, STACK_EXTENSIONS),
    '',
    '## Monorepo integrations',
    '',
    'An integration runs a repository that another monorepo tool already builds.',
    '[Adopt Putnami on an existing monorepo](/docs/labs/monorepo-tools/adopt-putnami-on-an-existing-monorepo)',
    'walks each tool through `putnami init --from <tool>`.',
    '',
    '| Tool | Extension | Status |',
    '| --- | --- | --- |',
    ...targetRows(catalog, MONOREPO_TOOLS),
    '',
  ];
  return lines.join('\n');
}

/**
 * Pages that moved into Labs, by their old URL path (without `/docs/`). Each
 * entry also moves every page under its old path, so an old link answers a 301
 * to the same page in Labs.
 */
const MOVED_TO_LABS: readonly (readonly [string, string])[] = [
  ['concepts/spec-driven-development', 'labs/spec-driven-development/why'],
  ['how-to/write-a-feature-spec', 'labs/spec-driven-development/write-a-feature-spec'],
  ['how-to/bring-your-external-specs', 'labs/spec-driven-development/bring-your-external-specs'],
  ['how-to/observe-a-change-in-your-ci', 'labs/observe/observe-a-change-in-your-ci'],
  ['how-to/adopt-putnami-on-an-existing-monorepo', 'labs/monorepo-tools/adopt-putnami-on-an-existing-monorepo'],
  ['getting-started/existing-repository', 'labs/observe/existing-repository'],
  ['spec-driven-development', 'labs/spec-driven-development'],
  ['tooling-&-workspace/observe', 'labs/observe'],
  ['languages', 'labs/languages'],
  ['monorepo-tools', 'labs/monorepo-tools'],
];

/** The Labs URL of a page that moved there, or `undefined`. */
export function resolveMovedToLabs(urlPath: string): string | undefined {
  for (const [from, to] of MOVED_TO_LABS) {
    if (urlPath === from) return `/docs/${to}`;
    if (urlPath.startsWith(`${from}/`)) return `/docs/${to}${urlPath.slice(from.length)}`;
  }
  return undefined;
}
