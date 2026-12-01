/**
 * Product-surface information architecture — the backbone of the "un-blobbed"
 * docs navigation.
 *
 * Organizing axis: workflow surface first. The CLI, TypeScript, Go, Python
 * and Cloud are first-level entry points because those are the questions
 * readers arrive with. Cloud graduated from secondary once its docs shipped
 * as a real section via the site-content bundle.
 *
 * This file is the one source of a surface's name: the site header, the docs
 * hub, the sidebar and the command palette all read it, so they never name a
 * section differently (`test/site-shell.test.tsx` checks the rendered pages).
 *
 * Client-safe: no server-only imports, so islands (command palette, mobile
 * drawer) and statically rendered pages can both consume it.
 */

import { type SupportStatus, type SupportSubject, statusLabel } from './support/catalog';

export interface Tool {
  /** Stable id used in URLs/keys. */
  id: string;
  /** Full display name, e.g. "TypeScript". */
  name: string;
  /** Short label used in the site header, the sidebar switcher and the command palette. */
  short: string;
  /** What the section holds, in two or three words, under its name in the sidebar and the command palette. */
  subtitle: string;
  /** Monospace glyph rendered in the tool badge. */
  glyph: string;
  /** Brand accent used to tint the glyph badge. */
  accent: string;
  /** One-line description shown on the docs hub cards. */
  blurb: string;
  /**
   * The subject in `putnami.support.json` whose reviewed status represents this
   * surface, or `null` when the catalog deliberately classifies nothing here.
   *
   * A status is a public commitment with exactly one reviewed home, so this
   * file names the subject and never restates its value. Surfaces resolve the
   * status server-side through `src/app/docs/loader.ts`; keeping only the
   * subject here also keeps this module client-safe.
   */
  supportSubject: SupportSubject | null;
  /** Entry-point URL for this surface's documentation. */
  href: string;
}

export const TOOLS: Record<string, Tool> = {
  ts: {
    id: 'ts',
    name: 'TypeScript',
    short: 'TypeScript',
    subtitle: 'language docs',
    glyph: 'TS',
    accent: '#3178c6',
    blurb: 'HTTP, React SSR, SQL and DI as minimal, opinionated primitives.',
    supportSubject: { kind: 'package', id: '@putnami/typescript' },
    href: '/docs/frameworks/typescript',
  },
  go: {
    id: 'go',
    name: 'Go',
    short: 'Go',
    subtitle: 'language docs',
    glyph: 'GO',
    accent: '#00add8',
    blurb: 'The same workspace model and conventions, compiled and concurrent.',
    supportSubject: { kind: 'package', id: '@putnami/go' },
    href: '/docs/frameworks/go',
  },
  py: {
    id: 'py',
    name: 'Python',
    short: 'Python',
    subtitle: 'experimental',
    glyph: 'PY',
    accent: '#ffd343',
    blurb:
      'Experimental workspace jobs and templates. Opt in explicitly: never on by default, and without Go or TypeScript parity.',
    supportSubject: { kind: 'package', id: '@putnami/python' },
    href: '/docs/frameworks/python',
  },
  tooling: {
    id: 'tooling',
    name: 'CLI',
    short: 'CLI',
    subtitle: 'workspace and jobs',
    glyph: 'CLI',
    accent: '#3fb950',
    blurb: 'The CLI, build system and test runner that drive every workspace.',
    supportSubject: { kind: 'package', id: '@putnami/cli' },
    href: '/docs/tooling-%26-workspace',
  },
  cloud: {
    id: 'cloud',
    name: 'Cloud',
    short: 'Cloud',
    subtitle: 'hosted service',
    glyph: 'CLD',
    accent: '#2dd4bf',
    blurb: 'Deploys, environments, build cache, CI and agents, as a hosted service.',
    // The managed platform is a hosted service, not a package or protocol you
    // depend on, so the support catalog deliberately classifies nothing for it.
    supportSubject: null,
    href: '/docs/platform',
  },
};

/**
 * Display order for tool grids, the home strip, and the command palette.
 *
 * Python keeps its documented position between Go and Cloud rather than
 * being appended last, so the reading order stays language-then-platform.
 */
export const TOOL_ORDER = ['tooling', 'ts', 'go', 'py', 'cloud'] as const;

