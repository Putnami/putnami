# @putnami/typescript-dx-bench

Measures, against the tree it runs from, what a developer and a coding agent pay to ship a Putnami TypeScript app. A change that claims a developer-experience gain quotes it from two runs of this benchmark on one host: one on `main`, one on its branch.

Nothing here runs in CI, and no timing it measures gates a change: rounds on one host spread by several percent.

## Dev metrics

```bash
bun run typescript/dx-bench/bin/dev.ts [--rounds 3] [--templates typescript-server,typescript-web] [--cold-install] [--out <file>]
```

Each round renders a template into a new throwaway workspace and times, with the CLI `./putnamiw` builds from this tree:

| Metric | What it times |
|---|---|
| `install` | `putnami install`: the extensions and the dependencies. With `--cold-install`, every round starts from an empty package cache, so the downloads count too. |
| `coldStart` | `putnami serve` until the template's first page answers 200. |
| `rebuild` | An edit of a source file while the project serves, until the page answers with the edit. |
| `build` | `putnami build --no-cache`, the production build. |
| `typecheck` | The `build~types` task of that build. |

The workspace measures this tree, not a release: it loads the TypeScript extension and `@putnami/dev` from their source, and installs the framework packages from archives `bun pm pack` makes of `typescript/framework/*`. A first round warms the caches the CLI and Bun keep across workspaces and is not reported.

The result is one JSON document, by default under `.putnami/dx-bench/`: each round's metrics and load, the median, bounds and spread of each metric, the commit and whether the tree was dirty, the machine, the Bun version and the load ratio (one-minute load average over the CPUs) at the start and the end. Compare two results of one host only, run while the host is otherwise idle.

## Commands

```bash
putnami test @putnami/typescript-dx-bench  # the benchmark's own unit tests, no measurement
```
