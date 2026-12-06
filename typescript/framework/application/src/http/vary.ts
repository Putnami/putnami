import type { HttpResponse } from './http-response';

/**
 * Adds `field` to the response's `Vary` header and keeps the fields it already names, so one
 * middleware never drops the field another one set. A `Vary: *` or a header that already names
 * `field` stays as it is.
 */
export function appendVary(res: HttpResponse, field: string): HttpResponse {
  const entry = res.rawHeaderEntries().find(([name]) => name.toLowerCase() === 'vary');
  if (!entry) return res.setHeader('Vary', field);
  const named = entry[1].split(',').map((token) => token.trim().toLowerCase());
  if (named.includes('*') || named.includes(field.toLowerCase())) return res;
  return res.setHeader(entry[0], `${entry[1]}, ${field}`);
}
