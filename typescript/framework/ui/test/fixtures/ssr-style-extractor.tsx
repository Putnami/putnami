// Run in its own process, without test/setup.ts: that preload defines a global `document`,
// which a server render must not see.
import { Suspense, use } from 'react';
import { renderToReadableStream } from 'react-dom/server';
// The provider `@putnami/web` exports through `useDocumentMeta`, by its source path: the package
// entry does not export it, and both paths resolve to the same module.
// putnami:allow-import white-box: reads the source module, not the package entry
import { DocumentMetaProvider } from '../../../web/src/client/document/document-context';
import { ThemeProvider } from '../../src/theme/provider';
import type { Theme } from '../../src/theme/theme';

const documentMeta: { styleExtractors?: Array<() => unknown[]> } = {};
let open!: () => void;
const data = new Promise<void>((resolve) => {
  open = resolve;
});
// With `late-owner`, the late boundary renders a provider of its own, inside the first one.
const lateOwner = process.argv[2] === 'late-owner';
const inner = (base: Theme): Theme => ({ ...base, colors: { ...base.colors, background: '#000003' } });
function Late() {
  use(data);
  return lateOwner ? (
    <ThemeProvider colorMode='light' theme={inner}>
      <p>late</p>
    </ThemeProvider>
  ) : (
    <p>late</p>
  );
}

const stream = await renderToReadableStream(
  <DocumentMetaProvider meta={documentMeta as never}>
    <ThemeProvider colorMode='light'>
      <p>shell</p>
      <Suspense fallback={null}>
        <Late />
      </Suspense>
    </ThemeProvider>
  </DocumentMetaProvider>,
);
// What every extractor returns, as the document helper pulls them for the head and before each chunk.
const pull = () => (documentMeta.styleExtractors ?? []).flatMap((extractor) => extractor());
const calls: unknown[] = [];
calls.push(pull(), pull());
open();
await stream.allReady;
calls.push(pull(), pull());
process.stdout.write(JSON.stringify(calls));
