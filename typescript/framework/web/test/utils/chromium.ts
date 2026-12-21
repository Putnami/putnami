import { existsSync, mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

/**
 * A headless Chromium driven over the DevTools protocol, for the tests that
 * need a real browser. A host without a Chromium, such as the CI image, skips
 * those tests, never passes them.
 */

const WAIT_MS = 30_000;

/** A Chromium: `PUTNAMI_TEST_CHROME`, the one Playwright installs, or one on the PATH. */
export const CHROME = [
  process.env['PUTNAMI_TEST_CHROME'],
  '/opt/pw-browsers/chromium',
  ...['chromium', 'chromium-browser', 'google-chrome', 'google-chrome-stable', 'chrome'].map((name) => Bun.which(name)),
].find((path): path is string => !!path && existsSync(path));

/**
 * One page of a headless Chromium, driven over the DevTools protocol. An `initScript` runs in the
 * page before any script of its own, from the first document on.
 */
export async function openBrowser(chrome: string, url: string, options: { initScript?: string } = {}) {
  const profile = mkdtempSync(join(tmpdir(), 'putnami-web-chrome-'));
  const browser = Bun.spawn(
    [
      chrome,
      '--headless=new',
      '--no-sandbox',
      '--disable-gpu',
      `--user-data-dir=${profile}`,
      '--remote-debugging-port=0',
      'about:blank',
    ],
    { stdout: 'ignore', stderr: 'pipe' },
  );
  const reader = (browser.stderr as ReadableStream<Uint8Array>).getReader();
  const decoder = new TextDecoder();
  let output = '';
  let endpoint: string | undefined;
  const deadline = Date.now() + WAIT_MS;
  while (!endpoint && Date.now() < deadline) {
    const { done, value } = await reader.read();
    if (done) break;
    output += decoder.decode(value, { stream: true });
    endpoint = /DevTools listening on ws:\/\/([^/\s]+)\//.exec(output)?.[1];
  }
  if (!endpoint) throw new Error(`Chromium did not start:\n${output}`);
  void (async () => {
    while (!(await reader.read()).done) {
      // Drain what the browser prints.
    }
  })();
  const target = (await (
    await fetch(`http://${endpoint}/json/new?${encodeURIComponent(options.initScript ? 'about:blank' : url)}`, {
      method: 'PUT',
    })
  ).json()) as {
    webSocketDebuggerUrl: string;
  };
  const socket = new WebSocket(target.webSocketDebuggerUrl);
  await new Promise<void>((done, fail) => {
    socket.onopen = () => done();
    socket.onerror = () => fail(new Error('the DevTools socket did not open'));
  });
  let id = 0;
  const pending = new Map<number, (value: unknown) => void>();
  socket.onmessage = (message) => {
    const reply = JSON.parse(String(message.data)) as { id?: number; result?: { result?: { value?: unknown } } };
    if (reply.id !== undefined) pending.get(reply.id)?.(reply.result?.result?.value);
  };
  const send = (method: string, params: Record<string, unknown>): Promise<unknown> =>
    new Promise((done) => {
      const call = ++id;
      pending.set(call, done);
      socket.send(JSON.stringify({ id: call, method, params }));
    });
  const evaluate = (expression: string): Promise<unknown> =>
    send('Runtime.evaluate', { expression, returnByValue: true });
  if (options.initScript) {
    await send('Page.enable', {});
    await send('Page.addScriptToEvaluateOnNewDocument', { source: options.initScript });
    await send('Page.navigate', { url });
  }
  return {
    evaluate,
    async waitFor(expression: string, expected: unknown, what: string): Promise<void> {
      const until = Date.now() + WAIT_MS;
      let last: unknown;
      while (Date.now() < until) {
        last = await evaluate(expression);
        if (last === expected) return;
        await Bun.sleep(25);
      }
      throw new Error(`timed out waiting for ${what}: ${JSON.stringify(last)}`);
    },
    async close(): Promise<void> {
      socket.close();
      browser.kill();
      await browser.exited;
      rmSync(profile, { recursive: true, force: true });
    },
  };
}
