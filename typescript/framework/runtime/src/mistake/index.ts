/**
 * A framework mistake: what is wrong, the change that fixes it and the page
 * that explains it, as one structured value a terminal or another tool
 * renders. Built only when the mistake is raised, at composition, build or
 * dev time, so a served request never pays for it.
 */
export interface FrameworkMistake {
  /** Stable identifier, `<area>.<mistake>` (for example `di.not-registered`). */
  readonly code: string;
  /** What is wrong, in one sentence. */
  readonly message: string;
  /** The change that fixes it. */
  readonly fix: string;
  /** Absolute URL of the documentation page that explains it. */
  readonly docs: string;
  /** The file to change, relative to the project root, when known. */
  readonly file?: string;
  /** The 1-based line in `file`, when known. */
  readonly line?: number;
  /** The other mistakes of the same kind the same check found, each with its own file and fix. */
  readonly also?: readonly FrameworkMistake[];
}

/** An error that carries the {@link FrameworkMistake} it reports. */
export interface FrameworkMistakeError extends Error {
  readonly mistake: FrameworkMistake;
}

const DOCS_ROOT = 'https://putnami.dev/docs/frameworks/typescript';

/** The URL of a TypeScript framework documentation page, and of a section of it. */
export function frameworkDocs(page: string, section?: string): string {
  return `${DOCS_ROOT}/${page}${section ? `#${section}` : ''}`;
}

/** The terminal text of a mistake: the message, then the file, the fix, the page and the others. */
export function formatMistake(mistake: FrameworkMistake): string {
  const at = mistake.file ? `\n  File: ${mistake.file}${mistake.line ? `:${mistake.line}` : ''}` : '';
  const also = (mistake.also ?? [])
    .map((other) => `\n  Also: ${other.file ? `${other.file}: ` : ''}${other.fix}`)
    .join('');
  return `${mistake.message}${at}\n  Fix: ${mistake.fix}\n  Docs: ${mistake.docs}${also}`;
}

/** The mistake an error reports, or `undefined` when it reports none. */
export function mistakeOf(error: unknown): FrameworkMistake | undefined {
  if (typeof error !== 'object' || error === null) return undefined;
  const mistake = (error as { mistake?: unknown }).mistake;
  if (typeof mistake !== 'object' || mistake === null) return undefined;
  const { code, message, fix, docs } = mistake as Record<string, unknown>;
  return typeof code === 'string' && typeof message === 'string' && typeof fix === 'string' && typeof docs === 'string'
    ? (mistake as FrameworkMistake)
    : undefined;
}

/**
 * An error whose message is the terminal text of its mistake. A framework
 * error that already has a base class carries `mistake` itself and builds its
 * message with {@link formatMistake}.
 */
export class FrameworkMistakeException extends Error implements FrameworkMistakeError {
  constructor(readonly mistake: FrameworkMistake) {
    super(formatMistake(mistake));
    this.name = 'FrameworkMistakeException';
  }
}
