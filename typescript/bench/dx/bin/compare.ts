/**
 * Compares two results of the benchmark, a base (such as `main`) and a head
 * (such as a branch), and prints each metric's medians, its change and its
 * verdict: real, within the spread, or inconclusive (src/compare.ts). For two
 * agent results, it then prints the activity each task's runs recorded from
 * their transcripts, run by run and side by side, with no verdict: a side
 * without one prints `none`.
 *
 *   bun run typescript/bench/dx/bin/compare.ts <base.json> <head.json>
 *
 * It exits 2 when the two results do not compare: another kind, benchmark
 * version, runner, machine, install cache mode, round or run count, mode, or
 * an incomplete agent result, or, for an agent result that records no digest
 * per task, another corpus. A task only one side ran, or whose digests differ,
 * is listed as not compared.
 */
import { readFileSync } from 'node:fs';
import { activitySideBySide, comparedTasks, compareResults, incomparable } from '../src/compare';

const [basePath, headPath] = process.argv.slice(2);
if (!basePath || !headPath) {
  process.stderr.write('usage: bun run typescript/bench/dx/bin/compare.ts <base.json> <head.json>\n');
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
  const change = d.name.endsWith(' success') ? `${sign}${d.change}` : `${sign}${Math.round(d.change * 1000) / 10} %`;
  const p = d.p === undefined ? '' : `, p = ${d.p}`;
  process.stdout.write(`${d.name}: ${d.base} → ${d.head} (${change}${p}) ${d.verdict}\n`);
}
if (base.kind === 'dx-bench/agent') {
  for (const { task, reason } of comparedTasks(base, head).uncompared) {
    process.stdout.write(`${task}: not compared, ${reason}\n`);
  }
  const rows = activitySideBySide(base, head);
  if (rows.length > 0) {
    process.stdout.write('activity per run, side by side, not compared:\n');
    for (const row of rows) {
      process.stdout.write(`${row.name}: ${row.base} | ${row.head}\n`);
    }
  }
}
