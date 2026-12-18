/**
 * Writes one session cookie from the config of the project the process runs
 * in, and prints its `name=value` pair, or the error the first cookie access
 * throws. With a YAML file as its argument, it first registers that file as
 * the embedded `conf/.env.yaml`, as a compiled executable does.
 */
import { readFileSync } from 'node:fs';
import { registerEmbeddedConfig, runInContext } from '@putnami/runtime';
import type { HttpRequestContext } from '../../../src/http';
import { HttpResponse } from '../../../src/http';
import { cookies } from '../../../src/session/cookies';

const embedded = process.argv[2];
if (embedded) registerEmbeddedConfig({ base: readFileSync(embedded, 'utf8') });

const req = new Request('https://app.example.com/profile');
const context = {
  req,
  headers: req.headers,
  url: req.url,
  method: 'GET',
  secured: () => true,
  host: () => 'app.example.com',
  domain: () => 'app.example.com',
  path: () => '/profile',
} as unknown as HttpRequestContext;

try {
  const pair = runInContext(context, () => {
    cookies().set('session', 'signed-in');
    const callbacks = ((context as unknown as Record<string, unknown>)['__callbacks'] ?? []) as ((
      response: HttpResponse,
    ) => HttpResponse)[];
    const response = callbacks.reduce((each, callback) => callback(each), new HttpResponse('ok'));
    return (response.getHeaders('Set-Cookie')[0] ?? '').split(';')[0];
  });
  process.stdout.write(`cookie ${pair}`);
} catch (error) {
  process.stdout.write(`error ${error instanceof Error ? error.message : String(error)}`);
}
