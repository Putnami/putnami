---
name: putnami-add-page
description: Add a server-rendered page to a Putnami web app, with the loader that reads its data and a route parameter
---

# Add a page with its loader

A folder under `src/app/` is a route: `src/app/items/page.tsx` answers
`/items`, and `src/app/items/[id]/page.tsx` answers `/items/<id>`. A folder
in parentheses, such as `(admin)`, groups pages without adding a segment.

## The loader

`loader.ts` beside the page runs on the server for every request, and what it
returns is the page's data. `.params()` validates the route parameters, so
a malformed id answers 400 before the handler runs:

```ts
// src/app/items/[id]/loader.ts
import { loader } from '@putnami/web';
import { NotFoundException, Uuid } from '@putnami/application';
import { ItemRepository } from '../../../db/items';

export default loader()
  .params({ id: Uuid })
  .handle(async (ctx) => {
    const item = await new ItemRepository().get({ id: ctx.params.id });
    if (!item) throw new NotFoundException(`item ${ctx.params.id}`);
    return { item };
  });
```

A loader with no parameter is `loader(async (ctx) => ...)`. A thrown
`NotFoundException` renders `not-found.tsx` with a 404; another
`HttpException` renders the nearest `error.tsx` with its status.

## The page

```tsx
// src/app/items/[id]/page.tsx
import { page, useLoaderData } from '@putnami/web';
import type { Item } from '../../../db/items';

export default page().render(function ItemPage() {
  const { item } = useLoaderData<{ item: Item }>();
  return (
    <main>
      <h1>{item.name}</h1>
      <a href='/items'>All items</a>
    </main>
  );
});
```

Besides the framework's client API, a page imports types and pure helpers
only; data reaches a page through its loader, and shared pure helpers live
apart from server modules (`src/lib/`): a page that imports a module reaching
the database fails the client build.

`src/app/layout.tsx` wraps every page; a `layout.tsx` in a folder wraps the
pages under it. `putnami serve <project>` reloads on each save.

## Check it

1. `putnami build --projects <project>` type-checks: Bun runs code with a
   type error, so build after each edit.
2. A test fetches the page: `await testApp.fetch('/items/<id>')` answers 200
   with the rendered HTML (see the `putnami-test-with-database` skill).

## Reference

- `node_modules/@putnami/web/doc/build-a-web-app.md`, sections "Load the rows",
  "Render the table and the form" and "Answer an unknown path": the same
  step inside a whole app
- `node_modules/@putnami/web/doc/file-based-routing.md`
- `node_modules/@putnami/web/doc/data-loading.md`
- `node_modules/@putnami/web/AI.md`
