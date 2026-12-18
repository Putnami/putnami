/**
 * A form posted without JavaScript, end to end on a real server: the action
 * route renders the page with the action's data when the browser asks for
 * HTML, and keeps answering data to the client action and to JSON clients.
 */
import { afterAll, beforeAll, describe, expect, it } from 'bun:test';
import { brotliDecompressSync } from 'node:zlib';
import { application, type FormBody, HttpPlugin, json, redirect } from '@putnami/application';
import { createTestApp, type TestApp } from '@putnami/application/testing';
import { specTest } from '@putnami/runtime/spectest';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import React from 'react';
import { CsrfInput } from '../../src/client/form/csrf-input';
import { useActionData } from '../../src/client/hooks/use-action-data.hook';
import { useLoaderData } from '../../src/client/hooks/use-loader.hook';
import {
  ACTION_REQUEST_HEADER,
  CLIENT_REDIRECT_HEADER,
  CLIENT_REDIRECT_STATUS_HEADER,
} from '../../src/shared/client-redirect';
import { action as actionBuilder, invalid } from '../../src/ssr/action';
import { asksForHtml } from '../../src/ssr/document-submission';
import { loader as loaderBuilder } from '../../src/ssr/loader';
import { ReactApplication } from '../../src/ssr/react-application';
import { createMockReactConfig } from '../fixtures/route.fixtures';

const spec = (check: string) => ({
  feature: 'typescript/web-application-delivery',
  requirement: 'document-submission',
  check,
});

const BROWSER_ACCEPT = 'text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8';

type Created = { title: string; created: string };
type TitleError = { title: string; error: string };

let actionRuns = 0;
let testApp: TestApp | undefined;
let base = '';

function TaskPage() {
  const result = useActionData<Created, TitleError>();
  const tasks = useLoaderData<{ count: number }>();
  return React.createElement(
    'main',
    null,
    React.createElement('p', { id: 'count' }, `tasks: ${tasks.count}`),
    result && !result.ok ? React.createElement('p', { id: 'error' }, result.error) : null,
    result?.ok ? React.createElement('p', { id: 'created' }, result.created) : null,
    React.createElement(
      'form',
      { method: 'post' },
      React.createElement(CsrfInput),
      React.createElement('input', {
        name: 'title',
        defaultValue: result?.title ?? '',
      }),
    ),
  );
}

/** A form whose tags are one input each, all named `tag`. */
function TagsPage() {
  return React.createElement(
    'form',
    { method: 'post' },
    React.createElement(CsrfInput),
    React.createElement('input', { name: 'tag', defaultValue: 'a' }),
    React.createElement('input', { name: 'tag', defaultValue: 'b' }),
  );
}

