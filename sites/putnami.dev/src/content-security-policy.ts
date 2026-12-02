import { createHash } from 'node:crypto';
import { buildColorModeScript } from '@putnami/ui';

/**
 * The CSP source that allows the inline color-mode script `ThemeProvider`
 * injects into every page. Prerendered pages carry no nonce, so the policy
 * names the script by its hash, computed from the script itself.
 */
export const colorModeScriptSource = `'sha256-${createHash('sha256').update(buildColorModeScript()).digest('base64')}'`;

/** The Content-Security-Policy header of every response the site serves. */
export const contentSecurityPolicy = [
  "default-src 'self'",
  `script-src 'self' ${colorModeScriptSource} https://cdn.jsdelivr.net`,
  "style-src 'self' 'unsafe-inline'",
  "img-src 'self' data:",
  "font-src 'self'",
  "connect-src 'self'",
  "frame-ancestors 'none'",
  "base-uri 'self'",
  "form-action 'self'",
].join('; ');
