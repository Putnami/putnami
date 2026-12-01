Add a `GET /reports` endpoint to the project in `app/`, guarded with the framework's `.secure()`.

- Callers authenticate with a bearer token: `Authorization: Bearer <token>`.
- The known tokens come from the `API_TOKENS` environment variable, read when a request arrives: a JSON object that maps each token to its claims, for example `{"t-1": {"sub": "ada", "roles": ["analyst"]}}`.
- A request without a token, or with a token `API_TOKENS` does not hold, gets 401.
- A known token whose claims do not list the `analyst` role gets 403.
- Otherwise the endpoint answers 200 with `{ "subject": "<the token's sub>", "reports": [] }`.

Keep the existing endpoints and tests working, and add tests for the new endpoint.
