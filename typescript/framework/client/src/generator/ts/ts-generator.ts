import type { FieldIR, MethodIR, ServiceIR, SpecIR } from '../ir.type';
import { assertSafeIdentifier, operationTypeBase, toKebabCase } from '../string-utils';
import { generateStrictTypeScriptClient } from './strict-ts-generator';

/**
 * Options for the TypeScript client generator.
 */
export interface TsGeneratorOptions {
  /**
   * npm package name of the client project the sources are emitted into (e.g.
   * "@myorg/users-api-client"). The client project's own `package.json`
   * declares it; the generated sources do not repeat it.
   */
  packageName: string;
}

/**
 * Represents a generated file.
 */
export interface GeneratedFile {
  path: string;
  content: string;
}

/**
 * Generate TypeScript client code from a SpecIR.
 *
 * Produces the generated closure of a client project, every path under `src/`:
 * - One client class file per service
 * - A types.ts file with all request/response interfaces
 * - An index.ts that re-exports everything
 *
 * The client project's `package.json` and `tsconfig.json` are authored and
 * committed beside it; the generator writes neither.
 */
export function generateTypeScriptClient(spec: SpecIR, _options: TsGeneratorOptions): GeneratedFile[] {
  if (spec.contract) {
    return generateStrictTypeScriptClient(spec);
  }
  // The spec is untrusted input. Every spec-derived name that will be emitted
  // in an identifier position is validated up front, before any code is
  // rendered — a hostile name aborts generation instead of injecting code.
  assertSpecIdentifiers(spec);

  const files: GeneratedFile[] = [];

  // Generate types.ts with all interfaces
  files.push({
    path: 'src/types.ts',
    content: generateTypesFile(spec),
  });

  // Generate one client file per service
  for (const service of spec.services) {
    files.push({
      path: `src/${toKebabCase(service.className)}.ts`,
      content: generateClientFile(service, spec),
    });
  }

  // Generate index.ts
  files.push({
    path: 'src/index.ts',
    content: generateIndexFile(spec),
  });

  return files;
}

// ---------------------------------------------------------------------------
// Identifier safety
// ---------------------------------------------------------------------------

/**
 * Validate every spec-derived name that this generator interpolates in an
 * identifier position (never escapable, unlike string literals which go
 * through {@link sanitizeStringLiteral}):
 *
 * - service class names (class declaration, index re-export, kebab-cased file name)
 * - method names
 * - the `operationTypeBase(operationId)` base of the per-operation
 *   `…Params` / `…Query` / `…Body` / `…Response` interface names: it is legal
 *   by construction, so what is checked is that no two operations share it
 * - path/query/body/response field names (interface members, object keys, and
 *   `params.<name>` / `query.<name>` property access)
 * - named-type names and their fields
 * - type tokens (`tsType`, `bodyType`, `responseType`)
 *
 * Throws on the first unsafe name, so a hostile spec aborts generation instead
 * of injecting executable code into the consumer's app.
 */
function assertSpecIdentifiers(spec: SpecIR): void {
  assertReusableTypeIdentifiers(spec);
  for (const service of spec.services) assertServiceIdentifiers(service);
  assertDistinctOperationTypeBases(spec);
}

/**
 * The per-operation interfaces of every service land in one `types.ts`, and
 * `operationTypeBase` is not injective: ids that differ only in punctuation
 * (`get_Widgets_Id` and `get.widgets_Id`, `a$b` and `ab`) share a base. Emitting
 * both would declare the same interface twice, which surfaces later as a
 * duplicate-identifier error over the whole generated project, so fail here
 * with the pair instead.
 */
function assertDistinctOperationTypeBases(spec: SpecIR): void {
  const bases = new Map<string, string>();
  for (const service of spec.services) {
    for (const method of service.methods) {
      const base = operationTypeBase(method.operationId);
      const previous = bases.get(base);
      if (previous !== undefined && previous !== method.operationId) {
        throw new Error(
          `Operations ${JSON.stringify(previous)} and ${JSON.stringify(method.operationId)} both generate the type name ` +
            `${JSON.stringify(base)}; rename one operationId so the two produce distinct TypeScript symbols.`,
        );
      }
      bases.set(base, method.operationId);
    }
  }
}

