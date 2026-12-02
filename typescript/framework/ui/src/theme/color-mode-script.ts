/**
 * The public entry of the color-mode script: an application that serves
 * prerendered pages under a CSP hashes `buildColorModeScript()` to allow it.
 * The theme index re-exports whole modules only, so this module is the one
 * that makes `buildColorModeScript` public and keeps the other helpers of
 * `color-mode.ts` private.
 */
export { buildColorModeScript } from './color-mode';
