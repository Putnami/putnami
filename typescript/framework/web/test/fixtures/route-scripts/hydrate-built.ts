import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { plugin } from 'bun';
import { Window } from 'happy-dom';

// Stands in for a browser tab on a built application: loads a server-rendered
// document in a DOM, runs the client entry the build wrote, and prints, as one
// JSON line, the URL of every module the page loaded until it settled.
//
// Usage: bun hydrate-built.ts <url> <html file> <public folder>
//
// The public folder holds the built files at their URL paths, plain: a module
// the page imports by URL is read from there, and recorded.

export interface BuiltHydrationReport {
  /** The URL of each module the page loaded, in load order. */
  modules: string[];
  /** Every `console.error` call. */
  errors: string[];
}

const SETTLE_MS = 300;
const TIMEOUT_MS = 10_000;

const [url, htmlFile, publicFolder] = process.argv.slice(2);
if (!url || !htmlFile || !publicFolder) {
  throw new Error('usage: hydrate-built.ts <url> <html file> <public folder>');
}

const modules: string[] = [];
const urlOf = (path: string) => path.slice(publicFolder.length).replaceAll('\\', '/');
plugin({
  name: 'built-modules',
  setup(build) {
    // A module the bundle imports by its absolute URL, such as the React file.
    build.onResolve({ filter: /^\/(react|react-vendor)\// }, (args) => ({ path: join(publicFolder, args.path) }));
    build.onLoad({ filter: /\.js$/ }, (args) => {
      if (args.path.startsWith(publicFolder)) modules.push(urlOf(args.path));
      return { contents: readFileSync(args.path, 'utf8'), loader: 'js' };
    });
  },
});

const errors: string[] = [];
console.error = (...args: unknown[]) => {
  errors.push(args.map((arg) => (arg instanceof Error ? arg.message : String(arg))).join(' '));
};

const browser = new Window({ url });
const document = browser.document;
document.write(readFileSync(htmlFile, 'utf8'));
Object.assign(globalThis, {
  window: browser,
  document,
  navigator: browser.navigator,
  requestAnimationFrame: browser.requestAnimationFrame.bind(browser),
});
// The DOM runs no script: run the inline ones the server wrote, which carry the router's data,
// then the module scripts in document order, as a browser does.
for (const script of document.querySelectorAll('script:not([src]):not([type="module"])')) {
  new Function(script.textContent ?? '')();
}
const moduleScripts = [...document.querySelectorAll('script[type="module"]')];
if (!moduleScripts.some((script) => script.getAttribute('src'))) {
  throw new Error('the server document loads no client entry');
}
for (const [index, script] of moduleScripts.entries()) {
  const src = script.getAttribute('src');
  if (src) {
    await import(join(publicFolder, src));
    continue;
  }
  // An inline module script, from a file of its own beside the built files; not a built module.
  const file = join(publicFolder, `inline-${index}.mjs`);
  writeFileSync(file, script.textContent ?? '');
  await import(file);
}
// The page settled once no module loaded for a while.
const deadline = Date.now() + TIMEOUT_MS;
let seen = -1;
while (seen !== modules.length && Date.now() < deadline) {
  seen = modules.length;
  await new Promise((resolve) => setTimeout(resolve, SETTLE_MS));
}

const report: BuiltHydrationReport = { modules, errors };
process.stdout.write(`${JSON.stringify(report)}\n`);
// A router keeps listeners on the window, so the process does not end alone.
process.exit(0);