// biome-ignore lint/complexity/noExcessiveCognitiveComplexity: every reusable identifier category needs its own context
function assertReusableTypeIdentifiers(spec: SpecIR): void {
  assertDistinctErrorSymbols(spec);
  if (spec.namedTypes) {
    for (const [name, fields] of Object.entries(spec.namedTypes)) {
      assertSafeIdentifier(name, 'named type');
      assertSafeFields(fields, `named type ${JSON.stringify(name)}`);
    }
  }
  if (spec.enums) {
    for (const name of Object.keys(spec.enums)) assertSafeIdentifier(name, 'enum type');
  }
  if (spec.unions) {
    for (const [name, union] of Object.entries(spec.unions)) {
      assertSafeIdentifier(name, 'union type');
      assertSafeIdentifier(union.discriminator, `discriminator of union ${JSON.stringify(name)}`);
      for (const variant of union.variants) {
        if (variant.fields) assertSafeFields(variant.fields, `variant ${JSON.stringify(variant.tag)} of union ${name}`);
      }
    }
  }
}

/**
 * The `<Operation>Errors` union and `is<Operation>Error` guard share the types
 * file with every reusable type: a component of the same name would be
 * declared twice, so generation fails naming both.
 */
function assertDistinctErrorSymbols(spec: SpecIR): void {
  const taken = new Set([
    ...Object.keys(spec.namedTypes ?? {}),
    ...Object.keys(spec.enums ?? {}),
    ...Object.keys(spec.unions ?? {}),
  ]);
  for (const service of spec.services) {
    for (const method of service.methods) {
      if (!method.errorResponses?.length) continue;
      const base = operationTypeBase(method.operationId);
      for (const symbol of [`${base}Errors`, `is${base}Error`]) {
        if (taken.has(symbol)) {
          throw new Error(
            `Operation ${JSON.stringify(method.operationId)} generates ${symbol}, which a component of the contract already names; rename one.`,
          );
        }
      }
    }
  }
}

// biome-ignore lint/complexity/noExcessiveCognitiveComplexity: every generated symbol position is validated locally
function assertServiceIdentifiers(service: ServiceIR): void {
  assertSafeIdentifier(service.className, `client class name of service ${JSON.stringify(service.name)}`);

  // Symbol normalization is not injective: two canonical operation ids that
  // differ only in punctuation collapse onto one method name. Emitting both
  // would produce a class with a duplicated member, so fail with the pair
  // rather than shipping source that does not compile.
  const symbols = new Map<string, string>();
  for (const method of service.methods) {
    const where = `operation ${JSON.stringify(method.operationId)}`;
    assertSafeIdentifier(method.name, `method name of ${where}`);
    const previous = symbols.get(method.name);
    if (previous !== undefined && previous !== method.operationId) {
      throw new Error(
        `Operations ${JSON.stringify(previous)} and ${JSON.stringify(method.operationId)} both generate the method ` +
          `${JSON.stringify(method.name)}; rename one operationId so the two produce distinct TypeScript symbols.`,
      );
    }
    symbols.set(method.name, method.operationId);
    if (method.params) assertSafeFields(method.params, `path parameter of ${where}`);
    if (method.query) assertSafeFields(method.query, `query parameter of ${where}`);
    if (method.body) assertSafeFields(method.body, `body field of ${where}`);
    if (method.response) assertSafeFields(method.response, `response field of ${where}`);
    if (method.bodyType) assertSafeTypeToken(method.bodyType, `body type of ${where}`);
    if (method.responseType) assertSafeTypeToken(method.responseType, `response type of ${where}`);
    for (const error of method.errorResponses ?? []) {
      // A member name is quoted where it is not an identifier; its type must still be a safe token.
      for (const field of error.fields ?? []) {
        assertSafeTypeToken(
          field.tsType,
          `type of error ${error.status} field ${JSON.stringify(field.name)} of ${where}`,
        );
      }
      if (error.typeName) assertSafeTypeToken(error.typeName, `error ${error.status} type of ${where}`);
    }
  }
}

