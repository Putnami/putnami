import { Window } from 'happy-dom';

// Stands in for a browser tab: loads the page entry given as the first argument, which imports
// React from the React file, and prints what it rendered as one JSON line.
//
// Usage: bun dom.ts <entry.js>
//
// It runs in its own process, so the React the entry loads is the only one it runs.

const browser = new Window({ url: 'http://localhost/' });
browser.document.body.innerHTML = '<div id="root"></div>';
Object.assign(globalThis, { window: browser, document: browser.document, navigator: browser.navigator });

const errors: string[] = [];
try {
  await import(process.argv[2] as string);
} catch (error) {
  errors.push(error instanceof Error ? error.message : String(error));
}
const rendered = (globalThis as { __reactVendorRendered?: string }).__reactVendorRendered;
process.stdout.write(`${JSON.stringify({ rendered, errors })}\n`);
await browser.happyDOM.close();
