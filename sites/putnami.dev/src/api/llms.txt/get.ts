import { HttpResponse, endpoint } from '@putnami/application';
import { BASE_URL, collectPages, markdownUrl, tokenEstimate, typescriptFullText } from '../../lib/docs/llms.server';
import { getNavTree } from '../../lib/docs/navigation.server';
import { navLabel } from '../../lib/docs/navigation';
import { LANGUAGES, MONOREPO_TOOLS, TOOLS } from '../../lib/tools';

// The languages and tools come from the lists the languages page renders, so
// this summary names exactly what that page lists.
const SUMMARY =
  'Branch-native, local-first monorepo tooling. One workspace structure from laptop to preview to production, ' +
  `documented as one site across the ${TOOLS['tooling'].name}, ${TOOLS['ts'].name}, ${TOOLS['go'].name}, ` +
  `${TOOLS['cloud'].name} (the hosted service), ${TOOLS['py'].short}, and the other ` +
  'languages and monorepo tools it runs. ' +
  `Languages: ${LANGUAGES.map((target) => target.name).join(', ')}. ` +
  `Monorepo tools: ${MONOREPO_TOOLS.map((target) => target.name).join(', ')}. ` +
  `Each reference and the support status of its extension: ${BASE_URL}/docs/labs/languages. ` +
  'Python is experimental, requires explicit opt-in, is never enabled by default, and carries no Go or TypeScript parity promise.';

// Serves /llms.txt, the llms.txt-convention index of the docs: a title, a
// summary, then one section per top-level doc area. Every link is the page's
// raw Markdown, and /llms-full.txt carries the TypeScript framework section
// in one file.
export default endpoint(async () => {
  const navTree = await getNavTree();
  const fullText = await typescriptFullText(navTree);
  const fullTextSize = `${Math.round(Buffer.byteLength(fullText, 'utf8') / 1000)} KB, about ${Math.round(tokenEstimate(fullText) / 1000)}k tokens`;

  const blocks: string[] = [
    `# Putnami`,
    ``,
    `> ${SUMMARY}`,
    ``,
    `Each page link below is the page's raw Markdown, served by \`/doc-markdown?path=<url-encoded docs path>\`; the rendered page is at that docs path.`,
    ``,
    `## Start`,
    `- [Documentation hub](${BASE_URL}/docs)`,
    `- [TypeScript framework, full text](${BASE_URL}/llms-full.txt): every page in one file (${fullTextSize}); a page's own link below is the cheaper read`,
  ];

  for (const section of navTree) {
    const pages = collectPages([section]);
    if (pages.length === 0) continue;
    blocks.push(``, `## ${navLabel(section)}`, ...pages.map((page) => `- [${page.name}](${markdownUrl(page.path)})`));
  }

  const body = `${blocks.join('\n')}\n`;

  return new HttpResponse(body, {
    headers: {
      'Content-Type': 'text/plain; charset=utf-8',
      'Cache-Control': 'public, max-age=3600',
    },
  });
});