function assertSafeFields(fields: FieldIR[], context: string): void {
  for (const field of fields) {
    assertSafeIdentifier(field.name, context);
    assertSafeTypeToken(field.tsType, `type of field ${JSON.stringify(field.name)} (${context})`);
  }
}

/**
 * A type token must be a plain identifier (a primitive or the name of a shared
 * named type) or the exact `Record<string, unknown>` produced by the readers'
 * inline-object degrade rule — anything else could splice code into the
 * generated source.
 */
function assertSafeTypeToken(tsType: string, context: string): void {
  if (tsType === 'Record<string, unknown>') return;
  assertSafeIdentifier(tsType, context);
}

// ---------------------------------------------------------------------------
// Types file
// ---------------------------------------------------------------------------

function generateTypesFile(spec: SpecIR): string {
  const lines: string[] = ['// Auto-generated by @putnami/client — do not edit', ''];

  lines.push(...renderEnumDeclarations(spec.enums));
  lines.push(...renderUnionDeclarations(spec.unions));

  // Shared named types first — reused models referenced (by name) from the
  // per-operation interfaces and method signatures below.
  if (spec.namedTypes) {
    for (const [name, fields] of Object.entries(spec.namedTypes)) {
      lines.push(...renderInterface(name, fields));
      lines.push('');
    }
  }

  for (const service of spec.services) {
    for (const method of service.methods) {
      lines.push(...renderMethodTypeDeclarations(method));
      lines.push(...renderDeclaredErrors(method, spec));
    }
  }

  if (lines.some((line) => line.includes('isClientStatusError(error'))) {
    lines.splice(2, 0, `import { type ClientStatusError, isClientStatusError } from '@putnami/client';`, '');
  }
  return lines.join('\n');
}

function renderEnumDeclarations(enums: SpecIR['enums']): string[] {
  const lines: string[] = [];
  for (const [name, values] of Object.entries(enums ?? {})) {
    lines.push(`export type ${name} = ${values.map((value) => `'${sanitizeStringLiteral(value)}'`).join(' | ')};`);
    lines.push('');
  }
  return lines;
}

// biome-ignore lint/complexity/noExcessiveCognitiveComplexity: compatibility unions retain all optional field variants
function renderUnionDeclarations(unions: SpecIR['unions']): string[] {
  const lines: string[] = [];
  for (const [name, union] of Object.entries(unions ?? {})) {
    lines.push(`export type ${name} =`);
    for (const [index, variant] of union.variants.entries()) {
      lines.push(`  | {`);
      lines.push(`      ${union.discriminator}: '${sanitizeStringLiteral(variant.tag)}';`);
      for (const field of variant.fields ?? []) {
        const opt = field.optional ? '?' : '';
        const type = field.array ? `${field.tsType}[]` : field.tsType;
        lines.push(`      ${field.name}${opt}: ${type};`);
      }
      lines.push(`    }${index === union.variants.length - 1 ? ';' : ''}`);
    }
    lines.push('');
  }
  return lines;
}

function renderMethodTypeDeclarations(method: MethodIR): string[] {
  const lines: string[] = [];
  const base = operationTypeBase(method.operationId);
  if (method.params?.length) lines.push(...renderInterface(`${base}Params`, method.params), '');
  if (method.query?.length) lines.push(...renderInterface(`${base}Query`, method.query), '');
  if (method.body?.length) lines.push(...renderInterface(`${base}Body`, method.body), '');
  if (method.response?.length) lines.push(...renderInterface(`${base}Response`, method.response), '');
  return lines;
}

/**
 * The error union an operation's declared error responses form, keyed by
 * status, and the guard that narrows a caught error to it. A body is in the
 * union only when it requires a member: the guard checks those members, and
 * a body that requires none could not be told from the framework's refusals.
 */
