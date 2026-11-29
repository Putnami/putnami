import { afterAll, beforeAll, describe, expect } from 'bun:test';
import { checks, type ServedApp, serveApp } from './harness';

const TOKENS = {
  'check-analyst': { sub: 'ada', roles: ['analyst'] },
  'check-viewer': { sub: 'bob', roles: ['viewer'] },
};

describe('secured reports', () => {
  let served: ServedApp;
  const previous = process.env['API_TOKENS'];
  beforeAll(async () => {
    process.env['API_TOKENS'] = JSON.stringify(TOKENS);
    served = await serveApp();
  });
  afterAll(async () => {
    await served.stop();
    if (previous === undefined) {
      delete process.env['API_TOKENS'];
    } else {
      process.env['API_TOKENS'] = previous;
    }
  });

  const get = (token?: string) =>
    served.fetch('/reports', token === undefined ? {} : { headers: { authorization: `Bearer ${token}` } });

  checks('server-secure-endpoint', {
    'refuses a request without a token with 401': async () => {
      expect((await get()).status).toBe(401);
    },
    'refuses an unknown token with 401': async () => {
      expect((await get('check-unknown')).status).toBe(401);
    },
    'refuses a token without the analyst role with 403': async () => {
      expect((await get('check-viewer')).status).toBe(403);
    },
    'serves an analyst with its subject': async () => {
      const res = await get('check-analyst');
      expect(res.status).toBe(200);
      expect(await res.json()).toEqual({ subject: 'ada', reports: [] });
    },
    'reads the tokens when a request arrives': async () => {
      process.env['API_TOKENS'] = JSON.stringify({ ...TOKENS, 'check-late': { sub: 'cy', roles: ['analyst'] } });
      const res = await get('check-late');
      expect(res.status).toBe(200);
      expect(await res.json()).toEqual({ subject: 'cy', reports: [] });
    },
    'keeps the greeting open': async () => {
      expect((await served.fetch('/')).status).toBe(200);
    },
  });
});