const STATUS_COLORS: Record<SupportStatus, string> = {
  stable: 'var(--color-success)',
  preview: 'var(--color-primary)',
  experimental: 'var(--color-info)',
};

/**
 * Maps a reviewed support status to a semantic color token + human label.
 *
 * The vocabulary is the support protocol's closed three-value set. There is
 * deliberately no `evolving` or `beta` presentation: those are not wire values,
 * so a page that rendered one would be showing a status no catalog can hold.
 */
export function statusMeta(status: SupportStatus): { color: string; label: string } {
  return { color: STATUS_COLORS[status], label: statusLabel(status) };
}

/**
 * The surface whose docs section starts at a `/docs/...` path, if any. A
 * section root shows that surface's name in the sidebar and the breadcrumb,
 * so they match the site header, whatever the root page's own H1 says
 * ("Putnami Cloud"). Python keeps its H1, which states
 * that it is experimental (`python-is-marked-experimental` in the spec).
 */
export function surfaceOfDocsRoot(path: string): Tool | undefined {
  const wanted = path.replace(/\/+$/, '');
  return toolList().find((tool) => tool.id !== 'py' && decodeURIComponent(tool.href) === wanted);
}

/** Ordered list of tools for iteration. */
export function toolList(): Tool[] {
  return TOOL_ORDER.map((id) => TOOLS[id]);
}

/**
 * A language or monorepo tool a workspace runs through one Putnami extension,
 * and the reference that documents it.
 */
export interface RunTarget {
  /** Display name, e.g. "Java and Kotlin". */
  name: string;
  /** The extension a workspace declares to run it. */
  extension: string;
  /** Its reference page on this site. */
  href: string;
  /**
   * The subject in `putnami.support.json` whose reviewed status represents it.
   * Named, never restated: a subject the catalog does not classify yet renders
   * as having no reviewed status, and a reviewed entry shows up on the next
   * build without an edit here.
   */
  supportSubject: SupportSubject;
}

function extensionTarget(name: string, extension: string, href: string): RunTarget {
  return { name, extension, href, supportSubject: { kind: 'package', id: extension } };
}

function frameworkTarget(id: 'ts' | 'go' | 'py'): RunTarget {
  const { name, href, supportSubject } = TOOLS[id] as Tool;
  if (!supportSubject) throw new Error(`tools: the ${id} surface names no support subject`);
  return { name, extension: supportSubject.id, href, supportSubject };
}

/**
 * Every language Putnami runs: the three full extensions first, then each stack
 * extension, whose reference the languages section publishes.
 */
export const LANGUAGES: readonly RunTarget[] = [
  frameworkTarget('ts'),
  frameworkTarget('go'),
  frameworkTarget('py'),
  extensionTarget('Dart and Flutter', '@putnami/dart', '/docs/labs/languages/dart'),
  extensionTarget('.NET', '@putnami/dotnet', '/docs/labs/languages/dotnet'),
  extensionTarget('Java and Kotlin', '@putnami/java', '/docs/labs/languages/java'),
  extensionTarget('PHP', '@putnami/php', '/docs/labs/languages/php'),
  extensionTarget('Ruby', '@putnami/ruby', '/docs/labs/languages/ruby'),
  extensionTarget('Rust', '@putnami/rust', '/docs/labs/languages/rust'),
  extensionTarget('Swift', '@putnami/swift', '/docs/labs/languages/swift'),
];

/** Every monorepo tool Putnami runs a repository on, whose reference the monorepo tools section publishes. */
export const MONOREPO_TOOLS: readonly RunTarget[] = [
  extensionTarget('Bazel', '@putnami/bazel', '/docs/labs/monorepo-tools/bazel'),
  extensionTarget('moon', '@putnami/moon', '/docs/labs/monorepo-tools/moon'),
  extensionTarget('Nx', '@putnami/nx', '/docs/labs/monorepo-tools/nx'),
  extensionTarget('Pants', '@putnami/pants', '/docs/labs/monorepo-tools/pants'),
  extensionTarget('Rush', '@putnami/rush', '/docs/labs/monorepo-tools/rush'),
  extensionTarget('Turborepo', '@putnami/turbo', '/docs/labs/monorepo-tools/turbo'),
];

/** Human-readable page count label. */
export function pageCountLabel(count: number): string {
  return `${count} ${count === 1 ? 'page' : 'pages'}`;
}
