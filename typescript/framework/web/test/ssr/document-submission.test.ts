/**
 * A form posted without JavaScript, end to end on a real server: the action
 * route renders the page with the action's data when the browser asks for
 * HTML, and keeps answering data to the client action and to JSON clients.
 */
import { afterAll, beforeAll, describe, expect, it } from 'bun:test';
import { application, HttpPlugin, json, redirect } from '@putnami/application';
import { specTest } from '@putnami/runtime/spectest';
import { resolve } from 'node:path';
import React from 'react';
import { CsrfInput } from '../../src/client/form/csrf-input';
import { useActionData } from '../../src/client/hooks/use-action-data.hook';
import { useLoaderData } from '../../src/client/hooks/use-loader.hook';
import { ACTION_REQUEST_HEADER } from '../../src/shared/client-redirect';
import { action as actionBuilder } from '../../src/ssr/action';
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

type TaskResult = { title?: string; error?: string; created?: string };

let actionRuns = 0;
let server: { stop: () => Promise<void> } | undefined;
let base = '';

function TaskPage() {
  const result = useActionData<TaskResult>();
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
        defaultValue: (result as { title?: string } | undefined)?.title ?? '',
      }),
    ),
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
        if (title === 'cookie') {
          return json({ title, error: 'Try again.' }, { status: 409, headers: { 'Set-Cookie': 'tried=1; Path=/' } });
        }
        return json({ title, error: 'Title is required.' }, { status: 422 });
      }),
    },
  });
  root.merge(react.getHttpPlugin());
  const app = application().use(root);
  await app.start();
  base = `http://localhost:${root.getServer()?.port}`;
  server = { stop: () => app.stop() };
});

afterAll(async () => {
  await server?.stop();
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
