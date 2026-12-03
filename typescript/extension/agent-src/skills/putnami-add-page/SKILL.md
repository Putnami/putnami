---
name: putnami-add-page
description: Add a server-rendered page to a Putnami web app, with the loader that reads its data and a route parameter
---

# Add a page with its loader

The code is in `<project-dir>/node_modules/@putnami/web/doc/build-a-web-app.md`, the
sections named below; read them, then:

1. Create the route folder under `src/app/`: `items/` answers `/items`,
   `items/[id]/` answers `/items/<id>`, and `(group)/` adds no segment.
2. Write `loader.ts` beside the page: `loader().params({ id: Uuid })` for a route
   parameter, and throw `NotFoundException` when the row does not exist.
3. Write `page.tsx`: `page().render(Component)`, the data from `useLoaderData()`,
   `<Link to>` for links between pages. A `layout.tsx` in the folder wraps the
   pages under it.
4. Besides `@putnami/web`'s client API, a page imports types and pure helpers
   only, shared ones from `src/lib/`: its data comes from the loader, and a
   server import fails the client build.
5. Type-check with `putnami build --projects <project>`, then test the page
   with `testApp.fetch(path)`.

## Reference

- `<project-dir>/node_modules/@putnami/web/doc/build-a-web-app.md#load-the-rows`
- `<project-dir>/node_modules/@putnami/web/doc/build-a-web-app.md#render-the-table-and-the-form`
- `<project-dir>/node_modules/@putnami/web/doc/build-a-web-app.md#show-one-row`
- `<project-dir>/node_modules/@putnami/web/doc/build-a-web-app.md#answer-an-unknown-path`
- `<project-dir>/node_modules/@putnami/web/doc/file-based-routing.md`, `doc/data-loading.md`
