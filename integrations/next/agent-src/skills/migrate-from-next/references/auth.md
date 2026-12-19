# next-auth to Putnami cookie sessions

next-auth with a JWT session keeps the user in an encrypted cookie. Putnami's
cookie sessions do the same: `useSession`, `setSession`, `deleteSession` of
`@putnami/application`, configured under `session` in `conf/.env.yaml`.

## What to write

When the app calls `NextAuth(...)`:

- `src/lib/auth/index.ts`: `auth()` with next-auth's async signature and
  `{ user }` shape, so its call sites do not change; `signInUser(user)`;
  `signOut()`; and `verifyCredentials()`, to fill with the body of each
  credentials provider's `authorize()`.
- `src/lib/auth/client.tsx`: `SessionProvider` fed by the root layout's
  loader, `useSession()` returning `{ data, status, update }`, and
  `signOut({ redirectTo })`, which posts to the sign-out endpoint.
- The session and sign-out endpoints under `src/api/auth/`.
- Every importer of the module that called `NextAuth(...)`, and of
  `next-auth` types, imports `@/lib/auth`; `next-auth/react` →
  `@/lib/auth/client`.

## What you port

1. **Credentials providers**: `authorize()` → `verifyCredentials()`. Keep
   the dummy comparison when the user does not exist, so timing does not
   tell which emails exist.
2. **Sign-in flows**: `signIn("credentials", formData)` in an action → `const
   user = await verifyCredentials(...); if (user) signInUser(user);` in the
   endpoint the action became. A provider that creates a user (guest,
   anonymous) → a function that creates it and calls `signInUser`, used by
   the route that started it. `signIn(..., { redirectTo })` → return a
   status and navigate in the client, or `redirect()` from a route.
3. **The JWT callbacks**: the fields `jwt()` and `session()` put on the token
   (an id, a role, a user type) go on the session user.
4. **OAuth providers**: the `oAuth2()` plugin of `@putnami/application`;
   keep `signInUser` for the session.
5. **The session in the root layout**: `layout.loader.ts` returns the user
   from `auth()`; the layout renders `<SessionProvider user={user}>`. The
   session is there at the first render, where next-auth's provider started
   with `status: "loading"`.
6. **`getToken()`** in a middleware → `await auth()`.
7. **The secret**: the app keeps its `AUTH_SECRET`, which `conf/.env.yaml`
   reads, and any secret of 32 characters or more is accepted as is:

   ```yaml
   session:
     cookieSecret: ${AUTH_SECRET}
   ```

   `putnami serve` reads the variable from the shell, a compiled executable
   from the host. A cached `putnami test` holds no undeclared variable: give
   the tests their own secret in `conf/.env.test.yaml`.
8. Delete the `[...nextauth]` route, the auth module and `auth.config.ts`
   once nothing imports them.

## Traps

- Cookie names change: tests must not depend on them, and existing
  sessions end at the switch.
- The middleware must not cover the routes that create a session (sign-in,
  guest sign-in), or every request redirects to itself.
