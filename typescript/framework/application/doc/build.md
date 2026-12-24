# Build the production executable without the Putnami CLI

`putnami-build` builds a project's production executable with Bun alone, and,
with `--image`, the build context of its container image. It needs neither the
Putnami CLI nor a `putnami.workspace.json`.

It ships with `@putnami/application`. In `package.json`:

```json
{
  "scripts": {
    "build": "putnami-build"
  }
}
```

```bash
bun run build                 # dist/serve.bundled-<os>-<arch>
bun run build -- --image      # dist/serve.bundled-linux-x64, dist/Dockerfile
docker build dist
```

`bun run` runs the bin of the installed package and never downloads one. The
TypeScript templates declare this script.

It runs at build time only. A running application never calls it.

## What it does

1. Runs the generate step, as [`putnami-generate`](generate.md) does: the API
   loaders, OpenAPI, React routes and client bundles, the analytics tracker
   and the route inventory.
2. Type-checks the project, as `putnami build` does in its `build~types` step:
   `tsc --noEmit` on the project's tsconfig (`tsconfig.app.json`,
   `tsconfig.lib.json`, `tsconfig.json`, else the workspace root's), over `src`,
   `bin` and `.gen` without the tests, with the compiler options `putnami build`
   passes. Bun transpiles without checking types, so this is the step that
   refuses a type error: it prints the compiler's diagnostics and exits 1
   before anything compiles. The `typescript` it runs is the project's
   (`node_modules/typescript` at or above it); without one the build fails and
   names the fix, `bun add --dev typescript`; a `typescript` that `package.json`
   declares and `bun install --production` leaves out fails the build earlier,
   in the generate step. A project with no tsconfig skips the check and says so. The check costs a few seconds, about
   4 to 9 on the templates and the samples, and runs with `--image` too. The
   templates declare `typescript` and a `typecheck` script, `tsc --noEmit`,
   that also checks the tests. The header of `src/build/typecheck.ts` lists
   where the check differs from `build~types`.
3. Writes the bundled serve entry `.gen/src/serve.bundled.ts` and the two
   modules beside it, `serve.bundled.config.ts` and `serve.bundled.loaders.ts`.
   The entry embeds the project's `conf/.env.yaml` and `conf/.env.<env>.yaml`
   files (never `conf/.env.local.yaml`, `conf/.env.prod.yaml` or a secrets
   file), imports the app entrypoint (package.json `main`, else `src/main.ts`),
   registers the generated server modules and runs the project's serve entry
   (the `./serve` export, else `src/serve.ts`), or starts the app itself.
4. Compiles the entry into one executable with the script
   `src/build/bun-compile.ts`, from a directory of its own under the output
   directory. The script writes what `bun build --compile --env=disable`
   writes, and `--bytecode --format=esm` from Bun 1.4.5 on. It applies the
   build keys of the project's `bunfig.toml`, when it has one, as
   `bun build --config` does. An ES module that imports a CommonJS module of
   `react`, `react-dom` or `react-router` reads its exports as plain values,
   as under `bun run`, and not through a getter per call. `--splitting`
   splits the code, as the TypeScript extension's `compileSplitting` option
   does: see its build page for when an executable needs it and what it costs.
   The executable this machine runs then starts once, with
   `PUTNAMI_START_CHECK=1`, and exits once the modules its start path imports
   have evaluated: a crash there fails the build with its output.
   `--no-start-check`, or `compileStartCheck: false`, skips it.
5. Copies `.gen/public`, the client files, beside the executable, which serves
   that copy: a later generate, test or build of the project leaves a running
   executable's pages working, until a build writes the same output directory.
   With `--image`, adds `putnami-buildinfo.json` (the build stamp) and a `Dockerfile`.

## Production, whatever the shell exports

The build is a production build in any shell. The compile runs with
`NODE_ENV=production`: Bun picks its JSX runtime from the builder's
`NODE_ENV`, and any other value emits development calls that an image, which
runs with `NODE_ENV=production`, cannot resolve. `--env=disable` keeps every
`process.env` read a run-time read. The client bundles of `@putnami/web` set
`NODE_ENV=production` themselves. A shell that exports `NODE_ENV=development`
therefore builds the same bundles and the same executable as a shell that
exports nothing. The generate hooks see the shell's environment otherwise, as
under `putnami build`.

