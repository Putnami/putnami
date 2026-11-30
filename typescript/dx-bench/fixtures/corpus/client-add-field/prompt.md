The project in `app/` is an items provider and a consumer of its own API: `GET /items/[id]` answers `{ "id", "name" }`, and `GET /items/[id]/label` calls it through the typed client generated in `app/clients/items` from the provider's contract, and answers `{ "label": "<name>" }`.

The store already knows each item's category. Change both sides:

- `GET /items/[id]` also answers the item's `category`, a string.
- `GET /items/[id]/label` answers `{ "label": "<name> (<category>)" }`, for example `Lamp (lighting)`, reading the category from the provider through the generated client, not from the store.

Keep calling the provider through the generated client, keep the existing endpoints and tests working, and make the project build.
