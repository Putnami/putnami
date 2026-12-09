# Client build A/B

`build-ab.ts` rebuilds a real client entrypoint once per arm, with the flags
`buildEntrypoint` (`src/ssr/generator/build.ts`) uses, and reports the build
time and the raw and gzipped JavaScript bytes of each arm:

| Arm | Flags |
| --- | --- |
| `baseline` | the flags `buildEntrypoint` uses today |
| `react-compiler` | baseline and `reactCompiler: true` |
| `optimize-imports` | baseline and `optimizeImports` for the workspace barrel packages |

The arms mirror `buildEntrypoint`: when its flags change, change
`baselineOptions` in `build-ab.ts` too. Bundle bytes are deterministic; build
times depend on the machine and compare only between runs on one host. No test,
build or CI run executes it.

## Run

Build the sample first, then run the bench with the Bun the workspace pins
(`packageManager` in the root `package.json`), which `./putnamiw` installs
under `~/.putnami/toolchains/bun/bun-<version>/<platform>/bun`; on Linux x64
with Bun 1.4.5:

```bash
./putnamiw build --projects @example/03-web
cd typescript/framework/web
~/.putnami/toolchains/bun/bun-1.4.5/bun-linux-x64/bun run bench/build-ab/build-ab.ts                  # hydrate entry of 03-web
~/.putnami/toolchains/bun/bun-1.4.5/bun-linux-x64/bun run bench/build-ab/build-ab.ts --entry <path>   # any other entrypoint
```

`--iterations N` sets the measured builds per arm (7), after one discarded
warm-up build.

## Last reference result

Bun 1.4.0, 4-vCPU Intel Xeon @ 2.10 GHz Linux container, median of 7 builds
per arm, `03-web`:

| Measure | baseline | `react-compiler` | `optimize-imports` |
| --- | --- | --- | --- |
| hydrate bundle, gzip | 99,980 B | 102,171 B (+2.2 %) | 99,980 B (identical) |
| islands bundle, gzip | 76,872 B | 77,518 B (+0.8 %) | 76,872 B (identical) |
| hydrate build time | 23.5 ms | 25.9 ms (+10 %) | 22.4 ms (noise) |

Verdicts:

- **`--react-compiler`: an opt-in build parameter, off by default.** It costs
  2.2 % of client JavaScript and 10 % of build time on the reference
  application with no measurable gain, and SSR render cost is unchanged (the
  compiler's `ssr` output skips memoization). Its client-side re-render gain
  stays unmeasured until the repository has a browser harness.
- **`optimizeImports`: rejected.** The bundler already tree-shakes the
  barrels, so the output is byte-identical. Bun also turns it on for any
  package with `"sideEffects": false`, which the workspace packages do not set.

## Last run

2026-12-09, once `@putnami/web` runs on its own router, on a 4-vCPU Intel Xeon @ 2.10 GHz Linux container, Bun 1.4.5, 7 builds per arm, `03-web` hydrate entry:
baseline 86,460 B gzip (260,815 B raw), against 111,898 B gzip (337,269 B raw)
with React Router at `c45f88f9`, -22.7 %; `react-compiler` 88,849 B (+2.8 %),
`optimize-imports` 86,451 B (9 B less); build times 26.1, 26.9 and 25.6 ms.
The verdicts above hold.
