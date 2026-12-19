# Middleware to an http() middleware

`middleware.ts`, or `proxy.ts` since Next.js 16, runs before the routes its
`matcher` selects. An `HttpMiddleware` registered with `http().use(...)` runs
before every route: the matcher becomes a test on the path.

## Steps

1. Write the middleware in `src/lib/` and register it in `main.ts`:
   `application().use(http().use(middleware))`.
2. The matcher becomes a function of the path name that allows what the
   matcher matched. Leave the framework's own paths out: the client
   bundles, `/_storage/*` and the `.data` requests of client navigation.
3. Port the body:
   - `request.nextUrl.pathname` → `new URL(ctx.req.url).pathname`;
   - `NextResponse.next()` → `return next()`;
   - `NextResponse.redirect(new URL(p, request.url))` → `return redirect(p)`;
   - `new Response(body, init)` → `new HttpResponse(body, init)`: a
     middleware returns an `HttpResponse`, unlike an endpoint;
   - `getToken()` or `auth()` → `await auth()`;
   - `request.cookies.get(name)` → parse `ctx.req.headers.get("cookie")`;
   - `NextResponse.rewrite(url)` → no counterpart: call the target or
     redirect.
4. Keep the order: the early exits (health checks, auth routes) first, then
   the path test, then the session checks.
5. Delete `middleware.ts` or `proxy.ts`.

## Traps

- `next()` returns the response: a middleware can change its headers on
  the way out.
- A client navigation revalidates the loaders through `.data` requests that
  the middleware lets through: a redirect the middleware made on a page
  load (a signed-in visitor on `/login`) belongs in the page's loader too
  when it must also hold on a client navigation.