## The same build as `putnami build`

`putnami build --compile` and `putnami-build` write the same bundled serve
entry for the same activation, and compile it with the same script and the
same arguments: `putnami build` embeds a byte-identical copy of
`bun-compile.ts`. Built with the same Bun into the same output directory, the
two executables are byte-identical. Bun's bundle names each module by its path relative to the
directory the compile runs from, so another output directory changes those
comments, not the code. A project that sets `compileSplitting` compiles split
on both paths; a split executable is not byte-identical across compiles when a
module loaded through `import()` imports CSS.

The activation comes from another source. `putnami build` reads the generated
server modules and the config definitions from the capability manifest,
`.gen/schema/capabilities.json`, which `@putnami/application` publishes only
from the CLI's build stamp, `.gen/version.json`. `putnami-build` writes no
stamp, and removes one a previous `putnami build` left in `.gen`: that stamp
describes the tree of that build, and the generate hooks would publish a
manifest from it. So a build without the CLI publishes no manifest, whatever
ran before it in the same `.gen`. In its place, the generate step writes the
paths of the config definitions the manifest would declare to
`.gen/config-definitions.json`, collected at the same point and by the same
walk. The entry registers the server modules the generate step exported,
which are the ones the CLI's manifest names, and its start guard asserts those
config definitions: like the CLI's executable, the Bun-only executable refuses
to start when one of them is not registered. The command prints how many it
asserts. These are the definitions of the project's own plugin tree and config
registry: a definition the CLI merges from a dependency's capability manifest
is not asserted unless the project registers it too.

The image is the one `putnami package --docker` assembles: the pinned
`gcr.io/distroless/cc-debian12:nonroot` base, the executable at
`/app/<project name>`, the client assets at `/app/.gen/public`, the build
stamp at `/app/.gen/version.json`, `NODE_ENV=production`, `PORT`, `PWD=/app`,
the working directory `/app`, the exposed port and the executable as the
entrypoint. The modes are the CLI's whatever the host's umask: 0755 for the
executable and for each asset directory, which the image's non-root user must
traverse, and 0644 for each other file. The staged assets carry their modes,
and the Dockerfile sets the executable's and the stamp's. The CLI assembles its layers itself and content-addresses the
stamp from the image plan; `docker build` stamps a digest of the executable and
the assets instead, so the image digests differ.

The output directory of `--image` cannot be the project itself or lie inside
its `.gen`: staging there would remove the client assets the image ships, and
the command refuses it.

A project that declares `options["@putnami/typescript"].runtime` `node` in its
`putnami.json` runs on Node: `putnami build` bundles it for Node and `putnami
package --docker` ships a Node image. `putnami-build` builds Bun executables
only, and refuses such a project.

The image port is `--port`, else `putnami.port` of `conf/.env.production.yaml`
or `conf/.env.yaml`, else `options.serve.port` of `putnami.json`, else 3000.

## Options

| Option | Meaning |
|---|---|
| `--project <dir>` | Project directory. Default: the working directory. |
| `--outdir <dir>` | Output directory, relative to the project. Default: `dist`. |
| `--target <target>` | Bun compile target, such as `bun-linux-arm64`. Default: this machine's. |
| `--image` | Also stage the image's build context, and compile for the image platform. |
| `--platform <os/arch>` | Image platform. Default: `linux/amd64`. Needs `--image`. |
| `--port <port>` | Image port. Needs `--image`. |
| `--clear` | Remove `.gen/` before generating. |
| `--debug` | Pass `debug` to each generate hook and print its debug logs. |
| `-h`, `--help` | Show the help. |

The executable is named after the entry and the target:
`serve.bundled-linux-x64`, `serve.bundled-darwin-arm64`. The command exits
with 0 on success, 1 when a step fails, and 2 on a usage error.
