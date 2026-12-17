import { afterAll, describe, expect } from 'bun:test';
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, relative } from 'node:path';
import type { GenerateResult } from '@putnami/application';
import { specTest } from '@putnami/runtime/spectest';

/**
 * An events() plugin whose handler folder lies outside the project: a
 * workspace library's `src/events`. The generated handler loader used to be
 * written at `.gen/<project-relative scan path>`, which for such a folder
 * climbs out of `.gen/` and out of the project, where `@putnami/events` does
 * not resolve. It now goes under `.gen/@external/`.
 */

const EVENTS_ROOT = join(import.meta.dir, '..', '..');
const APPLICATION_ROOT = join(EVENTS_ROOT, '..', 'application');
const TIMEOUT_MS = 60_000;
const REPORT_MARKER = 'events-external-scan-root-report:';
const originalProjectRoot = process.env['PUTNAMI_PROJECT_ROOT'];
const temporaryRoots: string[] = [];

/** A workspace library that exports its handler folder, the way a library names one. */
const LIBRARY = `import { resolve } from 'node:path';
export const eventHandlers = resolve(import.meta.dir, 'events');
`;

const HANDLER = `import { handler, topic } from '@putnami/events';
export const Created = topic('library.created', { value: String });
export const received: string[] = [];
export default handler(Created).handle(async (message) => {
  received.push(message.payload.value);
});
`;

const MAIN = `import { application } from '@putnami/application';
import { events } from '@putnami/events';
import { eventHandlers } from '../../../lib/src/index';

// Port 0: the server binds a free port itself, and the app reaches it in process.
export const app = () => application().use(events({ scanPath: eventHandlers, port: 0 }));
`;

/** Starts the app from the generated loader, publishes one event and reports what the handler received. */
const SERVE = `import { getPublisher } from '@putnami/events';
import { Created, received } from '../../../lib/src/events/created.on';
import { app } from './main';

const workload = app();
await workload.start();
try {
  await getPublisher(Created)({ value: 'from-library' });
  const startedAt = Date.now();
  while (received.length === 0 && Date.now() - startedAt < 10_000) await Bun.sleep(10);
  console.log(${JSON.stringify(REPORT_MARKER)} + JSON.stringify(received));
} finally {
  await workload.stop();
}
`;

afterAll(() => {
  if (originalProjectRoot === undefined) delete process.env.PUTNAMI_PROJECT_ROOT;
  else process.env['PUTNAMI_PROJECT_ROOT'] = originalProjectRoot;
  for (const root of temporaryRoots.splice(0)) rmSync(root, { recursive: true, force: true });
});

function temporaryRoot(prefix: string): string {
  const root = realpathSync(mkdtempSync(join(tmpdir(), prefix)));
  temporaryRoots.push(root);
  return root;
}

describe('events() handler folder outside the project', () => {
  specTest(
    'a handler folder outside the project keeps its loader under .gen and its handlers are served',
    {
      feature: 'typescript/event-messaging',
      requirement: 'handler-loader-activation',
      check: 'a-handler-folder-outside-the-project-is-served-from-a-loader-under-gen',
    },
    async () => {
      // The workspace holds the project and a library beside it, each with its
      // own node_modules: a loader written anywhere but under the project
      // cannot resolve the framework.
      const workspaceRoot = temporaryRoot('putnami-events-external-scan-root-');
      const projectRoot = join(workspaceRoot, 'apps', 'app');
      const libraryRoot = join(workspaceRoot, 'lib');
      for (const root of [projectRoot, libraryRoot]) {
        mkdirSync(join(root, 'node_modules', '@putnami'), { recursive: true });
        symlinkSync(EVENTS_ROOT, join(root, 'node_modules', '@putnami', 'events'), 'dir');
        symlinkSync(APPLICATION_ROOT, join(root, 'node_modules', '@putnami', 'application'), 'dir');
      }
      mkdirSync(join(libraryRoot, 'src', 'events'), { recursive: true });
      writeFileSync(join(libraryRoot, 'src', 'index.ts'), LIBRARY);
      writeFileSync(join(libraryRoot, 'src', 'events', 'created.on.ts'), HANDLER);
      mkdirSync(join(projectRoot, 'src'), { recursive: true });
      const mainPath = join(projectRoot, 'src', 'main.ts');
      writeFileSync(mainPath, MAIN);
      writeFileSync(join(projectRoot, 'src', 'serve.ts'), SERVE);

      // The generate step, as `putnami build` and `putnami test` run it.
      process.env['PUTNAMI_PROJECT_ROOT'] = projectRoot;
      const { app } = (await import(mainPath)) as {
        app: () => { build(options?: object): Promise<GenerateResult> };
      };
      const result = await app().build({ publishCapabilityManifest: false, publishDesignGraph: false });

      // Outside the project: two levels up, then the library's path.
      const loader = join(projectRoot, '.gen', '@external', '2', 'lib', 'src', 'events', '.events-application.gen.ts');
      expect(result.exports?.['events-loader']).toBe(loader);
      expect(existsSync(loader)).toBe(true);
      // Nothing generated leaves the project's .gen: the folder the old path
      // climbed to does not exist, and the loader imports the handler relatively.
      expect(existsSync(join(workspaceRoot, 'apps', 'lib'))).toBe(false);
      const handlerFile = join(libraryRoot, 'src', 'events', 'created.on');
      expect(readFileSync(loader, 'utf8')).toContain(`from '${relative(dirname(loader), handlerFile)}'`);

      // Served from the generated loader in a fresh process, as a start serves it.
      const child = Bun.spawn([process.execPath, join(projectRoot, 'src', 'serve.ts')], {
        cwd: projectRoot,
        env: { ...process.env, PWD: projectRoot, PUTNAMI_PROJECT_ROOT: projectRoot },
        stdout: 'pipe',
        stderr: 'pipe',
      });
      const [stdout, stderr, exitCode] = await Promise.all([
        new Response(child.stdout).text(),
        new Response(child.stderr).text(),
        child.exited,
      ]);
      expect({ exitCode, stderr: stderr.slice(-4000) }).toMatchObject({ exitCode: 0 });
      const line = stdout.split('\n').find((candidate) => candidate.startsWith(REPORT_MARKER));
      expect(line && JSON.parse(line.slice(REPORT_MARKER.length))).toEqual(['from-library']);
    },
    TIMEOUT_MS,
  );
});
