# Signatures

An endpoint handler reads its deps on the context:
`endpoint().inject({ users: UserService }).handle((ctx) => ctx.deps.users)`.

An endpoint handler that takes the deps first is not one the code accepts:
`endpoint().inject({ users: UserService }).handle((deps, ctx) => ...)`.

A loader handler takes the deps first: `loader().inject({ posts: PostService }).handle((deps, ctx) => ...)`.

A loader handler has no deps on its context:
`loader().inject({ posts: PostService }).handle((ctx) => ctx.deps.posts)`.

A bare signature names no builder: `handle((deps, ctx) => ...)`.

```ts
// A fenced block is checked as an example, not as a signature: `handle((x) => x)`.
```

A loader given its handler directly takes the context alone: `loader((ctx) => ...)`.

An action given its handler directly does not take the deps: `action((deps, ctx) => ...)`.

A function expression is a handler too: `endpoint().handle(function (ctx) { ... })`.

A function expression that takes the deps first: `endpoint().inject({ users: UserService }).handle(function (deps, ctx) { ... })`.

A page renders a component: `page().render(About)`.

A page does not render a string: `page().render('About')`.

A mention of the method states no signature: `page().render()`.

A loader handler that puts the context first, with an elided body: `loader().inject({ posts: PostService }).handle((ctx) => ...)`.

An action handler that puts the context first: `action().inject({ contacts: ContactService }).handle(async (ctx) => ...)`.

An action handler with the deps first: `action().inject({ contacts: ContactService }).handle(async (deps, ctx) => ...)`.
