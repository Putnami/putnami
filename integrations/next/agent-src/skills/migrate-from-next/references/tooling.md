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

- The project takes the `"type"` of the app's `package.json` with the first
  move, so a script or a config written as an ES module still runs. The
  adoption gives it to the root `package.json` too.

## After the adoption

- A commit hook left at the root, such as `.husky/pre-commit`, that calls a
  tool of the app, such as `lint-staged`, must call it in the app:
  `pnpm --dir apps/<name> exec lint-staged`. The end-to-end suite stays at the
  root, out of the app's lint config: the workspace's own config checks it.
- With `output: "standalone"`, Next.js traces from the workspace root and
  writes `.next/standalone/apps/<name>/server.js` in place of
  `.next/standalone/server.js`: change the start command, the `Dockerfile` and
  what copies `public/` and `.next/static` beside it.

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
  defaults, or under an app's own relaxed `strict`, fails on them: the first
  `migrate` turns off in the project's `tsconfig.json` each of these flags the
  app has off, and says which. Set one to `true` once the code passes it:
  `migrate` leaves a flag the file sets. Turn on `allowJs` when the app holds
  `.js` sources.
- The template uses React 19 types. Code written for `@types/react` 18
  fails on `useRef<T>()` without an argument and on
  `RefObject<T | null>` props, which the type-check lists. While both apps
  share the workspace, its install may resolve the app's `@types/react` 18
  for moved code: pin `@types/react` and `@types/react-dom` to 19 for the
  workspace, in the file its package manager reads: under pnpm, `overrides`
  of `pnpm-workspace.yaml` (pnpm 12 reads no `pnpm` block of the root
  `package.json`); under npm and Bun,
  `overrides` of the root `package.json`; under Yarn, its `resolutions`.

## Lint

- `putnami lint` runs the app's own Biome config when it has one; an
  ESLint config keeps running through its lint script. `migrate --rest` writes
  the paths of a Biome config as they are in the project, excludes the
  generated `schema/`, `infra/` and `.gen/` folders, and drops a preset for
  Next.js, such as `ultracite/biome/next`. `putnami lint` then formats what
  the moves wrote. Do the same by hand in an ESLint config.
- A `biome.json` of the project stands alone: no `extends` of the workspace's
  (`"root": false` with `"extends": "//"` fails under `putnami lint`), the
  rules the app turned off repeated in it, and, when `vcs.useIgnoreFile` is on
  and the project has no `.gitignore` of its own, `"vcs": { "root": "../.." }`.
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
`<name>.test.ts` beside it or in `__tests__/`, with the module, and `--rest`
the others. In each, it rewrites the imports, and the modules `vi.mock`,
`jest.mock` and their kin name: a moved route's methods become its handlers,
in the object a mock returns too, and a mock of `next/navigation` names
`src/lib/navigation.ts`. By hand, as `migrate` lists them:

- A test that renders the default export of a page, a layout or an
  `error.tsx`: it is a builder now, no component. Export the component by name
  and render that.
- A mock of another module of Next.js: mock what the migrated code imports.
- A test of the suite at the root: `--rest` points its imports of the app's
  code at the project's copy, and lists each other line that names the app's
  directory. Edit those before you delete the app.
- A test of `next.config` through `next/experimental/testing/server`: ask the
  Putnami app for the same URLs through `createTestApp`.

Replace the template's test, which asserts its example page, with tests of
the app through `createTestApp`: the middleware, a route, an error answer.
