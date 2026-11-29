/**
 * Compares two results of the benchmark, a base (such as `main`) and a head
 * (such as a branch), and prints each metric's medians, its change and whether
 * the change is real: the two runs' [min, max] ranges are apart.
 *
 *   bun run typescript/dx-bench/bin/compare.ts <base.json> <head.json>
 *
 * It exits 2 when the two results do not compare: another kind, benchmark
 * version, runner, machine, install cache mode, corpus or mode.
 */
import { readFileSync } from 'node:fs';
import { compareResults, incomparable } from '../src/compare';

const [basePath, headPath] = process.argv.slice(2);
if (!basePath || !headPath) {
  process.stderr.write('usage: bun run typescript/dx-bench/bin/compare.ts <base.json> <head.json>\n');
  process.exit(2);
}
const base = JSON.parse(readFileSync(basePath, 'utf8'));
const head = JSON.parse(readFileSync(headPath, 'utf8'));
const reasons = incomparable(base, head);
if (reasons.length > 0) {
  process.stderr.write(`the two results do not compare:\n${reasons.map((r) => `- ${r}`).join('\n')}\n`);
  process.exit(2);
}
for (const d of compareResults(base, head)) {
  const sign = d.change > 0 ? '+' : '';
  process.stdout.write(
    `${d.name}: ${d.base} → ${d.head} (${sign}${Math.round(d.change * 1000) / 10} %)${d.real ? ' real' : ' within the spread'}\n`,
  );
}
