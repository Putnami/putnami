# HTML compression

What compressing page HTML costs per page size, coding and level, in
process: `compressHtml`, the one call a rendered page whose document comes in
one batch takes, and what `compressedStream` adds to draining a one-chunk
document stream. No server and no network, so the numbers compare between
rows and between two runs on one host, and the bench gates nothing.

## Run

With the Bun the workspace pins, which `./putnamiw` installs under
`~/.putnami/toolchains/bun/bun-<version>/<platform>/bun`; on Linux x64 with
Bun 1.4.5:

```bash
cd typescript/framework/web
NODE_ENV=production taskset -c 1 ~/.putnami/toolchains/bun/bun-1.4.5/bun-linux-x64/bun run bench/html-compression/bench.ts
```

## Last result

2026-12-09, 4-vCPU Intel Xeon @ 2.30 GHz Linux container, Bun 1.4.5, one
pinned CPU, process CPU time per call:

| Page | Bytes | Brotli 2 | gzip 3 | Brotli 9 (once) | gzip 6 (once) |
| --- | --- | --- | --- | --- | --- |
| minimal page | 264 | 208 B, 9 µs | 200 B, 8 µs | 154 B, 16 µs | 200 B, 8 µs |
| 100-row table | 13,793 | 1,487 B, 40 µs | 2,023 B, 33 µs | 1,264 B, 203 µs | 2,046 B, 58 µs |
| 300-row table | 41,741 | 3,741 B, 90 µs | 5,500 B, 90 µs | 2,979 B, 741 µs | 5,556 B, 211 µs |
| 1000-row table | 139,503 | 10,408 B, 268 µs | 17,020 B, 260 µs | 6,951 B, 1.80 ms | 16,676 B, 411 µs |

The stream path costs within a few µs of one call: a document in one batch
is compressed in one call, after one turn of the event loop.

## Why these levels

Measured on the same pages with `zlib.brotliCompressSync` and `Bun.gzipSync`:

- **Per request:** Brotli 2 sends fewer bytes than gzip at any level for
  about the CPU of gzip 3 (on the 1000-row table, 10.4 KB against 17.0 KB);
  Brotli 3 costs more than 2 for more bytes, Brotli 4 saves 7 % of the bytes
  for 2.5 times the CPU, and gzip 3 sends the bytes of gzip 6 for 43 to
  63 % of its time.
- **Once:** Brotli 9 is within 10 % of the bytes of Brotli 11 for 1/30 to
  1/85 of its time (51 ms for the 300-row table at 11), and Brotli 10 and 11
  would hold the event loop tens of milliseconds on a first request. gzip 9
  sends no fewer bytes than gzip 6 on these pages.

Against the render: the 1000-row table renders in about 1.75 ms
(`bench/ssr-render`), so Brotli 2 adds about 15 % to that page in process.
Served under load, the bench subject's pages measured on this host:

| Page | Accept-Encoding | `html_bytes` before → after | `cpu_per_request` before → after |
| --- | --- | --- | --- |
| B `/static` | browser (`gzip, deflate, br, zstd`) | 53,944 → 3,596 (br) | 57.4, 58.1 → 39.5, 37.7 µs |
| B `/static` | none | 53,944 → 53,944 | 47.5, 50.8 → 47.5, 45.4 µs |
| A `/table/1000` | browser | 101,079 → 9,523 (br) | 3,163, 2,759 → 3,101, 3,127 µs |
| A `/table/1000` | none | 101,079 → 101,079 | 2,838, 2,845 → 2,667, 2,503 µs |

`main` (`f0b9ca5b`) against this change, `default` profile, server pinned to
one CPU, load from 64 keep-alive connections on the other three, two runs
alternated, each the median of three 5 s rounds, load1 0.6 to 2.4. Rounds on
this host spread by about 10 %. With a browser's `Accept-Encoding`,
`/table/1000` costs about 5 % more than on `main` (medians 2,961 → 3,114 µs),
and about 18 % more than the same page sent plain after the change (2,585 µs),
which is what Brotli 2 adds to a 101 KB page. A pre-rendered page costs less
compressed than plain: it is compressed once, and the server writes 15 times
fewer bytes.
