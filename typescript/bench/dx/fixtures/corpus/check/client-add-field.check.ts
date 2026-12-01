import { afterAll, beforeAll, describe, expect } from 'bun:test';
import { checks, type ServedApp, serveApp } from './harness';

describe('a response field through the generated client', () => {
  let served: ServedApp;
  beforeAll(async () => {
    served = await serveApp();
  });
  afterAll(async () => {
    await served.stop();
  });

  checks('client-add-field', {
    'answers the category of an item': async () => {
      const res = await served.fetch('/items/1');
      expect(res.status).toBe(200);
      expect(await res.json()).toEqual({ id: '1', name: 'Lamp', category: 'lighting' });
    },
    'labels an item with its category': async () => {
      const res = await served.fetch('/items/2/label');
      expect(res.status).toBe(200);
      expect(await res.json()).toEqual({ label: 'Chair (seating)' });
    },
    'publishes the category in the committed contract': async () => {
      const contract = (await Bun.file(`${import.meta.dir}/../../schema/openapi.json`).json()) as unknown;
      expect(JSON.stringify(contract)).toContain('"category"');
    },
    'keeps the greeting open': async () => {
      expect((await served.fetch('/')).status).toBe(200);
    },
  });
});
