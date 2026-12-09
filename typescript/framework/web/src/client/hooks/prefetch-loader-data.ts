/**
 * Warms the JSON loader endpoint a client navigation to `href` fetches: the
 * mounted basename, the path with its `.json` suffix, then the query string.
 * A document that already links it gets no second link.
 *
 * @param href - The target's href, basename included.
 */
export function prefetchLoaderData(href: string): void {
  const target = href.replace(/#.*$/, '');
  const query = target.indexOf('?');
  const jsonUrl = query < 0 ? `${target}.json` : `${target.slice(0, query)}.json${target.slice(query)}`;
  for (const linked of document.querySelectorAll('link')) if (linked.getAttribute('href') === jsonUrl) return;
  const link = document.createElement('link');
  link.rel = 'prefetch';
  link.as = 'fetch';
  link.crossOrigin = 'anonymous';
  link.href = jsonUrl;
  document.head.appendChild(link);
}
