import { fileExists, makeDir, readFileContent, writeFileContent } from './fs.utils';
import { emitHookWarning } from './hook-events';
import { PackageLookup, packageImport } from './package-specifier';
import { getDirectoryName, joinPosixPath, resolvePath, toPosixPath } from './path.utils';

/** The hidden files this process warned about, absolute, so generators that import the same files name them once. */
const reportedWarnings = new Set<string>();

export class GeneratorHelper {
  private heads = new Set<string>();

  private buffer = [] as string[];

  private readonly packages = new PackageLookup();

  /**
   * The files of linked workspace packages imported by a relative path because
   * an exports map hides them: each package's path-to-file map, by name.
   */
  private readonly hidden = new Map<string, Map<string, string>>();

  constructor(private fileName: string) {}

  /**
   * Returns the import specifier for a file, in forward-slash form: a Windows
   * separator in a specifier is an escape sequence, and in a derived module
   * name it is not a valid identifier character.
   */
  normalizeImport(file: string) {
    let moduleSource = toPosixPath(file).replace(/\.(ts|tsx|js|jsx)$/, '');
    if (moduleSource.charAt(0) === '/') {
      moduleSource = `.${moduleSource}`;
    } else if (moduleSource.charAt(0) !== '.') {
      moduleSource = `./${moduleSource}`;
    }

    return moduleSource;
  }

  /**
   * The specifier through which the generated file imports `file`, a path
   * relative to the generated file's folder (joined to `relativeTo` when
   * given). A file of another package of the workspace, such as the route
   * folder a library exports, is imported through that package's name when it
   * resolves from the generated file and exposes the file: a relative import
   * would make the compiler take it as a source of the importing project,
   * which a `rootDir` refuses. Any other file keeps its relative path.
   */
  importSource(file: string, relativeTo = ''): string {
    const source = joinPosixPath(relativeTo, this.normalizeImport(file));
    if (!source.startsWith('../')) return source;
    const target = resolvePath(getDirectoryName(this.fileName), relativeTo, file);
    const resolved = packageImport(this.fileName, target, this.packages);
    if (resolved && 'specifier' in resolved) return resolved.specifier;
    if (resolved) {
      const files = this.hidden.get(resolved.hiddenBy) ?? new Map<string, string>();
      files.set(resolved.file, target);
      this.hidden.set(resolved.hiddenBy, files);
    }
    return source;
  }

  /**
   * One warning per workspace package whose exports map hides a file this
   * generated module imports: the import stays relative, and a tsconfig that
   * sets rootDir refuses it at the type-check. Empty when there is none.
   */
  unexportedImportWarnings(): string[] {
    return [...this.hidden].map(([name, files]) => unexportedImportWarning(name, [...files.keys()].sort()));
  }

  getModuleName(file: string, suffix = ''): string {
    const moduleSource = this.normalizeImport(file);
    return moduleSource.replace(/[.\-/[\]()]/g, '_') + suffix;
  }

  addImportDefault(file: string, suffix = '', relativeTo = ''): string {
    const moduleSource = this.normalizeImport(file);
    const moduleName = moduleSource.replace(/[.\-/[\]()]/g, '_') + suffix;
    this.heads.add(`import ${moduleName} from '${this.importSource(file, relativeTo)}';`);

    return moduleName;
  }

  addImportModule(file: string, relativeTo = ''): string {
    const moduleSource = this.normalizeImport(file);
    const moduleName = moduleSource.replace(/[.\-/[\]()]/g, '_');
    this.heads.add(`import * as ${moduleName} from '${this.importSource(file, relativeTo)}';`);

    return moduleName;
  }

  getLazyImport(file: string, relativeTo = ''): string {
    return `() => import('${this.importSource(file, relativeTo)}')`;
  }

  appendHead(line: string) {
    this.heads.add(line);

    return this;
  }

  append(line: string) {
    this.buffer.push(line);

    return this;
  }

  write() {
    const file = this.fileName;
    const heads = [...this.heads];
    heads.push('');

    makeDir(getDirectoryName(file), { recursive: true });
    const data = heads.concat(this.buffer).join('\n');
    if (!fileExists(file) || readFileContent(file, 'utf8') !== data) {
      writeFileContent(file, data);
    }
    // Each hidden file is named once per process, whichever generated module imports it first.
    for (const [name, files] of this.hidden) {
      const fresh = [...files].filter(([, target]) => !reportedWarnings.has(target));
      if (fresh.length === 0) continue;
      for (const [, target] of fresh) reportedWarnings.add(target);
      emitHookWarning(unexportedImportWarning(name, fresh.map(([file]) => file).sort()));
    }

    return this.fileName;
  }
}

/**
 * The warning for files of `name` its exports map hides, with an exports entry
 * that would expose them: their common folder under a subpath of the same
 * name, `src/` left out, mapped with their extension.
 */
function unexportedImportWarning(name: string, files: readonly string[]): string {
  const byExtension = new Map<string, string[]>();
  for (const file of files) {
    const extension = file.slice(file.lastIndexOf('.'));
    byExtension.set(extension, [...(byExtension.get(extension) ?? []), file]);
  }
  // One entry per extension, each under a subpath of its own: one exports key maps one extension.
  const entries = [...byExtension].map(([extension, group], i) => {
    const folder = commonFolder(group);
    const subpath = folder.replace(/^\.\/src(?=\/|$)/, '.');
    const key =
      byExtension.size > 1 && i > 0
        ? `${subpath === '.' ? '' : subpath}/${extension.slice(1)}/*`
        : `${subpath === '.' ? '' : subpath}/*`;
    return `"${key.startsWith('/') ? `.${key}` : key}": "${folder}/*${extension}"`;
  });
  return (
    `generated loaders import ${files.join(', ')} of ${name} by a relative path: its exports map does not expose ` +
    `them, and a tsconfig that sets rootDir refuses such an import (TS6059). Expose them, for example with ${entries.join(', ')}, ` +
    'or remove the exports map of the package.'
  );
}

/** The deepest folder that holds every file, `.` for the package root. */
function commonFolder(files: readonly string[]): string {
  const folders = files.map((file) => file.slice(0, file.lastIndexOf('/')).split('/'));
  const common: string[] = [];
  for (let i = 0; folders.every((folder) => folder[i] !== undefined && folder[i] === folders[0]?.[i]); i++) {
    common.push(folders[0]?.[i] as string);
  }
  return common.join('/') || '.';
}
