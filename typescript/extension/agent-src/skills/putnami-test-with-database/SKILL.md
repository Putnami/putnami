---
name: putnami-test-with-database
description: Write a test of a Putnami TypeScript app that runs it against an isolated, migrated Postgres database
---

# Write a test with a database

The code is in `<project-dir>/node_modules/@putnami/web/doc/build-a-web-app.md`, the
section named below; read it, then:

1. In `beforeAll`, call `provision()` of `@putnami/database`, then
   `createTestApp({ app })` of `@putnami/application/testing`, so the app
   connects to the test database. In `afterAll`, `stop()` the app, then
   `cleanup()` the database.
2. Fetch pages with `testApp.fetch(path)`, and post a form as a browser does,
   CSRF included, with `testApp.submitForm(path, fields)`: a bare `fetch` POST
   gets the action's JSON, not the page.
3. Run `putnami test --projects <project>`: it starts a throwaway Postgres
   and type-checks, which `bun test` does not. It needs
   `infra/requirements.json`, which `putnami build` writes; a library writes
   it when its entry point exports a Module built at module level, or, when it
   exports none, one a function whose name ends in `Module` returns when
   called with no argument, whose plugins contribute migrations. To use a server you
   already run, set `PUTNAMI_TEST_PG_URL` to its URL: `putnami test` never
   reads `DATABASE_URL`. Each suite runs on its own migrated database or
   schema: a cached result stays valid after a change to the rows or tables
   of the app's database.

## Reference

- `<project-dir>/node_modules/@putnami/web/doc/build-a-web-app.md#test`
- `<project-dir>/node_modules/@putnami/database/doc/test-database.md`
- `<project-dir>/node_modules/@putnami/application/doc/testing.md`
