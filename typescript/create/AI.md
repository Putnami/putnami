# @putnami/create

The package `bun create @putnami` runs. It renders the `typescript-web` or
`typescript-server` template into a new directory, pinned to the `@putnami/*`
versions it was released with, for a project that runs with Bun alone.

Use this package when you need:

- a new Putnami TypeScript application outside a Putnami workspace
- to render a template from code, with the same rules `putnami projects create` applies

Do not use this package for:

- a project inside a Putnami workspace: run `putnami projects create <name> --template typescript-web`
- the dev, test and build commands of the created project: they are its `package.json` scripts

## Methods

| Export | Purpose |
|--------|---------|
| `createProject(options)` | Renders a template into a new or empty directory and returns the files written |
| `run(args, io)` | The command line: `<directory> [--template web\|server] [--registry <url>]`; returns the exit code |
| `TEMPLATES`, `findTemplate(name)` | The templates the package holds, by short name or manifest name |
| `renderTemplate(template, vars)`, `evalTemplate(content, vars)` | The CLI render rules: `.template` files substituted and stripped |
| `pinFrameworkDependencies(packageJson, versions)` | Pins every `@putnami/*` dependency; throws `UnpinnedFrameworkPackageError` on a missing pin |
| `readPinnedVersions()` | The version of the installed package and the framework versions it pins |

## Command

```bash
bun create @putnami my-app --template server
bunx @putnami/create@canary my-app --registry https://npm.putnami.dev
```

A directory that exists and is not empty, an invalid npm package name or an
unknown template is refused before a file is written (exit code 1); a usage
error exits 2.

## Creating from code

```ts
import { createProject, readPinnedVersions } from '@putnami/create';

const { version, versions } = readPinnedVersions();
const result = createProject({ directory: 'my-app', template: 'web', versions, putnamiVersion: version });
console.log(result.files);
```
