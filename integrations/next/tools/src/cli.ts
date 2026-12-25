// The commands: plan prints the migration plan and writes it under
// .putnami/next/, after recording the entries --ported names as ported by
// hand; migrate moves a route, a folder or every route or page.
import { existsSync, mkdirSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { booleanFlag, type JobContext, positionals, stringFlag, stringFlags, workspacePath } from './context';
import { migrate, renderResult } from './migrate';
import { buildPlan, PORTED_FILE, recordPorted, renderPlan } from './plan';

/** Where plan writes its JSON, workspace-relative. */
export const PLAN_FILE = '.putnami/next/plan.json';

const VALUED = ['app', 'to', 'md', 'codemod', 'ported'];

export function run(root: string, app: string, args: readonly string[], context: JobContext): number {
  // biome-ignore lint/suspicious/noConsole: CLI report output
  const out = (text: string) => console.log(text.trimEnd());
  const [verb, ...rest] = positionals(args, VALUED);
  const to = stringFlag(args, context, 'to');
  const project = to === undefined ? '' : workspacePath(root, 'to', to);
  if (project === '.') throw new Error('--to names the workspace root, which is never a project: name its directory');
  if (project !== '' && project === app) throw new Error(`--to names the Next.js app ${app}: name the Putnami project`);
  if (verb === 'plan') {
    const md = stringFlag(args, context, 'md');
    const mdPath = md === undefined ? undefined : workspacePath(root, 'md', md);
    const ported = stringFlags(args, context, 'ported');
    if (ported.length) {
      const recorded = recordPorted(root, app, project || '<project>', ported);
      out(`Recorded as ported by hand in ${app === '.' ? '' : `${app}/`}${PORTED_FILE}: ${recorded.join(', ')}.`);
    }
    const plan = buildPlan(root, app, project || '<project>');
    mkdirSync(dirname(join(root, PLAN_FILE)), { recursive: true });
    writeFileSync(join(root, PLAN_FILE), `${JSON.stringify(plan, null, 2)}\n`);
    const markdown = renderPlan(plan);
    if (mdPath) {
      mkdirSync(dirname(join(root, mdPath)), { recursive: true });
      writeFileSync(join(root, mdPath), markdown);
    }
    out(markdown);
    out(`Wrote ${PLAN_FILE}${mdPath ? ` and ${mdPath}` : ''}.`);
    if (plan.done)
      out('No route is left on Next.js: remove the extension with putnami extensions remove @putnami/next.');
    return 0;
  }
  if (verb === 'migrate') {
    const selector = rest[0];
    const everything = booleanFlag(args, context, 'rest');
    if (Boolean(selector) === everything || !project) {
      out(
        'Usage: putnami next migrate <route-file-or-folder> | route | page | --rest --to <project> [--apply] [--codemod <name>...]',
      );
      return 2;
    }
    if (!existsSync(join(root, project, 'putnami.json')))
      throw new Error(
        `--to ${to} holds no putnami.json: name the directory of the Putnami project, such as apps/web, or create it first`,
      );
    const apply = booleanFlag(args, context, 'apply');
    const result = migrate(root, app, project, selector ?? '', {
      apply,
      codemods: stringFlags(args, context, 'codemod'),
      rest: everything,
    });
    out(renderResult(result, apply));
    return 0;
  }
  out(
    'Usage: putnami next plan [--to <project>] [--md <file>] [--ported <route-or-file>...] | putnami next migrate <route-file-or-folder> | route | page | --rest --to <project> [--apply]',
  );
  return 2;
}