beforeAll(async () => {
  const packageRoot = resolve(import.meta.dir, '..', '..');
  process.env['PUTNAMI_WORKSPACE_ROOT'] = resolve(packageRoot, '..', '..', '..');
  process.env['PUTNAMI_PROJECT_ROOT'] = packageRoot;
  const root = new HttpPlugin({ port: 0, secure: false, csrf: true });
  const react = new ReactApplication(createMockReactConfig({}), new HttpPlugin());
  react.reactPage('/tasks/new', {
    page: { default: TaskPage },
    loader: { loader: loaderBuilder(() => ({ count: 3 })) },
    action: {
      action: actionBuilder(async (ctx) => {
        actionRuns++;
        const form = await ctx.req.formData();
        const title = String(form.get('title') ?? '');
        if (title === 'go') return redirect('/tasks', 303);
        if (title === 'ok') return { title, created: 'Created.' };
        const signIn = () =>
          new Response(null, {
            status: 303,
            headers: [
              ['Location', '/'],
              ['Set-Cookie', 'session=abc; Path=/; HttpOnly'],
              ['Set-Cookie', 'theme=dark; Path=/'],
            ],
          });
        if (title === 'web-redirect') return signIn();
        if (title === 'web-redirect-thrown') throw signIn();
        if (title === 'web-json') {
          return new Response(JSON.stringify({ title, error: 'Taken.' }), {
            status: 409,
            headers: { 'Content-Type': 'application/json', 'Set-Cookie': 'tried=1; Path=/' },
          });
        }
        if (title === 'web-text') return new Response('plain', { headers: { 'Content-Type': 'text/plain' } });
        if (title === 'web-text-thrown')
          throw new Response('refused', { status: 403, headers: { 'Content-Type': 'text/plain' } });
        if (title === 'cookie') {
          return json({ title, error: 'Try again.' }, { status: 409, headers: { 'Set-Cookie': 'tried=1; Path=/' } });
        }
        return invalid({ title, error: 'Title is required.' });
      }),
    },
  });
  react.reactPage('/posts/new', {
    page: { default: TagsPage },
    action: {
      // A schemaless action reads its form as sent: a repeated input, every value.
      action: actionBuilder(async (ctx) => ({ tags: (await ctx.body<FormBody>())?.['tag'] ?? null })),
    },
  });
  react.reactPage('/labels/new', {
    page: { default: TagsPage },
    action: {
      action: actionBuilder()
        .body({ tag: String })
        .handle(async (ctx) => ({ tag: (await ctx.body()).tag })),
    },
  });
  root.merge(react.getHttpPlugin());
  // createTestApp builds the application, and the build writes a `./serve`
  // export into the package.json of the project root: this package's own.
  // Build against an empty project root, as the analytics tests do.
  const emptyRoot = mkdtempSync(join(tmpdir(), 'putnami-web-submission-'));
  process.env['PUTNAMI_PROJECT_ROOT'] = emptyRoot;
  try {
    testApp = await createTestApp({ app: application().use(root), generate: false });
  } finally {
    process.env['PUTNAMI_PROJECT_ROOT'] = packageRoot;
    rmSync(emptyRoot, { recursive: true, force: true });
  }
  base = testApp.baseUrl;
});

afterAll(async () => {
  await testApp?.stop();
});

/** A page GET, for the CSRF cookie and the hidden field it renders. */
async function csrf(): Promise<{ cookie: string; token: string }> {
  const response = await fetch(`${base}/tasks/new`, { headers: { Accept: BROWSER_ACCEPT } });
  const cookie = /(_csrf=[^;]+)/.exec(response.headers.getSetCookie().join('\n'))?.[1] ?? '';
  const token = /name="_csrf" value="([^"]+)"/.exec(await response.text())?.[1] ?? '';
  expect(token).not.toBe('');
  return { cookie, token };
}

async function submit(title: string, headers: Record<string, string>): Promise<Response> {
  const { cookie, token } = await csrf();
  const body = new URLSearchParams({ _csrf: token, title });
  actionRuns = 0;
  return fetch(`${base}/tasks/new`, {
    method: 'POST',
    redirect: 'manual',
    headers: { 'Content-Type': 'application/x-www-form-urlencoded', Cookie: cookie, ...headers },
    body,
  });
}

/** The hydration data the document carries. */
function hydration(html: string): { actionData: Record<string, unknown> | null } {
  const raw = /window\.__staticRouterHydrationData = (.*?);<\/script>/s.exec(html)?.[1];
  expect(raw).toBeDefined();
  return JSON.parse(raw as string);
}

