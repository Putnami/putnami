/**
 * Canonical state-store identity for a migration. Mirrors the Go
 * `protocolmigration.CanonicalID` function — both runners write the
 * same `${datasource}:${name}` shape so they can share a database.
 */
export const DEFAULT_DATASOURCE = 'default';

export function canonicalMigrationId(datasource: string | undefined, name: string): string {
  const ds = datasource && datasource !== '' ? datasource : DEFAULT_DATASOURCE;
  return `${ds}:${name}`;
}

/**
 * The basename of a migration name: what follows its last `/`, the
 * `<namespace>/` prefix removed. A name without a namespace is its own
 * basename. Mirrors Go's `database.migrationBasename`.
 */
export function migrationBasename(name: string): string {
  return name.slice(name.lastIndexOf('/') + 1);
}

/**
 * The apply order of two migrations of one datasource: by basename, then by
 * whole name, both in code-unit order. Across namespaces, the timestamp a
 * basename starts with orders the migrations, so a migration that references
 * another module's table applies after it, whatever the namespaces are named.
 * Code-unit order, never `localeCompare`, so the order matches the Go runner
 * (`database.lessMigrationOrder`) on every locale and machine.
 */
export function compareMigrationOrder(a: string, b: string): number {
  return codeUnitCompare(migrationBasename(a), migrationBasename(b)) || codeUnitCompare(a, b);
}

function codeUnitCompare(a: string, b: string): number {
  return a < b ? -1 : a > b ? 1 : 0;
}
