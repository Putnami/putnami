# Client bundle weight

`bundle-weight.ts` builds a hydrate entry with the flags `runClientBuild`
(`src/ssr/generator/client-build.worker.ts`) uses, plus external source maps,
and attributes each minified byte to the module it comes from. It reports the
bundle's gzip and raw bytes, then the bytes of each group (a package, a
directory of a framework package, or the application) and of each framework
module.

It weighs two entries:

| Entry | What it is |
| --- | --- |
| `minimal` | the entry the client generator writes for `test/fixtures/bundle-weight-app`: a layout with links, a page and a page with a loader, with no form, fetcher, island or locale |
| `03-web` | the generated entry of `typescript/samples/03-web`, with forms, actions and an island |

Both are built as the client of an application without locales is built,
which drops the locale code; `--localized true` builds them as for a localized
application. The bytes counted are those the client build ships: the bench
leaves out the comments that name its source maps.

When `runClientBuild`'s flags change, change the build in `bundle-weight.ts`
too. Bytes are deterministic for one Bun version. The gzip of a group alone
is an estimate: gzip compresses a group better inside its bundle. No test,
build or CI run executes the bench.

## Run

```bash
./putnamiw build --projects @example/03-web
cd typescript/framework/web
~/.putnami/toolchains/bun/bun-1.4.5/bun-linux-x64/bun run bench/bundle-weight/bundle-weight.ts                  # minimal and 03-web
~/.putnami/toolchains/bun/bun-1.4.5/bun-linux-x64/bun run bench/bundle-weight/bundle-weight.ts --entry <path>   # any other entry
~/.putnami/toolchains/bun/bun-1.4.5/bun-linux-x64/bun run bench/bundle-weight/bundle-weight.ts --localized true # as for a localized application
```

## Last run

2026-12-09, Bun 1.4.5. Before: at `55f467bf`, once route data loads in one
request. After: once the file type table of `@putnami/utils` and the locale
code of an application without locales leave the bundle.

| Entry | before, gzip | after, gzip | before, raw | after, raw |
| --- | --- | --- | --- | --- |
| `minimal` | 84,063 B | 82,385 B (-2.0 %) | 255,857 B | 251,497 B |
| `03-web` | 86,800 B | 85,861 B (-1.1 %) | 261,757 B | 259,609 B |

React, React DOM and the scheduler weigh about 67.7 KB gzip of each. Before,
two parts served no use of `minimal`: the file type table of `@putnami/utils`
and two values of its validator (1,095 B raw), server-side upload validation
that reached the bundle through the package's barrel because top-level calls
built them, and the locale code of `Link` and `hydratePage` (3,173 B raw),
which an application without locales never runs. Both are gone. What remains is used:
the router core (20,955 B raw), its React bindings, the route data client
with its status text table, which names the status of an answer that comes
before any route over HTTP/2, scroll restoration and navigation events.
