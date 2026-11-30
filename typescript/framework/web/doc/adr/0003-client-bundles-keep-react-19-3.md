# ADR 0003 — The client bundles keep React 19.3 and the client features since October

- **Status**: accepted
- **Scope**: the client bundles `@putnami/web` builds, as the `03-web`
  sample's `web-manifest.baseline.json` budgets them

## Context

The gate checks the client JS of `typescript/samples/03-web` against a
committed baseline. The baseline of 2026-10-01 had not been checked since, and
the bundles had grown past it. Each gained byte had to be attributed to the
commit and the module that added it, and either removed or kept on purpose.

The `@putnami/web` build hook ran on `03-web` for each first-parent commit of
`main` from `f6260437` (2026-10-01) to `1f7c77a2` that touched `typescript/`,
`bun.lock` or a `package.json`. All runs used Bun 1.4.5 and counted gzip bytes,
on a 4 vCPU Intel Xeon shared container. Over that range, the hydrate bundle
grew from 100,079 to 114,499 bytes and the islands bundle from 76,300 to
88,700.

| Cause | Commit | Hydrate | Islands |
|---|---|---|---|
| React 19.3: `react-dom-client.production.js`, +28,977 raw bytes | `176eb6e2` | +9,001 | +8,771 |
| The `@putnami/runtime` error barrel, imported by the loader handler | `de844447` | +2,615 | +2,386 |
| i18n: locale routes, catalogs, translated paths | `88d5ce1a`, `ca965fa5`, `fc4b3d6b` | +1,268 | +1,111 |
| Client navigation and forms: redirects, scroll, fragments, layout data | 9 commits from `0cbee44d` to `0da6c5d7` | +1,526 | +133 |
| Other (schema, application) | `9878ad83`, `06fa573b` | +10 | -1 |

Two of these causes were not needed:

- The runtime error barrel: the loader handler now names an error status
  from a client table.
- `Link`, the locale helpers and React Router in an islands bundle whose
  islands render no link: these components are now created in pure
  expressions.

With both removed, the bundles are 110,907 (hydrate) and 69,138 (islands).
After the merge of `main` at `c4c1b744`, `./putnamiw build --projects
@example/03-web` writes 110,867 and 68,834 to the sample's
`.gen/putnami-web-manifest.json`. The hydrate bundle stays 10,788 bytes over
2026-10-01:

- React 19.3 adds 9,001.
- The features and the other commits add 1,113 net: 2,804 in, less the
  1,691 the pure expressions took out. Most of those 1,691 bytes are code added
  since October: `Link` grew from 474 to 1,602 raw bytes, and the locale
  helpers are new. Gzip bytes do not split by module, so the exact share is not
  known.
- The loader handler's error path keeps 714 of its 2,615: its status table and
  the error it throws.
- The later merges of `main` take 40 net. The merge of `c4c1b744` adds 302,
  measured by rebuilding with one file swapped at a time; gzip bytes do not add
  up exactly, so the parts are approximate:
  - the client table, which now holds every status the runtime names: about
    181;
  - the path for a thrown response of any status (`d786db37`): about 83;
  - the rest of the merge of `c4c1b744`: about 38.

  The schema descriptors of `@putnami/utils`, now pure, leave the bundle
  (-335). The first merge of `main` takes 7.

The islands bundle ends 7,466 bytes under 2026-10-01.

Each commit was measured in one Git worktree, with Bun 1.4.5 on the `PATH`.
The worktree was checked out at the commit and set up with `bun install
--frozen-lockfile --ignore-scripts`. Then `bun run
typescript/framework/web/bin/generate.ts --putnami-context <context>` built the
03-web sources in place, with a context of the shape the client-bundle test
(`test/ssr/sample-client-bundles.test.ts`) writes. Each run reads `bundles`
from `.gen/putnami-web-manifest.json`. For module sizes, `buildEntrypoint` in
`src/ssr/generator/build.ts` was patched to write Bun's metafile of each client
build, and the `bytesInOutput` of each input were compared between commits.

## Decision

The client bundles keep the bytes React 19.3 and the client features added
since 2026-10-01. The workspace resolves React 19.3 because a fresh install of
the published packages resolves it. The features are what the bytes buy.

Two options are rejected, on the measurement above:

- **Pin React 19.2.** It would save 9,001 hydrate and 8,771 islands bytes, but
  the workspace would then test a React its consumers do not get.
- **Narrow the published React peer range.** It would save the same bytes, but
  it would hold every consumer back on an older React.

The baseline holds what remains: 110,867 hydrate and 68,834 islands. From
there the gate refuses more than 5 % per route.

## Consequences

A later React upgrade that grows the bundles needs its own measurement and a
baseline refresh in the same change. Its bytes are no longer hidden in an
unchecked baseline.
