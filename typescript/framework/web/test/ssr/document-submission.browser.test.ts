/**
 * A form posted without JavaScript, in a real browser that runs no script: it
 * submits an invalid form and sees the action's message on the page, with the
 * value it typed.
 *
 * It needs a Chromium: `PUTNAMI_TEST_CHROME`, Playwright's, or one on the
 * PATH. A host without one, such as the CI image, skips it, never passes it.
 * It is not one of the requirement's checks, since CI cannot run it: the
 * headless checks of `document-submission.test.ts` prove the requirement
 * everywhere, and a local gate on a host with a Chromium runs this test too.
 */
import { afterAll, describe, expect, setDefaultTimeout, test } from 'bun:test';
import { application, HttpPlugin, json } from '@putnami/application';
import { existsSync, mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import React from 'react';
import { CsrfInput } from '../../src/client/form/csrf-input';
import { useActionData } from '../../src/client/hooks/use-action-data.hook';
import { action as actionBuilder } from '../../src/ssr/action';
import { ReactApplication } from '../../src/ssr/react-application';
import { createMockReactConfig } from '../fixtures/route.fixtures';

setDefaultTimeout(120_000);

const WAIT_MS = 30_000;

/** A Chromium: `PUTNAMI_TEST_CHROME`, the one Playwright installs, or one on the PATH. */
const CHROME = [
  process.env['PUTNAMI_TEST_CHROME'],
  '/opt/pw-browsers/chromium',
  ...['chromium', 'chromium-browser', 'google-chrome', 'google-chrome-stable', 'chrome'].map((name) => Bun.which(name)),
].find((path): path is string => !!path && existsSync(path));

const roots: string[] = [];
afterAll(() => {
  for (const root of roots.splice(0)) rmSync(root, { recursive: true, force: true });
});

function NewTaskPage() {
  const result = useActionData<{ title?: string; error?: string }>();
  return React.createElement(
    'form',
    { method: 'post' },
    React.createElement(CsrfInput),
    React.createElement('input', {
      id: 'title',
      name: 'title',
      defaultValue: (result as { title?: string } | undefined)?.title ?? '',
    }),
    result && !result.ok ? React.createElement('p', { id: 'error' }, result.error) : null,
    React.createElement('button', { id: 'save', type: 'submit' }, 'Save'),
  );
}

/** One page of a headless Chromium that runs no page script, driven over the DevTools protocol. */
async function openBrowser(chrome: string) {
  const profile = mkdtempSync(join(tmpdir(), 'putnami-web-nojs-chrome-'));
  roots.push(profile);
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
  const target = (await (await fetch(`http://${endpoint}/json/new?about:blank`, { method: 'PUT' })).json()) as {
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
    const reply = JSON.parse(String(message.data)) as { id?: number; result?: unknown };
    if (reply.id !== undefined) pending.get(reply.id)?.(reply.result);
  };
  const send = (method: string, params: Record<string, unknown> = {}): Promise<unknown> =>
    new Promise((done) => {
      const call = ++id;
      pending.set(call, done);
      socket.send(JSON.stringify({ id: call, method, params }));
    });
  const evaluate = async (expression: string): Promise<unknown> =>
    ((await send('Runtime.evaluate', { expression, returnByValue: true })) as { result?: { value?: unknown } })?.result
      ?.value;
  return {
    send,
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
    },
  };
}

describe('a form posted from a browser without JavaScript', () => {
  // Without a Chromium the test is skipped, never passed.
  const run = CHROME ? test : test.skip;
  run("shows the action's message and the typed value on the page", async () => {
    const packageRoot = resolve(import.meta.dir, '..', '..');
    process.env['PUTNAMI_WORKSPACE_ROOT'] = resolve(packageRoot, '..', '..', '..');
    process.env['PUTNAMI_PROJECT_ROOT'] = packageRoot;
    const root = new HttpPlugin({ port: 0, secure: false, csrf: true });
    const react = new ReactApplication(createMockReactConfig({}), new HttpPlugin());
    react.reactPage('/tasks/new', {
      page: { default: NewTaskPage },
      action: {
        action: actionBuilder(async (ctx) => {
          const title = String((await ctx.req.formData()).get('title') ?? '');
          return json({ title, error: 'Title is required.' }, { status: 422 });
        }),
      },
    });
    root.merge(react.getHttpPlugin());
    const app = application().use(root);
    await app.start();
    const page = await openBrowser(CHROME as string);
    try {
      // The page runs no script: the browser submits the form itself.
      await page.send('Emulation.setScriptExecutionDisabled', { value: true });
      await page.send('Page.navigate', { url: `http://localhost:${root.getServer()?.port}/tasks/new` });
      await page.waitFor("document.querySelector('#save') !== null", true, 'the form');
      await page.evaluate("document.querySelector('#title').value = '   '; document.querySelector('#save').click()");
      await page.waitFor("document.querySelector('#error')?.textContent", 'Title is required.', 'the message');
      expect(await page.evaluate("document.querySelector('#title').value")).toBe('   ');
      expect(await page.evaluate('document.contentType')).toBe('text/html');
    } finally {
      await page.close();
      await app.stop();
    }
  });
});
