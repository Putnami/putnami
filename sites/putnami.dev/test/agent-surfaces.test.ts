import { afterAll, beforeAll, describe, expect, it } from 'bun:test';
import { cpSync, mkdirSync } from 'node:fs';
import { type Application, ApiPlugin, application, HttpPlugin, http } from '@putnami/application';
import { specTest } from '@putnami/spectest';
import { fileExists, joinPath } from '@putnami/utils';
import docMarkdown from '../src/api/doc-markdown/get';
import llmsFullTxt from '../src/api/llms-full.txt/get';
import llmsTxt from '../src/api/llms.txt/get';

/**
 * The agent-facing surfaces: a machine-readable `/llms.txt` index, the
 * `/llms-full.txt` TypeScript full text, and the `/doc-markdown` raw-source
 * endpoint behind "Copy as Markdown". All resolve against the generated docs
 * tree, so the suite seeds `.gen/public/docs` the way the integration suite
 * does when the build hasn't populated it, the TypeScript section included.
 */
/**
 * The largest `/llms-full.txt` body, in bytes. The full text is the costliest
 * read the site offers an agent, so growing past this bound is a decision made
 * here, not a side effect of a new page.
 */
const LLMS_FULL_MAX_BYTES = 512_000;

describe('putnami.dev agent surfaces', () => {
  let app: Application;
  let baseUrl: string;

  beforeAll(async () => {
    const projectRoot = joinPath(import.meta.dir, '..');
    const generatedDocsDir = joinPath(projectRoot, '.gen', 'public', 'docs');
    if (!fileExists(generatedDocsDir)) {
      mkdirSync(generatedDocsDir, { recursive: true });
      cpSync(joinPath(projectRoot, 'doc'), generatedDocsDir, { recursive: true });
    }
    const typescriptDocsDir = joinPath(generatedDocsDir, '09-frameworks', '01-typescript');
    if (!fileExists(typescriptDocsDir)) {
      mkdirSync(typescriptDocsDir, { recursive: true });
      cpSync(joinPath(projectRoot, '..', '..', 'typescript', 'doc', 'framework'), typescriptDocsDir, {
        recursive: true,
      });
    }
    // A section whose folder name holds `&`, as the tooling section's does.
    const toolingDocsDir = joinPath(generatedDocsDir, '08-tooling-&-workspace');
    if (!fileExists(toolingDocsDir)) {
      mkdirSync(toolingDocsDir, { recursive: true });
      cpSync(joinPath(projectRoot, '..', '..', 'tooling', 'doc'), toolingDocsDir, { recursive: true });
    }

    const apiPlugin = new ApiPlugin({ autoScan: false });
    apiPlugin.register('/llms.txt', { default: llmsTxt }, 'GET');
    apiPlugin.register('/llms-full.txt', { default: llmsFullTxt }, 'GET');
    apiPlugin.register('/doc-markdown', { default: docMarkdown }, 'GET');

    app = application()
      .use(http({ port: 0 }))
      .use(apiPlugin);
    // A test-local Application must never publish a capability manifest: the
    // producer writes .gen/schema/capabilities.json, which the scheduler's
    // generate step owns. Publishing here overwrote the site's manifest with
    // this two-plugin app's, erasing the schemas and the domainAccess evidence
    // rows the build had just emitted.
    await app.build({ publishCapabilityManifest: false });
    await app.start();

    baseUrl = `http://localhost:${app.getPlugin(HttpPlugin).getServer()?.port ?? 3001}`;
  });

  afterAll(async () => {
    await app.stop();
  });

  it('serves /llms.txt as a markdown index of the docs tree', async () => {
    const res = await fetch(`${baseUrl}/llms.txt`);
    expect(res.status).toBe(200);
    expect(res.headers.get('content-type')).toContain('text/plain');

    const body = await res.text();
    expect(body).toContain('# Putnami');
    expect(body).toContain('## Start');
    expect(body).toContain('https://putnami.dev/doc-markdown?path=%2Fdocs%2Fgetting-started');
    expect(body).toMatch(
      /https:\/\/putnami\.dev\/llms-full\.txt\): every page in one file \(\d+ KB, about \d+k tokens\)/,
    );
  });

  it('serves a doc page as raw source markdown', async () => {
    const res = await fetch(`${baseUrl}/doc-markdown?path=/docs/getting-started`);
    expect(res.status).toBe(200);
    expect(res.headers.get('content-type')).toContain('markdown');

    const body = await res.text();
    expect(body.length).toBeGreaterThan(0);
    expect(body).toContain('#');
  });

  specTest(
    'indexes the same generated documentation route the raw-markdown endpoint serves',
    {
      feature: 'putnami-dev/public-documentation',
      requirement: 'agent-surfaces-track-the-docs-tree',
      check: 'index-and-raw-markdown-share-a-doc-route',
    },
    async () => {
      const index = await fetch(`${baseUrl}/llms.txt`);
      expect(index.status).toBe(200);
      expect(await index.text()).toContain('https://putnami.dev/doc-markdown?path=%2Fdocs%2Fgetting-started');

      const source = await fetch(`${baseUrl}/doc-markdown?path=/docs/getting-started`);
      expect(source.status).toBe(200);
      expect(source.headers.get('content-type')).toContain('markdown');
      expect((await source.text()).length).toBeGreaterThan(0);
    },
  );

  specTest(
    'links every indexed page to the raw Markdown the endpoint serves',
    {
      feature: 'putnami-dev/public-documentation',
      requirement: 'agent-surfaces-track-the-docs-tree',
      check: 'index-links-each-page-as-raw-markdown',
    },
    async () => {
      const body = await (await fetch(`${baseUrl}/llms.txt`)).text();
      const links = [...body.matchAll(/\]\((https:\/\/putnami\.dev[^)]*)\)/g)].map((match) => match[1]);
      const pageLinks = links.filter((link) => link.startsWith('https://putnami.dev/doc-markdown?path=%2Fdocs%2F'));
      expect(pageLinks.length).toBeGreaterThan(10);
      expect(pageLinks.some((link) => decodeURIComponent(link).includes('&'))).toBe(true);
      expect(links.filter((link) => link.startsWith('https://putnami.dev/docs/'))).toEqual([]);
      const responses = await Promise.all(
        pageLinks.map(async (link) => ({
          link,
          res: await fetch(`${baseUrl}${link.slice('https://putnami.dev'.length)}`),
        })),
      );
      expect(responses.filter(({ res }) => res.status !== 200).map(({ link }) => link)).toEqual([]);
      for (const { res } of responses) {
        expect(res.headers.get('content-type')).toContain('markdown');
      }
    },
  );

  specTest(
    'serves the TypeScript framework section as one Markdown file in navigation order',
    {
      feature: 'putnami-dev/public-documentation',
      requirement: 'typescript-docs-in-one-file',
      check: 'full-text-carries-every-typescript-page-in-nav-order',
    },
    async () => {
      const res = await fetch(`${baseUrl}/llms-full.txt`);
      expect(res.status).toBe(200);
      expect(res.headers.get('content-type')).toContain('text/plain');
      const body = await res.text();
      expect(body.startsWith('# Putnami TypeScript framework\n')).toBe(true);
      expect(Buffer.byteLength(body, 'utf8')).toBeLessThanOrEqual(LLMS_FULL_MAX_BYTES);

      const index = await (await fetch(`${baseUrl}/llms.txt`)).text();
      const inSection = (path: string) =>
        path === '/docs/frameworks/typescript' || path.startsWith('/docs/frameworks/typescript/');
      const indexed = [...index.matchAll(/\(https:\/\/putnami\.dev\/doc-markdown\?path=([^)]*)\)/g)]
        .map((match) => decodeURIComponent(match[1]))
        .filter(inSection);
      const sources = [...body.matchAll(/^Source: https:\/\/putnami\.dev\/doc-markdown\?path=(.+)$/gm)].map((match) =>
        decodeURIComponent(match[1]),
      );
      expect(sources.length).toBeGreaterThan(10);
      expect(sources).toEqual(indexed);
      expect(sources.every(inSection)).toBe(true);

      const page = sources[1];
      const markdown = await (await fetch(`${baseUrl}/doc-markdown?path=${encodeURIComponent(page)}`)).text();
      expect(body).toContain(markdown.trimEnd());
    },
  );

  specTest(
    'publishes the complete Python boundary in the machine-readable documentation index',
    {
      feature: 'putnami-dev/public-documentation',
      requirement: 'python-is-marked-experimental',
      check: 'llms-index-publishes-full-python-boundary',
    },
    async () => {
      const response = await fetch(`${baseUrl}/llms.txt`);
      expect(response.status).toBe(200);
      const body = await response.text();

      expect(body).toContain('Python is experimental');
      expect(body).toContain('requires explicit opt-in');
      expect(body).toContain('is never enabled by default');
      expect(body).toContain('carries no Go or TypeScript parity promise');
    },
  );

  it('accepts a path without the /docs prefix', async () => {
    const res = await fetch(`${baseUrl}/doc-markdown?path=getting-started`);
    expect(res.status).toBe(200);
  });

  it('returns 404 for an unknown doc-markdown path', async () => {
    const res = await fetch(`${baseUrl}/doc-markdown?path=/docs/definitely-not-real`);
    expect(res.status).toBe(404);
  });
});
