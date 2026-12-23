# Package manager, TypeScript, lint and styling

## Package manager

- The workspace keeps the repository's package manager and its lockfile:
  `putnami install` runs it, and no version is re-resolved. Do not delete
  the old lockfile or pin versions by hand.
- `putnami install` lists the new project where the package manager reads
  its members (`packages` of `pnpm-workspace.yaml` under pnpm) and adds the
  `@putnami/*` entries its `catalog:` dependencies need. Under pnpm it fails,
  naming the project, when one is still missing.
- `migrate` adds to the project's `package.json` each package the code it
  writes imports, which the app declares, at the version installed for the
  app, with its `@types/` package; a package the project has keeps its
  version. Run `putnami install` after it. A package the app does not
  declare is listed: add it with `putnami deps add <package>@<version>
  --projects <name>`.

## TypeScript

- `migrate` maps the app's alias in the project's `tsconfig.json`, with the
  first move that imports through it, on the same directory under `src/`:
  `"paths": { "@/*": ["./src/*"] }` when the app maps `@/*` on `./*`. It
  leaves an alias the project maps already, and lists the entry to add when
  the project inherits its `paths`. An import through it keeps working when its target keeps its path;
  `migrate` rewrites, through the same alias, one whose target lands
  elsewhere, such as a module of `app/api/`, which lands under `src/api/`.
- The workspace config adds `noImplicitOverride`,
  `noPropertyAccessFromIndexSignature`, `noImplicitReturns` and
  `noFallthroughCasesInSwitch` to `strict`. Code written under Next.js's
  defaults fails on them: in the project's `tsconfig.json`, turn off the
  flags the code fails, and turn on `allowJs` when the app holds `.js`
  sources. Turn each flag back on once the code passes it.
- The template uses React 19 types. Code written for `@types/react` 18
  fails on `useRef<T>()` without an argument and on
  `RefObject<T | null>` props, which the type-check lists. While both apps
  share the workspace, its install may resolve the app's `@types/react` 18
  for moved code: pin `@types/react` and `@types/react-dom` to 19 for the
  workspace, in the version pins of the root `package.json` that its
  package manager reads.

## Lint

- `putnami lint` runs the app's own Biome config when it has one; an
  ESLint config keeps running through its lint script. Re-root the config's
  paths on the project's `src/`, and exclude the project's generated
  `schema/` and `infra/` folders. Drop the Next.js presets.
- `putnami lint` fixes by default: run `putnami lint --no-fix` first, and
  fix once the config matches the moved files.

## Styling

- Tailwind 4 through `@tailwindcss/postcss`: delete `postcss.config.*` and
  add `tailwindcss` and `bun-plugin-tailwind` to the project with `putnami
  deps add`. The global stylesheet keeps `@import "tailwindcss"` and its `@plugin` and
  `@source` lines; the root layout imports it.
- Tailwind 3, other PostCSS plugins and Sass: Bun's CSS build runs no
  PostCSS step; no counterpart. CSS Modules work as in Next.js.

## The project's own tests

`putnami test` runs the runner the project's `test` script names: an app
tested with Vitest gives the project `"test": "vitest run"` and its
`vitest.config.*`, as the plan says. `migrate` copies a module's tests,
`<name>.test.ts` beside it or in `__tests__/`, with the module.

Replace the template's test, which asserts its example page, with tests of
the app through `createTestApp`: the middleware, a route, an error answer.
