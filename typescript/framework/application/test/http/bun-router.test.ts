import { afterAll, beforeAll, describe, expect, it } from 'bun:test';
import type { Server } from 'bun';
import { paramsAgree } from '../../src/http/native-endpoints';

/**
 * The request targets Bun's own router hands to a route. A compiled route
 * trusts them: a static route reads no URL, a param route takes Bun's params.
 * A Bun release that changes one of these answers fails here first.
 */
describe("Bun's router", () => {
  let server: Server<undefined>;

  beforeAll(() => {
    server = Bun.serve({
      port: 0,
      routes: {
        '/health': { GET: () => new Response('static') },
        '/tasks/:id': { GET: (req) => new Response(`param ${JSON.stringify(req.params)}`) },
        '/files/*': { GET: (req) => new Response(`rest ${new URL(req.url).pathname}`) },
      },
      fetch: () => new Response('fetch'),
    });
  });

  afterAll(() => server.stop(true));

  /** Sends `target` as written on the request line, and answers the body. */
  async function send(target: string): Promise<string> {
    const { promise, resolve } = Promise.withResolvers<string>();
    let received = '';
    const socket = await Bun.connect({
      hostname: '127.0.0.1',
      port: server.port as number,
      socket: {
        data(_socket, data) {
          received += data.toString();
        },
        close() {
          resolve(received.slice(received.indexOf('\r\n\r\n') + 4));
        },
      },
    });
    socket.write(`GET ${target} HTTP/1.1\r\nHost: 127.0.0.1\r\nConnection: close\r\n\r\n`);
    return promise;
  }

  it('hands a static route only a target that spells it', async () => {
    const targets = ['/health', '/health?a=1', 'http://other.test/health'];
    expect(await Promise.all(targets.map(send))).toEqual(targets.map(() => 'static'));
  });

  it('sends every other spelling of a static route to fetch', async () => {
    const targets = [
      '//health',
      '/./health',
      '/x/../health',
      '/h%65alth',
      '/health/',
      '/HEALTH',
      '/health\\',
      '/%2Fhealth',
      '/health%2F',
      '/health;x',
      '/health#x',
    ];
    const answers = await Promise.all(targets.map(async (target) => `${target} ${await send(target)}`));
    expect(answers).toEqual(targets.map((target) => `${target} fetch`));
  });

  /** The id Bun hands the param route for `target`, or `fetch`. */
  async function idOf(target: string): Promise<string> {
    const body = await send(target);
    return body.startsWith('param ') ? (JSON.parse(body.slice(6)) as { id: string }).id : body;
  }

  it('hands a param route its param decoded, as the JS router decodes it', async () => {
    const cases: [string, string][] = [
      ['/tasks/1', '1'],
      ['/tasks/%41', 'A'],
      ['/tasks/a%2Fb', 'a/b'],
      ['/tasks/a%3Fb', 'a?b'],
      ['/tasks/a"b', 'a"b'],
      ['/tasks/é', 'é'],
      ['/tasks/a%2e%2e', 'a..'],
      ['/tasks/1;x', '1;x'],
      ['/tasks/%ZZ', '%ZZ'],
    ];
    const ids = await Promise.all(cases.map(([target]) => idOf(target)));
    expect(ids).toEqual(cases.map(([, id]) => id));
    for (const id of ids) expect(paramsAgree({ id }, ['id'])).toBe(true);
  });

  it('hands a param route the params the URL reads another way, which paramsAgree refuses', async () => {
    const cases: [string, string][] = [
      ['/tasks/..', '..'],
      ['/tasks/%2e', '.'],
      ['/tasks/a\\b', 'a\\b'],
      ['/tasks/1#f', '1#f'],
      ['/tasks/%FF', '\uFFFD'],
      ['/tasks/%E9t%C3%A9', '\uFFFDt\u00E9'],
    ];
    const ids = await Promise.all(cases.map(([target]) => idOf(target)));
    expect(ids).toEqual(cases.map(([, id]) => id));
    for (const id of ids) expect(paramsAgree({ id }, ['id'])).toBe(false);
  });

  it('sends every other spelling of a param route to fetch', async () => {
    const targets = [
      '//tasks/1',
      '/./tasks/1',
      '/tasks/./1',
      '/x/../tasks/1',
      '/tasks/1/',
      '/tasks//1',
      '/tasks/',
      '/TASKS/1',
      '/%74asks/1',
      '/tasks%2F1',
      '/tasks\\1',
    ];
    const answers = await Promise.all(targets.map(async (target) => `${target} ${await idOf(target)}`));
    expect(answers).toEqual(targets.map((target) => `${target} fetch`));
  });

  it('hands a wildcard route targets the URL reads another way, and the URL as the JS router reads it', async () => {
    const cases: [string, string][] = [
      ['/files/a/b', 'rest /files/a/b'],
      ['/files/', 'rest /files/'],
      ['/files//a', 'rest /files//a'],
      ['/files/../x', 'rest /x'],
      ['/files/%2e%2e/x', 'rest /x'],
      ['/files/./a', 'rest /files/a'],
      ['/files/a\\b', 'rest /files/a/b'],
      ['/files', 'fetch'],
    ];
    const answers = await Promise.all(cases.map(([target]) => send(target)));
    expect(answers).toEqual(cases.map(([, answer]) => answer));
  });
});