describe('a form posted without JavaScript', () => {
  specTest(
    "answers the page with the action's data, the typed value and the action's status",
    spec('a-document-submission-renders-the-page-with-the-action-data-and-status'),
    async () => {
      const response = await submit('   ', { Accept: BROWSER_ACCEPT });
      const html = await response.text();

      expect(response.status).toBe(422);
      expect(response.headers.get('Content-Type')).toContain('text/html');
      expect(html).toContain('<p id="error">Title is required.</p>');
      expect(html).toContain('name="title" value="   "');
      expect(html).toContain('tasks: 3');
      const [, routeData] = Object.entries(hydration(html).actionData ?? {})[0] ?? [];
      expect(routeData).toEqual({ status: 422, ok: false, title: '   ', error: 'Title is required.' });
    },
  );

  it('answers the page compressed for a browser that accepts Brotli', async () => {
    const { cookie, token } = await csrf();
    const response = await fetch(`${base}/tasks/new`, {
      method: 'POST',
      redirect: 'manual',
      decompress: false,
      headers: {
        'Content-Type': 'application/x-www-form-urlencoded',
        Cookie: cookie,
        Accept: BROWSER_ACCEPT,
        'Accept-Encoding': 'gzip, deflate, br, zstd',
      },
      body: new URLSearchParams({ _csrf: token, title: '   ' }),
    });
    expect(response.status).toBe(422);
    expect(response.headers.get('Content-Encoding')).toBe('br');
    const html = brotliDecompressSync(new Uint8Array(await response.arrayBuffer())).toString();
    expect(html).toContain('<p id="error">Title is required.</p>');
  });

  it('answers 200 for data the action returns as a plain object', async () => {
    const response = await submit('ok', { Accept: BROWSER_ACCEPT });
    const html = await response.text();

    expect(response.status).toBe(200);
    expect(html).toContain('<p id="created">Created.</p>');
  });

  it("keeps a JSON response's headers on the page", async () => {
    const response = await submit('cookie', { Accept: BROWSER_ACCEPT });

    expect(response.status).toBe(409);
    expect(response.headers.get('Content-Type')).toContain('text/html');
    expect(response.headers.getSetCookie().some((value) => value.startsWith('tried=1'))).toBe(true);
    expect(await response.text()).toContain('<p id="error">Try again.</p>');
  });

  specTest('runs the action once', spec('a-document-submission-runs-the-action-once'), async () => {
    const response = await submit('   ', { Accept: BROWSER_ACCEPT });
    await response.text();

    expect(actionRuns).toBe(1);
  });

  specTest(
    'answers a redirect unchanged',
    spec('a-document-submission-that-redirects-answers-the-redirect'),
    async () => {
      const response = await submit('go', { Accept: BROWSER_ACCEPT });

      expect(response.status).toBe(303);
      expect(response.headers.get('Location')).toBe('/tasks');
      expect(actionRuns).toBe(1);
    },
  );
});

describe('a form submitted with the test app helper', () => {
  it("answers the page with the action's validation message and status, as a browser does", async () => {
    actionRuns = 0;
    const response = await testApp?.submitForm('/tasks/new', { title: '   ' });
    const html = (await response?.text()) ?? '';

    expect(response?.status).toBe(422);
    expect(response?.headers.get('Content-Type')).toContain('text/html');
    expect(html).toContain('<p id="error">Title is required.</p>');
    expect(actionRuns).toBe(1);
  });

  it('does not follow a redirect', async () => {
    const response = await testApp?.submitForm('/tasks/new', { title: 'go' });

    expect(response?.status).toBe(303);
    expect(response?.headers.get('Location')).toBe('/tasks');
  });

  it('answers JSON to a helper call that asks for it', async () => {
    const response = await testApp?.submitForm(
      '/tasks/new',
      { title: 'ok' },
      { headers: { Accept: 'application/json' } },
    );

    expect(response?.status).toBe(200);
    expect(response?.headers.get('Content-Type')).toContain('application/json');
    expect(await response?.json()).toEqual({ title: 'ok', created: 'Created.' });
  });

  specTest(
    'an action reads every value of a repeated input, urlencoded and multipart',
    spec('a-document-submission-keeps-every-value-of-a-repeated-input'),
    async () => {
      const json = { headers: { Accept: 'application/json' } };
      const urlencoded = await testApp?.submitForm('/posts/new', { tag: ['a', 'b'] }, json);
      expect(await urlencoded?.json()).toEqual({ tags: ['a', 'b'] });

      const form = new FormData();
      form.append('tag', 'a');
      form.append('tag', 'b');
      const multipart = await testApp?.submitForm('/posts/new', form, json);
      expect(await multipart?.json()).toEqual({ tags: ['a', 'b'] });
    },
  );

  it('refuses a repeated input on a single-value field of an action schema with 400', async () => {
    const json = { headers: { Accept: 'application/json' } };
    const repeated = await testApp?.submitForm('/labels/new', { tag: ['a', 'b'] }, json);
    expect(repeated?.status).toBe(400);
    expect(((await repeated?.json()) as { errors: unknown[] } | undefined)?.errors).toEqual([
      { field: 'body.tag', message: 'body.tag must be a single value' },
    ]);
    const one = await testApp?.submitForm('/labels/new', { tag: 'a' }, json);
    expect(await one?.json()).toEqual({ tag: 'a' });
  });

  it('posts a FormData as multipart', async () => {
    const form = new FormData();
    form.set('title', '   ');
    const response = await testApp?.submitForm('/tasks/new', form);

    expect(response?.status).toBe(422);
    expect(await response?.text()).toContain('<p id="error">Title is required.</p>');
  });
});

