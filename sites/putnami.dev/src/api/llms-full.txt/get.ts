import { HttpResponse, endpoint } from '@putnami/application';
import { typescriptFullText } from '../../lib/docs/llms.server';
import { getNavTree } from '../../lib/docs/navigation.server';

// Serves /llms-full.txt: every page of the TypeScript framework section as raw
// Markdown in one file, in navigation order, each introduced by its title and
// its Markdown URL.
export default endpoint(async () => {
  const body = await typescriptFullText(await getNavTree());
  return new HttpResponse(body, {
    headers: {
      'Content-Type': 'text/plain; charset=utf-8',
      'Cache-Control': 'public, max-age=3600',
    },
  });
});