function renderDeclaredErrors(method: MethodIR, spec: SpecIR): string[] {
  const declared = (method.errorResponses ?? [])
    .map((error) => ({
      error,
      fields: error.fields ?? (error.typeName ? spec.namedTypes?.[error.typeName] : undefined),
    }))
    .map(({ error, fields }) => ({ error, required: (fields ?? []).filter((field) => !field.optional) }))
    .filter(({ required }) => required.length > 0);
  if (declared.length === 0) return [];
  const base = operationTypeBase(method.operationId);
  const lines = [`export type ${base}Errors =`];
  for (const [index, { error }] of declared.entries()) {
    const fields = (error.fields ?? []).map((field) => {
      const type = field.array ? `${field.tsType}[]` : field.tsType;
      return `${propertyKey(field.name)}${field.optional ? '?' : ''}: ${type}`;
    });
    const body = error.typeName ?? `{ ${fields.join('; ')} }`;
    lines.push(`  | { status: ${error.status}; body: ${body} }${index === declared.length - 1 ? ';' : ''}`);
  }
  const bodies = declared
    .map(({ error, required }) => {
      const members = required.map((field) => {
        const kind = error.untyped?.includes(field.name) ? 'present' : memberKind(field, spec);
        return `${JSON.stringify(field.name)}: '${kind}'`;
      });
      return `${error.status}: { ${members.join(', ')} }`;
    })
    .join(', ');
  const identity = `{ method: '${sanitizeStringLiteral(`${method.httpMethod} ${method.path}`)}', bodies: { ${bodies} } }`;
  lines.push(
    '',
    `export function is${base}Error(error: unknown): error is ClientStatusError<${base}Errors> {`,
    `  return isClientStatusError(error, ${identity});`,
    '}',
    '',
  );
  return lines;
}

/** A member name as an object type key: as is when it is an identifier, quoted otherwise. */
function propertyKey(name: string): string {
  return /^[A-Za-z_$][A-Za-z0-9_$]*$/.test(name) ? name : JSON.stringify(name);
}

/** The kind the guard checks a required member against, from its generated type. */
function memberKind(field: FieldIR, spec: SpecIR): string {
  if (field.array) return 'array';
  if (field.tsType === 'string' || field.tsType === 'number' || field.tsType === 'boolean') return field.tsType;
  if (spec.enums?.[field.tsType]) return 'string';
  if (field.tsType === 'Record<string, unknown>' || spec.namedTypes?.[field.tsType]) return 'object';
  return 'present';
}

function renderInterface(name: string, fields: FieldIR[]): string[] {
  const lines: string[] = [];
  lines.push(`export interface ${name} {`);
  for (const field of fields) {
    const opt = field.optional ? '?' : '';
    const type = field.array ? `${field.tsType}[]` : field.tsType;
    lines.push(`  ${field.name}${opt}: ${type};`);
  }
  lines.push('}');
  return lines;
}

// ---------------------------------------------------------------------------
// Client file
// ---------------------------------------------------------------------------

// biome-ignore lint/complexity/noExcessiveCognitiveComplexity: one deterministic renderer owns the complete client file
function generateClientFile(service: ServiceIR, spec: SpecIR): string {
  const hasStreaming = service.methods.some((m) => m.streaming);
  const lines: string[] = [
    '// Auto-generated by @putnami/client — do not edit',
    '',
    `import { BaseClient, type ClientConfig } from '@putnami/client';`,
  ];

  if (hasStreaming) {
    lines.push(`import type { StreamObserver } from '@putnami/client';`);
  }

  // Collect type imports
  const typeImports = collectTypeImports(service);
  if (typeImports.length > 0) {
    lines.push(`import type { ${typeImports.join(', ')} } from './types';`);
  }

  lines.push('');

  // Emit specHash and protoMeta as static properties
  if (spec.specHash) {
    lines.push(`/** Spec hash at generation time — used for drift detection */`);
    lines.push(`const SPEC_HASH = '${sanitizeStringLiteral(spec.specHash)}';`);
    lines.push('');
  }

  if (spec.protoMeta) {
    lines.push(`/** Proto field metadata — embedded for zero-config binary encoding */`);
    lines.push(`const PROTO_META = ${JSON.stringify(spec.protoMeta)} as const;`);
    lines.push('');
  }

  lines.push(`export class ${service.className} extends BaseClient {`);
  lines.push(`  readonly serviceName = '${sanitizeStringLiteral(toKebabCase(service.name.replace(/Service$/, '')))}';`);

  if (spec.specHash) {
    lines.push(`  static readonly specHash = SPEC_HASH;`);
  }

  if (spec.packageName) {
    lines.push(`  static readonly packageName = '${sanitizeStringLiteral(spec.packageName)}';`);
  }

  lines.push('');
  lines.push(`  constructor(config: ClientConfig) {`);

  if (spec.protoMeta) {
    // Auto-inject proto metadata and encoding — zero config for the user
    lines.push(`    super({`);
    lines.push(`      ...config,`);
    lines.push(`      encoding: config.encoding ?? 'proto',`);
    lines.push(
      `      protoMeta: config.protoMeta ?? { messageMeta: PROTO_META.messageMeta, enumTypes: [...PROTO_META.enumTypes] },`,
    );
    lines.push(`    });`);
  } else {
    lines.push(`    super(config);`);
  }
  lines.push(`  }`);

  for (const method of service.methods) {
    lines.push('');
    if (method.streaming) {
      lines.push(...generateStreamingMethod(method, spec));
    } else {
      lines.push(...generateMethod(method, spec));
    }
  }

  lines.push('}');
  lines.push('');

  return lines.join('\n');
}

