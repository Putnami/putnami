import { loader } from '@putnami/web';
import type { TocItem } from '@putnami/ui';
import { fileExists, joinPath } from '@putnami/utils';
import type { Tokens } from 'marked';
import { marked } from 'marked';
import { resolveDocsPath } from '../../../lib/docs/moved-pages';
import type { DocsCrumb } from '../../../lib/docs/navigation';
import { docsBreadcrumbs, getDocsRoot, resolveContentPath } from '../../../lib/docs/navigation.server';
import { extractToc } from '../../../lib/docs-loader';
import { type SupportStatus, statusOf } from '../../../lib/support/catalog';
import { bundledSupportCatalog } from '../../../lib/support/catalog.bundled';
import {
  isLabsPath,
  LABS_PATH,
  labsIndexStatuses,
  labsSubjectFor,
  resolveMovedToLabs,
} from '../../../lib/support/labs';
import { renderMarkdown } from '../../../lib/markdown';
import { MARKED_OPTIONS, toPlainText } from '../../../lib/markdown-utils';

interface PrerenderedDoc {
  html: string;
  toc: TocItem[];
}

async function loadPrerendered(filePath: string): Promise<PrerenderedDoc | undefined> {
  const cachePath = `${filePath}.rendered.json`;
  if (!fileExists(cachePath)) return undefined;
  return JSON.parse(await Bun.file(cachePath).text()) as PrerenderedDoc;
}

/** The status a Labs page carries, read from the reviewed catalog. */
export interface LabsBanner {
  /** The extension whose status the page carries; absent on a page that spans several. */
  extension?: string;
  /** Absent when the catalog does not classify the extension. */
  status?: SupportStatus;
}

export interface DocLoaderData {
  html: string;
  toc: TocItem[];
  path: string[];
  /** From `/docs` down to this page, named like the sidebar names each step. */
  crumbs: DocsCrumb[];
  title: string;
  description: string;
  /** Present on every Labs page, and only there. */
  labs?: LabsBanner;
  /** On the Labs index only: the catalog status of each extension it names. */
  labsIndex?: Record<string, SupportStatus>;
}

/**
 * The banner of a Labs page. Every status comes from the catalog compiled into
 * the server, never from the page's prose, so a status change shows on the
 * next build without an edit to any page.
 */
function labsBanner(urlPath: string): LabsBanner | undefined {
  if (!isLabsPath(urlPath)) return undefined;
  const subject = labsSubjectFor(urlPath);
  if (!subject) return {};
  return { extension: subject.id, status: statusOf(bundledSupportCatalog(), subject) };
}

function resolveLegacyDocsRedirect(urlPath: string): string | undefined {
  const labs = resolveMovedToLabs(urlPath);
  if (labs) {
    return labs;
  }

  if (urlPath === 'framework') {
    return '/docs/frameworks/typescript';
  }

  if (!urlPath.startsWith('framework/')) {
    return undefined;
  }

  const legacySectionPath = urlPath.slice('framework/'.length);
  if (legacySectionPath === '' || legacySectionPath === 'index') {
    return '/docs/frameworks/typescript';
  }

  if (legacySectionPath === 'go-framework') {
    // Go framework docs are published under /docs/frameworks/go — a redirect to
    // /docs/go/frameworks/... would trade one 404 for another.
    return '/docs/frameworks/go';
  }

  return `/docs/frameworks/typescript/${legacySectionPath}`;
}

// Runs at build time and bakes its result into the pre-rendered HTML. It only
// reads params['*'] + the generated docs filesystem (no request data), so it is
// static-safe; on the cloud runtime it also re-runs for ISR refreshes.
export default loader()
  .cache({ maxAge: 60 * 60 * 24, etag: true, ttl: 60 * 60 * 24 * 30 })
  .static()
  .handle(async ({ params }): Promise<DocLoaderData> => {
    // Catch-all routes provide the remaining path as '*' param
    let splatPath = params?.['*'] as string | undefined;
    if (!splatPath) {
      throw new Response('Path is required', { status: 400 });
    }

    // Decode URL-encoded characters (e.g. %26 → &) since the HTTP router
    // provides the raw URL path without decoding.
    splatPath = decodeURIComponent(splatPath);

    // Strip .json suffix (added by client-side loader fetch)
    const isLoaderJsonRequest = splatPath.endsWith('.json');
    if (isLoaderJsonRequest) {
      splatPath = splatPath.slice(0, -5);
    }

    const pathSegments = splatPath.split('/').filter(Boolean);
    const urlPath = splatPath;
    const legacyRedirectPath = resolveLegacyDocsRedirect(urlPath);
    if (legacyRedirectPath) {
      const location = isLoaderJsonRequest ? `${legacyRedirectPath}.json` : legacyRedirectPath;
      throw Response.redirect(location, 301);
    }

    // A moved page redirects only when no published page answers its old path.
    const resolved = await resolveDocsPath(urlPath, resolveContentPath);
    if (resolved.kind === 'moved') {
      const location = isLoaderJsonRequest ? `${resolved.location}.json` : resolved.location;
      throw Response.redirect(location, 301);
    }
    if (resolved.kind === 'missing') {
      throw new Response('Document not found', { status: 404 });
    }

    const filePath = joinPath(getDocsRoot(), resolved.contentPath);
    const content = await Bun.file(filePath).text();
    const prerendered = await loadPrerendered(filePath);
    const [html, toc] = prerendered
      ? [prerendered.html, prerendered.toc]
      : await Promise.all([renderMarkdown(content), extractToc(content)]);

    // Extract title from first h1 heading
    const title =
      toc.find((item) => item.level === 1)?.text || pathSegments[pathSegments.length - 1] || 'Documentation';

    // Extract description from first paragraph
    const tokens = marked.lexer(content, MARKED_OPTIONS);
    const firstParagraph = tokens.find((t): t is Tokens.Paragraph => t.type === 'paragraph');
    const description = firstParagraph ? toPlainText(firstParagraph.raw).slice(0, 160) : `Documentation for ${title}`;

    const labsIndex = urlPath === LABS_PATH ? labsIndexStatuses(bundledSupportCatalog()) : undefined;
    const crumbs = await docsBreadcrumbs(pathSegments);
    return { html, toc, path: pathSegments, crumbs, title, description, labs: labsBanner(urlPath), labsIndex };
  });
