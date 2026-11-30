/**
 * The script the dev server adds to a page that loads no development client,
 * such as a static page or a page with islands only: it keeps the page on the
 * events channel, so an edit reloads it and an error shows in it. Dev time
 * only: a production page never carries it.
 */

/** The path the script is served at. */
export const DEV_PAGE_SCRIPT_PATH = '/_putnami/dev/page.js';

/** The script, as the dev server serves it. */
export const DEV_PAGE_SCRIPT = `// putnami-dev: the events channel of a page without a development client.
const OVERLAY = 'putnami-dev-error';
const clear = () => document.getElementById(OVERLAY)?.remove();
const show = (error) => {
  clear();
  const overlay = document.createElement('div');
  overlay.id = OVERLAY;
  overlay.setAttribute('role', 'alert');
  overlay.style.cssText = 'position:fixed;inset:auto 1rem 1rem 1rem;z-index:2147483647;max-height:60vh;overflow:auto;padding:1rem 1.25rem;border-radius:.5rem;background:#1f1f23;color:#f4f4f5;border-left:4px solid #ef4444;font:13px/1.5 ui-monospace,SFMono-Regular,Menlo,monospace';
  const line = (text) => {
    const element = document.createElement('div');
    element.style.whiteSpace = 'pre-wrap';
    element.textContent = text;
    overlay.append(element);
  };
  if (error.code) line(error.code);
  line(error.message);
  if (error.file) line([error.file, error.line, error.column].filter((part) => part !== undefined).join(':'));
  if (error.fix) line('Fix: ' + error.fix);
  if (error.docs) line('See ' + error.docs);
  if (error.detail) line(error.detail);
  for (const other of error.also ?? []) line('Also: ' + other.message + (other.file ? ' (' + other.file + (other.line ? ':' + other.line : '') + ')' : ''));
  document.body.append(overlay);
};
const swap = (href, previous) => {
  const path = new URL(previous ?? href, location.href).pathname;
  const fresh = new URL(href, location.href);
  fresh.searchParams.set('putnami-dev', String(Date.now()));
  for (const link of document.querySelectorAll('link[rel="stylesheet"]')) {
    if (new URL(link.getAttribute('href') ?? '', location.href).pathname !== path) continue;
    const next = link.cloneNode();
    next.href = fresh.pathname + fresh.search;
    next.addEventListener('load', () => link.remove(), { once: true });
    next.addEventListener('error', () => next.remove(), { once: true });
    link.after(next);
  }
};
const channel = new EventSource('/_putnami/dev/events');
channel.onmessage = (message) => {
  let event;
  try {
    event = JSON.parse(message.data);
  } catch {
    return;
  }
  // The page renders on the server alone: a server that answers again
  // renders the edit, so the page reloads.
  if (event.type === 'server' || event.type === 'reload') location.reload();
  else if (event.type === 'error') show(event.error);
  else if (event.type === 'recovered') clear();
  else if (event.type === 'stylesheet') swap(event.href, event.previous);
};
`;
