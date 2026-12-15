import { fileExists, makeDir, readFileContent, writeFileContent } from './fs.utils';
import { PackageLookup, packageImport } from './package-specifier';
import { getDirectoryName, joinPosixPath, resolvePath, toPosixPath } from './path.utils';

export class GeneratorHelper {
  private heads = new Set<string>();

  private buffer = [] as string[];

  private readonly packages = new PackageLookup();

  /** The files of linked workspace packages imported by a relative path because an exports map hides them. */
  private readonly hidden = new Map<string, Set<string>>();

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
      const files = this.hidden.get(resolved.hiddenBy) ?? new Set<string>();
      files.add(resolved.file);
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
    return [...this.hidden].map(([name, files]) => {
      const list = [...files].sort();
      return (
        `${this.fileName} imports ${list.join(', ')} of ${name} by a relative path: the exports map of ${name} ` +
        'does not expose them, and a tsconfig that sets rootDir refuses such an import (TS6059). ' +
        `Expose them in its exports, for example "./api/*": "./src/api/*.ts", or drop its exports map.`
      );
    });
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
    for (const warning of this.unexportedImportWarnings()) process.stderr.write(`warning: ${warning}\n`);

    return this.fileName;
  }
}