// biome-ignore lint/complexity/noExcessiveCognitiveComplexity: method rendering keeps wire-shape branches explicit
function generateMethod(method: MethodIR, spec: SpecIR): string[] {
  const lines: string[] = [];
  const args = buildMethodArgs(method);
  const returnType = buildReturnType(method);

  lines.push(`  async ${method.name}(${args}): Promise<${returnType}> {`);

  if (spec.transport === 'connect') {
    // Connect transport: send body directly
    const bodyExpr = method.body ? 'body' : undefined;
    lines.push(`    return this.request('POST', '${sanitizeStringLiteral(method.path)}', {`);
    if (bodyExpr) {
      lines.push(`      body: ${bodyExpr},`);
    }
    lines.push(`    });`);
  } else {
    // HTTP transport: separate params, query, body
    const requestParts: string[] = [];
    if (method.params && method.params.length > 0) {
      requestParts.push(`      params: ${buildParamsExpression(method.params)},`);
    }
    if (method.query && method.query.length > 0) {
      requestParts.push(`      query: ${buildQueryExpression(method.query)},`);
    }
    if (hasRequestBody(method)) {
      requestParts.push(`      body,`);
    }

    if (requestParts.length > 0) {
      lines.push(
        `    return this.request('${sanitizeStringLiteral(method.httpMethod)}', '${sanitizeStringLiteral(method.path)}', {`,
      );
      lines.push(...requestParts);
      lines.push(`    });`);
    } else {
      lines.push(
        `    return this.request('${sanitizeStringLiteral(method.httpMethod)}', '${sanitizeStringLiteral(method.path)}');`,
      );
    }
  }

  lines.push(`  }`);
  return lines;
}

function generateStreamingMethod(method: MethodIR, _spec: SpecIR): string[] {
  const lines: string[] = [];
  const args = buildMethodArgs(method);
  const responseType = buildReturnType(method);

  if (method.streaming === 'server') {
    // Server-streaming: returns an observer the caller subscribes to
    lines.push(`  ${method.name}(${args}): StreamObserver<${responseType}> {`);
    lines.push(`    return this.stream('${sanitizeStringLiteral(method.path)}', {`);
    if (method.body) {
      lines.push(`      body,`);
    }
    lines.push(`    });`);
  } else if (method.streaming === 'client' || method.streaming === 'bidirectional') {
    // Client or bidi streaming: returns a duplex stream
    const inputType = method.body ? `${operationTypeBase(method.operationId)}Body` : 'unknown';
    lines.push(
      `  ${method.name}(${args}): StreamObserver<${responseType}> & { send(data: ${inputType}): void; end(): void } {`,
    );
    lines.push(`    return this.streamDuplex('${sanitizeStringLiteral(method.path)}', {`);
    if (method.body) {
      lines.push(`      body,`);
    }
    lines.push(`    });`);
  }

  lines.push(`  }`);
  return lines;
}

