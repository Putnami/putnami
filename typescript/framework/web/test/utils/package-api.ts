import { resolve } from 'node:path';
import ts from 'typescript';

/**
 * The public API of the package, read by the TypeScript compiler from its
 * entries: the SSR entry, the browser entry and the dev entry.
 */

const packageRoot = resolve(import.meta.dir, '..', '..');

/** The package's entries, by the path a consumer imports. */
export const ENTRIES = {
  '@putnami/web': 'src/index.ts',
  '@putnami/web (browser)': 'src/index.browser.ts',
  '@putnami/web/dev': 'src/client/dev/hot-update.dev.ts',
} as const;

export type Entry = keyof typeof ENTRIES;

/**
 * A declaration React Router ships, or its stand-in the walker's fixture reads
 * now that the package installs no React Router.
 */
const fromReactRouter = (declaration: ts.Declaration): boolean =>
  /[\\/]node_modules[\\/](?:\.bun[\\/][^\\/]+[\\/]node_modules[\\/])?(?:react-router|@remix-run)[\\/]|[\\/]fixtures[\\/]package-api[\\/]react-router\.d\.ts$/.test(
    declaration.getSourceFile().fileName,
  );

/** A declaration of TypeScript's libraries or another package: its members are not the package's API. */
const fromElsewhere = (declaration: ts.Declaration): boolean =>
  /[\\/]node_modules[\\/]/.test(declaration.getSourceFile().fileName);

/** A class member no consumer can read, a subclass included: private or `#private`. */
const isHidden = (symbol: ts.Symbol): boolean =>
  (symbol.declarations ?? []).some(
    (declaration) =>
      (ts.getCombinedModifierFlags(declaration) & ts.ModifierFlags.Private) !== 0 ||
      ((declaration as ts.NamedDeclaration).name !== undefined &&
        ts.isPrivateIdentifier((declaration as ts.NamedDeclaration).name as ts.Node)),
  );

/** A module the walker is proven on, compiled with the entries. */
export const WALKER_FIXTURE = 'test/fixtures/package-api/leaks.ts';

let program: { checker: ts.TypeChecker; exports: Map<string, ts.Symbol[]> } | undefined;

/** The compiled entries and the walker's fixture, built once per test process. */
function compiled(): { checker: ts.TypeChecker; exports: Map<string, ts.Symbol[]> } {
  if (program) return program;
  const config = ts.getParsedCommandLineOfConfigFile(
    resolve(packageRoot, 'tsconfig.json'),
    {},
    {
      ...ts.sys,
      onUnRecoverableConfigFileDiagnostic: (diagnostic) => {
        throw new Error(ts.flattenDiagnosticMessageText(diagnostic.messageText, '\n'));
      },
    },
  );
  const modules = [...Object.values(ENTRIES), WALKER_FIXTURE];
  const built = ts.createProgram(
    modules.map((file) => resolve(packageRoot, file)),
    { ...config?.options, noEmit: true },
  );
  const checker = built.getTypeChecker();
  const exports = new Map<string, ts.Symbol[]>();
  for (const file of modules) {
    const source = built.getSourceFile(resolve(packageRoot, file));
    const module = source && checker.getSymbolAtLocation(source);
    if (!module) throw new Error(`${file} does not compile to a module`);
    exports.set(file, checker.getExportsOfModule(module));
  }
  program = { checker, exports };
  return program;
}

/** The names an entry exports, values and types. */
export function exportedNames(entry: Entry): string[] {
  return (compiled().exports.get(ENTRIES[entry]) ?? []).map((symbol) => symbol.name).sort();
}

/** The property names of an interface an entry exports. */
export function interfaceKeys(entry: Entry, name: string): string[] {
  const { checker, exports } = compiled();
  const exported = exports.get(ENTRIES[entry])?.find((candidate) => candidate.name === name);
  if (!exported) throw new Error(`${entry} exports no ${name}`);
  const symbol = exported.flags & ts.SymbolFlags.Alias ? checker.getAliasedSymbol(exported) : exported;
  return checker
    .getDeclaredTypeOfSymbol(symbol)
    .getProperties()
    .map((property) => property.name);
}

/**
 * Each export of an entry that names a React Router type, with where: a
 * re-export of React Router, or the path through its type to the React Router
 * type it reaches (a parameter, a return type, a property, an index signature,
 * a type argument, a type parameter's constraint or default).
 */
export function exportsNamingReactRouter(entry: Entry): string[] {
  return moduleExportsNamingReactRouter(ENTRIES[entry]);
}

/** {@link exportsNamingReactRouter} for any module compiled with the entries. */
export function moduleExportsNamingReactRouter(file: string): string[] {
  const { checker, exports } = compiled();
  const found: string[] = [];
  for (const exported of exports.get(file) ?? []) {
    const symbol = exported.flags & ts.SymbolFlags.Alias ? checker.getAliasedSymbol(exported) : exported;
    if (symbol.declarations?.some(fromReactRouter)) {
      found.push(`${exported.name}: re-exports React Router`);
      continue;
    }
    const reached = reachReactRouter(checker, symbol);
    if (reached) found.push(`${exported.name}${reached}`);
  }
  return found;
}

