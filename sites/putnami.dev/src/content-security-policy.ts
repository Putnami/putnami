/**
 * The Content-Security-Policy header of every response the site serves. The
 * framework adds to `script-src` the nonce of a page rendered per request, or
 * the hashes of the head scripts of a prerendered page, such as the
 * color-mode script `ThemeProvider` injects.
 */
export const contentSecurityPolicy = [
  "default-src 'self'",
  "script-src 'self' https://cdn.jsdelivr.net",
  "style-src 'self' 'unsafe-inline'",
  "img-src 'self' data:",
  "font-src 'self'",
  "connect-src 'self'",
  "frame-ancestors 'none'",
  "base-uri 'self'",
  "form-action 'self'",
].join('; ');