function buildMethodArgs(method: MethodIR): string {
  const args: string[] = [];

  if (method.params && method.params.length > 0) {
    const typeName = `${operationTypeBase(method.operationId)}Params`;
    args.push(`params: ${typeName}`);
  }

  const bodyTypeName = methodBodyType(method);
  if (bodyTypeName) {
    args.push(`body: ${bodyTypeName}`);
  }

  if (method.query && method.query.length > 0) {
    const typeName = `${operationTypeBase(method.operationId)}Query`;
    const allOptional = method.query.every((f) => f.optional);
    args.push(`query${allOptional ? '?' : ''}: ${typeName}`);
  }

  return args.join(', ');
}

function buildReturnType(method: MethodIR): string {
  if (method.responseType) {
    return method.responseType;
  }
  if (method.response && method.response.length > 0) {
    return `${operationTypeBase(method.operationId)}Response`;
  }
  return 'void';
}

/**
 * The TS type of the request body, or undefined when the method has none.
 * A named `bodyType` ($ref) takes precedence over the per-operation `…Body`
 * interface synthesized from inline fields.
 */
function methodBodyType(method: MethodIR): string | undefined {
  if (method.bodyType) return method.bodyType;
  if (method.body && method.body.length > 0) return `${operationTypeBase(method.operationId)}Body`;
  return undefined;
}

/** Whether the method sends a request body (inline fields or a named type). */
function hasRequestBody(method: MethodIR): boolean {
  return methodBodyType(method) !== undefined;
}

function buildParamsExpression(params: FieldIR[]): string {
  // Convert typed params object to Record<string, string> for path substitution
  if (params.length === 1) {
    return `{ ${params[0].name}: String(params.${params[0].name}) }`;
  }
  const entries = params.map((p) => `${p.name}: String(params.${p.name})`).join(', ');
  return `{ ${entries} }`;
}

function buildQueryExpression(query: FieldIR[]): string {
  if (query.length === 1) {
    const q = query[0];
    return `{ ${q.name}: query${q.optional ? '?' : ''}.${q.name} != null ? String(query${q.optional ? '?' : ''}.${q.name}) : '' }`;
  }
  // For multiple query params, build inline object
  const entries = query.map((q) => {
    const access = `query${q.optional ? '?.' : '.'}${q.name}`;
    return `${q.name}: ${access} != null ? String(${access}) : ''`;
  });
  return `{ ${entries.join(', ')} }`;
}

// biome-ignore lint/complexity/noExcessiveCognitiveComplexity: import collection covers each generated type category
function collectTypeImports(service: ServiceIR): string[] {
  // A Set dedupes shared named types referenced by more than one method (a $ref
  // body/response type appears once in the import even when reused).
  const imports = new Set<string>();
  for (const method of service.methods) {
    const base = operationTypeBase(method.operationId);
    if (method.params && method.params.length > 0) imports.add(`${base}Params`);
    if (method.query && method.query.length > 0) imports.add(`${base}Query`);
    if (method.bodyType) imports.add(method.bodyType);
    else if (method.body && method.body.length > 0) imports.add(`${base}Body`);
    if (method.responseType) imports.add(method.responseType);
    else if (method.response && method.response.length > 0) imports.add(`${base}Response`);
  }
  return [...imports];
}

// ---------------------------------------------------------------------------
// Index file
// ---------------------------------------------------------------------------

function generateIndexFile(spec: SpecIR): string {
  const lines: string[] = ['// Auto-generated by @putnami/client — do not edit', '', `export * from './types';`];

  for (const service of spec.services) {
    lines.push(`export { ${service.className} } from './${toKebabCase(service.className)}';`);
  }

  lines.push('');
  return lines.join('\n');
}

// ---------------------------------------------------------------------------
// String utilities
// ---------------------------------------------------------------------------

/**
 * Escape a value for safe embedding in a single-quoted TypeScript string literal.
 * Prevents code injection from spec-derived values (service names, paths, etc.).
 */
function sanitizeStringLiteral(value: string): string {
  return value
    .replace(/\\/g, '\\\\')
    .replace(/'/g, "\\'")
    .replace(/[\r\n]/g, '');
}
