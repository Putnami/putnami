import { describe, expect } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { clientWorkerCommand } from '../../src/ssr/generator/build';

describe('clientWorkerCommand', () => {
  specTest(
    'runs the client build worker with the Bun that runs the build, whatever BUN_PATH names',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'the-client-build-runs-the-current-bun',
      check: 'the-client-build-spawns-process-execpath',
    },
    () => {
      const previous = process.env['BUN_PATH'];
      process.env['BUN_PATH'] = '/opt/other/bun';
      try {
        expect(clientWorkerCommand('/w/client-build-worker.ts', '/r/request.json')).toEqual([
          process.execPath,
          '/w/client-build-worker.ts',
          '/r/request.json',
        ]);
      } finally {
        if (previous === undefined) delete process.env['BUN_PATH'];
        else process.env['BUN_PATH'] = previous;
      }
    },
  );
});
