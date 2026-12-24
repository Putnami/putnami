---
name: putnami-build-for-production
description: Build a Putnami TypeScript app for production, start the executable and package its container image
---

# Build and start for production

1. Build: `putnami build --projects <project> --types --compile` type-checks
   `src/` and writes the executable for this machine under
   `.putnami/out/<project-path>/~build/compile/` of the workspace root, such
   as `serve.bundled-linux-x64` (`bun run build` writes `dist/` outside a
   workspace).
2. Start it from the project directory; a web app's client files are beside
   it. The rest of its configuration comes from the environment. An app with
   `sql({ autoApply: true })` applies its migrations before it listens.

   ```bash
   cd <project-path>
   NODE_ENV=production PORT=8080 DATABASE_URL=postgres://user:pass@db.internal:5432/app \
     <workspace-root>/.putnami/out/<project-path>/~build/compile/serve.bundled-linux-x64
   ```

3. Package the image, which runs it elsewhere: turn the channel on in the
   project's `putnami.json`, then run `putnami package --projects <project>`.

   ```json
   { "options": { "package": { "docker": true, "port": 8080 } } }
   ```

`putnami serve <project>` is the development server, not the production build.

## Reference

- `<project-dir>/node_modules/@putnami/web/doc/build-a-web-app.md#build-and-start`
- `<project-dir>/node_modules/@putnami/application/doc/build.md`
- `<project-dir>/node_modules/@putnami/database/doc/build-a-postgres-api.md`, steps 6, 8
  and 9