/**
 * The first path, breadth first and with no depth limit, from the types of
 * `symbol` to a type React Router declares, or undefined.
 */
function reachReactRouter(checker: ts.TypeChecker, symbol: ts.Symbol): string | undefined {
  const queue: { type: ts.Type; path: string }[] = [];
  const seen = new Set<ts.Type>();
  const push = (type: ts.Type | undefined, path: string): void => {
    if (type && !seen.has(type)) {
      seen.add(type);
      queue.push({ type, path });
    }
  };
  const pushTypeParameters = (parameters: readonly ts.TypeParameter[] | undefined, path: string): void => {
    for (const parameter of parameters ?? []) {
      push(parameter.getConstraint(), `${path}<${parameter.symbol?.name} extends>`);
      push(parameter.getDefault(), `${path}<${parameter.symbol?.name} =>`);
    }
  };
  if (symbol.flags & ts.SymbolFlags.Type) {
    const declared = checker.getDeclaredTypeOfSymbol(symbol);
    push(declared, '');
    for (const declaration of symbol.declarations ?? []) {
      for (const parameter of ts.getEffectiveTypeParameterDeclarations(
        declaration as ts.DeclarationWithTypeParameters,
      )) {
        const type = checker.getTypeAtLocation(parameter) as ts.TypeParameter;
        pushTypeParameters([type], '');
      }
    }
  }
  if (symbol.flags & ts.SymbolFlags.Value) push(checker.getTypeOfSymbol(symbol), '');
  for (let next = queue.shift(); next; next = queue.shift()) {
    const { type, path } = next;
    const named = [type.aliasSymbol, type.getSymbol()].find((s) => s?.declarations?.length);
    if (named?.declarations?.some(fromReactRouter)) return `${path}: ${checker.typeToString(type)}`;
    for (const argument of type.aliasTypeArguments ?? []) push(argument, `${path}<>`);
    if (type.flags & ts.TypeFlags.Object && (type as ts.ObjectType).objectFlags & ts.ObjectFlags.Reference) {
      for (const argument of checker.getTypeArguments(type as ts.TypeReference)) push(argument, `${path}<>`);
      // An instantiation's members are its generic declaration's, with the
      // arguments above put in: walk the declaration once, not each instantiation.
      const target = (type as ts.TypeReference).target;
      if (target && target !== type) {
        push(target, path);
        continue;
      }
    }
    if (type.isUnionOrIntersection()) {
      for (const member of type.types) push(member, path);
    }
    if (type.flags & ts.TypeFlags.TypeParameter) {
      pushTypeParameters([type as ts.TypeParameter], path);
    }
    if (type.flags & ts.TypeFlags.Conditional) {
      const conditional = type as ts.ConditionalType;
      push(conditional.checkType, `${path}<check>`);
      push(conditional.extendsType, `${path}<extends>`);
      push(checker.getTypeFromTypeNode(conditional.root.node.trueType), `${path}<true>`);
      push(checker.getTypeFromTypeNode(conditional.root.node.falseType), `${path}<false>`);
    }
    if (type.flags & ts.TypeFlags.IndexedAccess) {
      push((type as ts.IndexedAccessType).objectType, `${path}[object]`);
      push((type as ts.IndexedAccessType).indexType, `${path}[index]`);
    }
    if (type.flags & ts.TypeFlags.Index) push((type as ts.IndexType).type, `${path}<keyof>`);
    if (type.flags & ts.TypeFlags.TemplateLiteral) {
      for (const part of (type as ts.TemplateLiteralType).types) push(part, `${path}<template>`);
    }
    if (named?.declarations?.some(fromElsewhere)) continue;
    // A mapped type over a generic key: its key constraint and its template.
    for (const declaration of type.getSymbol()?.declarations ?? []) {
      if (ts.isMappedTypeNode(declaration)) {
        const constraint = declaration.typeParameter.constraint;
        if (constraint) push(checker.getTypeFromTypeNode(constraint), `${path}<in>`);
        if (declaration.type) push(checker.getTypeFromTypeNode(declaration.type), `${path}<as>`);
      }
    }
    // What an interface or a class extends.
    if (type.flags & ts.TypeFlags.Object && (type as ts.ObjectType).objectFlags & ts.ObjectFlags.ClassOrInterface) {
      for (const base of checker.getBaseTypes(type as ts.InterfaceType)) push(base, `${path}<base>`);
    }
    for (const signature of [...type.getCallSignatures(), ...type.getConstructSignatures()]) {
      pushTypeParameters(signature.getTypeParameters(), path);
      for (const parameter of signature.getParameters()) {
        push(checker.getTypeOfSymbol(parameter), `${path}(${parameter.name})`);
      }
      push(signature.getReturnType(), `${path} =>`);
    }
    if (type.flags & ts.TypeFlags.Object) {
      for (const info of checker.getIndexInfosOfType(type)) push(info.type, `${path}[]`);
      for (const property of type.getProperties()) {
        if (isHidden(property)) continue;
        push(checker.getTypeOfSymbol(property), `${path}.${property.name}`);
      }
    }
  }
  return undefined;
}
