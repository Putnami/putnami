# Package manager, TypeScript, lint and styling

## Package manager

- The workspace keeps the repository's package manager and its lockfile:
  `putnami install` runs it, and no version is re-resolved. Do not delete
  the old lockfile or pin versions by hand.
- `putnami install` lists the new project where the package manager reads
  its members (`packages` of `pnpm-workspace.yaml` under pnpm) and adds the
  `@putnami/*` entries its `catalog:` dependencies need. Under pnpm it fails,
  naming the project, when one is still missing.
- Dependencies of the moved code go to the project's `package.json` with
  the versions of the old one: `putnami deps add <package>@<version>
  --projects <name>`.

## TypeScript

- The project's `tsconfig.json` maps the app's alias on `src/`:
  `"paths": { "@/*": ["./src/*"] }`, so imports of moved code do not change.
- The workspace config adds `noImplicitOverride`,
  `noPropertyAccessFromIndexSignature`, `noImplicitReturns` and
  `noFallthroughCasesInSwitch` to `strict`. Code written under Next.js's
  defaults fails on them: in the project's `tsconfig.json`, turn off the
  flags the code fails, and turn on `allowJs` when the app holds `.js`
  sources. Turn each flag back on once the code passes it.
- The template uses React 19 types. Code written for `@types/react` 18
  fails on `useRef<T>()` without an argument and on
  `RefObject<T | null>` props, which the type-check lists.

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

Replace the template's test, which asserts its example page, with tests of
the app through `createTestApp`: the middleware, a route, an error answer.
