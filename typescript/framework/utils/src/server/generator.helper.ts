import { fileExists, makeDir, readFileContent, writeFileContent } from './fs.utils';
import { PackageLookup, packageImportSpecifier } from './package-specifier';
import { getDirectoryName, joinPosixPath, resolvePath, toPosixPath } from './path.utils';

export class GeneratorHelper {
  private heads = new Set<string>();

  private buffer = [] as string[];

  private readonly packages = new PackageLookup();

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
    return packageImportSpecifier(this.fileName, target, this.packages) ?? source;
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

    return this.fileName;
  }
}
