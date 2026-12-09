// A preload for a measurement build of an application: it times each request Bun.serve hands to
// the application, and each call a measurement build wraps in `globalThis.__step(label, fn)`.
// SIGUSR2 appends the totals, in µs, to $STEPS_OUT as one JSON line and starts them again.
// See README.md, "Rebuild of a tagged page". No test, build or CI run loads it.
// Per-step wall time on the main thread, for a measurement build only. A step's time is
// inclusive: it holds the steps it awaits. Requests run one at a time and the data wait is
// removed, so a step's wall time is its main-thread CPU, plus any wait on Bun's pool threads.
type Acc = Map<string, { ns: number; n: number }>;
const acc: Acc = new Map();
const add = (label: string, t: number) => {
  const e = acc.get(label) ?? { ns: 0, n: 0 };
  e.ns += Bun.nanoseconds() - t;
  e.n += 1;
  acc.set(label, e);
};
const g = globalThis as unknown as { __step: <T>(label: string, f: () => T) => T };
g.__step = (label, f) => {
  const t = Bun.nanoseconds();
  let r: unknown;
  try {
    r = f();
  } catch (e) {
    add(label, t);
    throw e;
  }
  if (r && typeof (r as Promise<unknown>).then === 'function') {
    return (r as Promise<unknown>).then(
      (v) => (add(label, t), v),
      (e) => {
        add(label, t);
        throw e;
      },
    ) as never;
  }
  add(label, t);
  return r as never;
};
const out = process.env['STEPS_OUT'] ?? 'steps.jsonl';
process.on('SIGUSR2', async () => {
  const row: Record<string, { us: number; n: number }> = {};
  for (const [k, v] of acc) row[k] = { us: Math.round(v.ns / 10) / 100, n: v.n };
  await Bun.write(out, `${(await Bun.file(out).exists()) ? await Bun.file(out).text() : ''}${JSON.stringify(row)}\n`);
  acc.clear();
});
process.on('SIGINT', () => process.exit(0));
const serve = Bun.serve;
const label = (req: Request) => `${req.method} ${new URL(req.url).pathname}`;
const wrap =
  (f: (...a: unknown[]) => unknown) =>
  (req: Request, ...rest: unknown[]) => {
    const l = `http ${label(req)}`;
    return g.__step(l, () => f(req, ...rest));
  };
(Bun as unknown as { serve: unknown }).serve = (o: Record<string, unknown>) => {
  if (typeof o['fetch'] === 'function') o['fetch'] = wrap(o['fetch'] as never);
  const routes = o['routes'] as Record<string, unknown> | undefined;
  if (routes) {
    for (const [k, v] of Object.entries(routes)) {
      if (typeof v === 'function') routes[k] = wrap(v as never);
      else if (v && typeof v === 'object' && !(v instanceof Response)) {
        for (const m of Object.keys(v)) {
          const h = (v as Record<string, unknown>)[m];
          if (typeof h === 'function') (v as Record<string, unknown>)[m] = wrap(h as never);
        }
      }
    }
  }
  return serve.call(Bun, o as never);
};