describe('a submission that asks for data', () => {
  specTest(
    'answers the data to the client action',
    spec('an-enhanced-submission-answers-the-action-data'),
    async () => {
      const response = await submit('   ', { Accept: BROWSER_ACCEPT, [ACTION_REQUEST_HEADER]: '1' });

      expect(response.status).toBe(422);
      expect(await response.json()).toEqual({ title: '   ', error: 'Title is required.' });
      expect(actionRuns).toBe(1);
    },
  );

  specTest(
    'answers JSON to a client that asks for it',
    spec('a-submission-that-asks-for-json-answers-json'),
    async () => {
      const response = await submit('ok', { Accept: 'application/json' });

      expect(response.status).toBe(200);
      expect(response.headers.get('Content-Type')).toContain('application/json');
      expect(await response.json()).toEqual({ title: 'ok', created: 'Created.' });
    },
  );

  it('reads which of HTML and JSON an Accept header asks for first', () => {
    expect(asksForHtml(BROWSER_ACCEPT)).toBe(true);
    expect(asksForHtml('application/xhtml+xml')).toBe(true);
    expect(asksForHtml('application/json, text/html')).toBe(false);
    expect(asksForHtml('*/*')).toBe(false);
    expect(asksForHtml(null)).toBe(false);
  });
});

describe('an action that answers a web Response', () => {
  const cookies = ['session=abc; Path=/; HttpOnly', 'theme=dark; Path=/'];

  for (const title of ['web-redirect', 'web-redirect-thrown']) {
    it(`answers ${title} to a form posted without JavaScript with the redirect and every cookie`, async () => {
      const response = await submit(title, { Accept: BROWSER_ACCEPT });

      expect(response.status).toBe(303);
      expect(response.headers.get('Location')).toBe('/');
      expect(response.headers.getSetCookie()).toEqual(cookies);
    });

    it(`answers ${title} to the client action with a redirect the router follows and every cookie`, async () => {
      const response = await submit(title, { [ACTION_REQUEST_HEADER]: '1' });

      expect(response.status).toBe(204);
      expect(response.headers.get(CLIENT_REDIRECT_HEADER)).toBe('/');
      expect(response.headers.get(CLIENT_REDIRECT_STATUS_HEADER)).toBe('303');
      expect(response.headers.getSetCookie()).toEqual(cookies);
    });
  }

  it('renders the page with the data of a JSON web Response, as json() does', async () => {
    const response = await submit('web-json', { Accept: BROWSER_ACCEPT });

    expect(response.status).toBe(409);
    expect(response.headers.get('Content-Type')).toContain('text/html');
    expect(response.headers.getSetCookie().some((value) => value.startsWith('tried=1'))).toBe(true);
    expect(await response.text()).toContain('<p id="error">Taken.</p>');
  });

  it('answers the client action the data of a JSON web Response', async () => {
    const response = await submit('web-json', { [ACTION_REQUEST_HEADER]: '1' });

    expect(response.status).toBe(409);
    expect(await response.json()).toEqual({ title: 'web-json', error: 'Taken.' });
  });

  for (const [title, status, body] of [
    ['web-text', 200, 'plain'],
    ['web-text-thrown', 403, 'refused'],
  ] as const) {
    it(`sends ${title}, a web Response that is no redirect, as is`, async () => {
      for (const headers of [{ Accept: BROWSER_ACCEPT }, { [ACTION_REQUEST_HEADER]: '1' }] as Record<
        string,
        string
      >[]) {
        const response = await submit(title, headers);

        expect(response.status).toBe(status);
        expect(response.headers.get('Content-Type')).toContain('text/plain');
        expect(await response.text()).toBe(body);
      }
    });
  }
});
