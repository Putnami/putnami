import { afterAll, beforeAll, describe, expect } from 'bun:test';
import { checks, type ServedApp, serveApp } from './harness';

describe('repaired greeting', () => {
  let served: ServedApp;
  beforeAll(async () => {
    served = await serveApp();
  });
  afterAll(async () => {
    await served.stop();
  });

  checks('server-repair-test', {
    'greets the world by default': async () => {
      const res = await served.fetch('/');
      expect(res.status).toBe(200);
      expect(await res.json()).toEqual({ message: 'Hello, World!' });
    },
    'greets a caller by the name it gives, as given': async () => {
      const res = await served.fetch('/?name=Ada%20Lovelace');
      expect(res.status).toBe(200);
      expect(await res.json()).toEqual({ message: 'Hello, Ada Lovelace!' });
    },
  });
});
