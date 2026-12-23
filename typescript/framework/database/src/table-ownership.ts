import type { GenerateResult, Module, Plugin } from '@putnami/application';
import { isMigrationContributor } from '@putnami/migration';
import { entityHelper } from './metadata';
import { repositoryTableOf } from './repository/repository-di';
import type { TableDefinition } from './table';

/**
 * The plugin {@link ownTables} returns: the tables of the module that uses it.
 */
export class TableOwnership implements Plugin {
  readonly name = 'table-ownership';

  constructor(readonly tables: readonly TableDefinition[]) {}

  /**
   * Fails the build when a module other than the owner, or a module nested in
   * it, registers a repository of an owned table or contributes a migration
   * whose SQL names one.
   */
  generate(owner: Module): GenerateResult {
    assertTablesOwned(owner, this);
    return {};
  }

  /** Fails the start on the same crossings as {@link generate}. */
  warmup(owner: Module): void {
    assertTablesOwned(owner, this);
  }
}

/**
 * Declares the tables a module owns: no other module of the application may
 * register a repository of one, or contribute a migration whose SQL names
 * one, so a domain's tables stay behind the services it exposes. The build
 * and the start fail on a crossing, naming the module, the table and its
 * owner. A query another module sends through its own connection, such as
 * `this.conn()`, is not read.
 *
 * @example
 * ```typescript
 * module('profiles')
 *   .use(ownTables(FollowsTable))
 *   .use(profilesMigrations)
 *   .register(provideRepository(FollowsTable, { visibility: 'private' }));
 * ```
 */
export function ownTables(...tables: TableDefinition[]): TableOwnership {
  return new TableOwnership(tables);
}

/** `<datasource>.<table>`, the identity a repository token carries. */
function tableKey(table: TableDefinition): string {
  const helper = entityHelper(table);
  return `${helper.db ?? 'default'}.${helper.tableName}`;
}

/**
 * The error of a crossing. Its message names the modules to change, and its
 * stack holds no frame: every one is the framework's own, and the build
 * prints the first after the message.
 */
function ownershipError(message: string): Error {
  const error = new Error(message);
  error.stack = `${error.name}: ${message}`;
  return error;
}

function assertTablesOwned(owner: Module, ownership: TableOwnership): void {
  const root = owner.getRoot();
  const modules = [root, ...root.collectModules()];
  const own = new Set<Module>([owner, ...owner.collectModules()]);
  const owned = new Map(ownership.tables.map((table) => [tableKey(table), table]));
  // A migration names a table of its own datasource.
  const names = new Map(
    ownership.tables.map((table) => [
      `${entityHelper(table).db ?? 'default'}.${entityHelper(table).tableName.toLowerCase()}`,
      table,
    ]),
  );

  for (const { plugin, owner: other } of root.collectPlugins()) {
    if (plugin === ownership || !(plugin instanceof TableOwnership) || own.has(other)) continue;
    for (const table of plugin.tables) {
      if (owned.has(tableKey(table))) {
        throw ownershipError(
          `Modules '${owner.name}' and '${other.name}' both own table "${entityHelper(table).tableName}": ` +
            'keep it in one ownTables() and let the other module use its services',
        );
      }
    }
  }

  for (const module of modules) {
    if (own.has(module)) continue;
    for (const { provider } of directRegistrations(module)) {
      const table = repositoryTableOf(provider.token);
      if (table && owned.has(tableKey(table))) {
        throw ownershipError(
          `Module '${module.name}' registers a repository of table "${entityHelper(table).tableName}", ` +
            `which module '${owner.name}' owns: use a public service of '${owner.name}' instead`,
        );
      }
    }
  }

  for (const { plugin, owner: other } of root.collectPlugins()) {
    if (own.has(other) || !isMigrationContributor(plugin)) continue;
    for (const source of plugin.migrationSources()) {
      const { definitions = [], datasource = 'default' } = source as {
        definitions?: readonly { name: string; sql: string }[];
        datasource?: string;
      };
      for (const definition of definitions) {
        for (const name of tablesNamed(definition.sql)) {
          const table = names.get(`${datasource}.${name}`);
          if (table) {
            throw ownershipError(
              `Migration "${definition.name}" of module '${other.name}' names table "${entityHelper(table).tableName}", ` +
                `which module '${owner.name}' owns: move the migration to '${owner.name}'`,
            );
          }
        }
      }
    }
  }
}

/**
 * The registrations a module declares itself: a composed module returns those
 * of the modules it holds too, which are read on those modules.
 */
function directRegistrations(module: Module): ReturnType<Module['getRegistrations']> {
  const nested = new Set(module.collectModules().flatMap((child) => [...child.getRegistrations()]));
  return module.getRegistrations().filter((registration) => !nested.has(registration));
}

const IDENTIFIER = String.raw`(?:"(?:[^"]|"")+"|[A-Za-z_][\w$]*)`;
const TABLE_REFERENCE = new RegExp(
  String.raw`\b(?:TABLE(?:\s+IF(?:\s+NOT)?\s+EXISTS)?|REFERENCES|INTO|UPDATE|FROM|JOIN|ON|TRUNCATE)\s+(?:ONLY\s+)?` +
    `(${IDENTIFIER}(?:\\s*\\.\\s*${IDENTIFIER})*)`,
  'gi',
);

/**
 * The table names a SQL text names after a keyword that takes a table, the
 * last part of a qualified name, unquoted names in lower case. Comments and
 * string literals are not read.
 */
export function tablesNamed(sql: string): Set<string> {
  const code = sql
    .replace(/--[^\n]*/g, ' ')
    .replace(/\/\*[\s\S]*?\*\//g, ' ')
    .replace(/\$([A-Za-z_]\w*)?\$[\s\S]*?\$\1\$/g, ' ')
    .replace(/'(?:[^']|'')*'/g, ' ');
  const names = new Set<string>();
  for (const match of code.matchAll(TABLE_REFERENCE)) {
    const parts = (match[1] as string).split(/\s*\.\s*/);
    const last = parts[parts.length - 1] as string;
    names.add(last.startsWith('"') ? last.slice(1, -1).replace(/""/g, '"').toLowerCase() : last.toLowerCase());
  }
  return names;
}
