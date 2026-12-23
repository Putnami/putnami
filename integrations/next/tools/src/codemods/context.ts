// What a codemod gets: the files one migration writes into the Putnami
// project, read from that set before the disk, and the notes it leaves for a
// guided step.
import { existsSync, readFileSync } from 'node:fs';
import { join, posix } from 'node:path';
import { parse, type ts } from '../core/ast';
import { TEMPLATES } from './templates';

export class CodemodContext {
  /** Pending file contents, by workspace-relative path; null deletes. */
  readonly pending = new Map<string, string | null>();
  /** The guided steps left. */
  readonly notes: string[] = [];
  /** What the codemods did that the diff alone does not explain. */
  readonly done: string[] = [];

  constructor(
    readonly root: string,
    /** The project's workspace-relative directory. */
    readonly project: string,
    /** The project files this migration writes, which the codemods transform. */
    readonly files: string[],
    /** The names of the env block of next.config, which Next.js inlined in
     * the client bundle. */
    readonly publicEnv: ReadonlySet<string> = new Set(),
    /** The file of the Next.js app each written project file comes from. */
    readonly sources: ReadonlyMap<string, string> = new Map(),
    /** The workspace-relative app directory of the Next.js app. */
    readonly nextAppDir: string | null = null,
    /** The import aliases of the project, by prefix, such as `@/` → its
     * src/ directory, workspace-relative. */
    readonly aliases: ReadonlyMap<string, string> = new Map([['@/', posix.join(project, 'src')]]),
    /** The public values the project declares under putnami.react.public. */
    readonly declaredPublic: ReadonlySet<string> = new Set(),
  ) {}

  sourceFiles(): string[] {
    return this.files.filter((f) => /\.(t|j)sx?$/.test(f) && !f.endsWith('.d.ts'));
  }

  read(path: string): string {
    const p = this.pending.get(path);
    if (p !== undefined && p !== null) return p;
    return readFileSync(join(this.root, path), 'utf8');
  }

  exists(path: string): boolean {
    if (this.pending.has(path)) return this.pending.get(path) !== null;
    return existsSync(join(this.root, path));
  }

  parse(path: string): ts.SourceFile {
    return parse(path, this.read(path));
  }

  write(path: string, text: string) {
    if (!this.exists(path) || text !== this.read(path)) this.pending.set(path, text);
  }

  create(path: string, text: string) {
    if (!this.exists(path)) this.pending.set(path, text);
  }

  /** Lists a step left by hand. */
  note(message: string) {
    this.notes.push(message);
  }

  /** Reports what a codemod did, which leaves nothing by hand. */
  did(message: string) {
    this.done.push(message);
  }

  /** The project's app directory. */
  appDir(): string {
    return posix.join(this.project, 'src/app');
  }

  /** The project's API directory. */
  apiDir(): string {
    return posix.join(this.project, 'src/api');
  }

  /** The project's scan root of the route handlers outside /api. */
  routesDir(): string {
    return posix.join(this.project, 'src/routes');
  }

  /** How project code imports a module of its src/, through the `@/*` alias. */
  moduleImport(rel: string): string {
    return `@/${rel.replace(/\.(t|j)sx?$/, '')}`;
  }

  /** Writes a template under the project's src/ unless the file exists. */
  ensureTemplate(template: keyof typeof TEMPLATES, rel: string) {
    this.create(posix.join(this.project, 'src', rel), TEMPLATES[template]);
  }
}
