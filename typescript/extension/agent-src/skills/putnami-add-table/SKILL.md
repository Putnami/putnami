---
name: putnami-add-table
description: Add a Postgres table to a Putnami TypeScript app, with its repository, its migration and the SQL plugin that applies it
---

# Add a table with its repository and migration

The code is in `<project-dir>/node_modules/@putnami/web/doc/build-a-web-app.md`, the
sections named below; read them, then:

1. `putnami deps add @putnami/database --projects <project>`.
2. In `src/<table>/<table>.table.ts`, declare the table with `Table()`, its
   type with `InferTable`, and its inline SQL migration. The migration owns the
   table: a later change is a new definition with a later name, never an edit.
   To start a database over, drop its tables and the `migration` schema.
   Migrations apply by the timestamp that starts their name, whatever their
   namespace: a table that references another gets a later timestamp, and
   an applied migration keeps its name.
3. In `src/main.ts`, add `sql({ autoApply: true })`, the migrations and
   `provideRepository(<Table>)` before the plugin that serves the routes,
   `react()` or `api()`, which stays last. A route injects the repository with
   `repositoryToken(<Table>)`; logic two routes share goes in a service
   beside it, `<table>.service.ts`.
4. `putnami build --projects <project>` writes `infra/requirements.json`:
   commit it. `putnami serve` and `putnami test` then give the app a database.

## Reference

- `<project-dir>/node_modules/@putnami/web/doc/build-a-web-app.md#compose-the-application`
- `<project-dir>/node_modules/@putnami/web/doc/build-a-web-app.md#declare-the-table-and-its-migration`
- `<project-dir>/node_modules/@putnami/database/AI.md`: column types, repository methods
- `<project-dir>/node_modules/@putnami/database/doc/build-a-postgres-api.md`, for an API
