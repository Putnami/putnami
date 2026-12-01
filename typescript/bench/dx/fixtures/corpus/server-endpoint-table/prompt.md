Add a notes API to the project in `app/`, stored in PostgreSQL. `@putnami/database` and `@putnami/migration` are already dependencies of the project.

- A migration creates a new `notes` table in the application's `default` datasource, the one `database('default')` resolves; the application applies its migrations when it starts.
- `POST /notes` takes a JSON body `{ "title": string, "body"?: string }`. A missing or empty title, or a title longer than 120 characters, gets status 400 and stores nothing. Otherwise it stores the note and answers 201 with `{ "note": { "id": ..., "title": ..., "body": ... } }`, where `body` is `null` when the request gave none.
- `GET /notes` answers 200 with `{ "notes": [...] }`: every stored note in that shape, oldest first.

The project's tests are checked against a real PostgreSQL database, provisioned for the database the project declares. Keep the existing endpoints and tests working, and add tests for the new endpoints.
