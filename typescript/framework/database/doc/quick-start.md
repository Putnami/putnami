# Quick Start Patterns

[Build a Postgres API in TypeScript, steps 2 to 5](./build-a-postgres-api.md) is the quick start: it adds the package and a
connection, keeps a table, its migration, its repository and its service together
in a domain folder, enables the SQL plugin, and writes the routes that call the
service. This page gathers the patterns and fixes that
follow it.

## Next Steps

- Learn about [Table Definitions](./entities.md) for advanced configuration
- Explore the [Repository Pattern](./repository.md) for all available methods
- Understand [Migrations](./migrations.md) for managing schema changes
- Configure [Database Connections](./connections.md) for multiple datasources
- Monitor queries with [Observability](./observability.md) for telemetry metrics and structured logging
- Use [Session Store](./session-store.md) for database-backed sessions

## Common Patterns

### Auto-generating Primary Keys

```typescript
import { Column, Email, Key, Table, Uuid } from "@putnami/database";

const UsersTable = Table("users", {
  id: Key(Uuid, { autoGenerate: true }), // relaxes strict validation; save() still needs an id
  // ...
});
```

### Custom Column Names

```typescript
const UsersTable = Table("users", {
  id:       Key(Uuid),
  fullName: Column(String, { columnName: "full_name" }), // Maps to "full_name" column
});
```

### Using Named Datasources

```typescript
const UsersTable = Table("users", {
  id:    Key(Uuid),
  email: Column(Email),
}, {
  db: "auth", // Uses database.auth config
});
```

## Troubleshooting

### Connection Issues

- Verify your database is running: `pg_isready -h localhost -p 5432`
- Check credentials in your config file
- Ensure the database exists: `createdb myapp`

### Migration Issues

- Check migration names are unique and follow timestamp format
- Verify SQL syntax in migrations
- Check `migration.migrations` table for execution history

### Type Issues

- Ensure you are using `InferTable<typeof MyTable>` to derive entity types
- Verify that schema primitives (`String`, `Uuid`, `Email`, etc.) are imported from `@putnami/database`
- No `reflect-metadata`, `experimentalDecorators`, or `emitDecoratorMetadata` configuration is needed
