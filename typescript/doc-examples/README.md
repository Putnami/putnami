# TypeScript documentation examples

`putnami test` here type-checks every TypeScript code block (`ts`,
`typescript`, `tsx`) of the markdown documents `examples.json` names, with the
TypeScript compiler, against the packages of this workspace. An example that
no longer compiles fails the test.

- Each block is checked as a module. A block that only holds class members,
  such as a repository method, is checked inside a class.
- A block may use names it does not declare. When another block of the same
  document imports a name the block uses, the check imports it the same way.
  Otherwise a name exactly one framework package exports is imported from it
  when the block calls it, renders it or reads an existing property from it.
- Unused names, possibly undefined values, signature listings and a name
  declared again to show an alternative are tolerated. Every other error
  fails.
- Mark a fence `ts nocheck` for pseudo-code or a block with elisions.

An inline code span outside the fenced blocks that states a handler signature
is checked too: a `handle(` or `render(` call, or a builder call, whose
argument is an arrow function or a function expression, and a page's
`page().render(Component)`. It opens with the builder it belongs to,
`endpoint(`, `loader(`, `action(`, `page(` or `handler(`, and compiles, an
elided body `=> ...` or `{ ... }` standing for any value. That body reads
`params` from each parameter named `ctx` or `context`, so a signature that
puts the context where the code passes the deps fails, although TypeScript
accepts a handler with fewer parameters than it is given. Write
`endpoint().inject({ users: UserService }).handle((ctx) => ctx.deps.users)`,
not `handle((deps, ctx) => ...)`, which names no builder and fails.

To check a new document, add its path or a glob that matches it to
`examples.json`, and a test `filePatterns` entry of `putnami.json` that covers
it: the declared inputs decide when the check runs again, and the test fails
when a checked document is not one of them.

`test/ai-md.test.ts` holds each `typescript/framework/*/AI.md` to a quick
reference: at most 12 KB, opening, after a preamble of at most 1 KB, with a
`## Methods` section that holds its method table. Content
for framework authors goes to the package's `doc/contributing/`, the rest of
the reference to its `doc/`.
