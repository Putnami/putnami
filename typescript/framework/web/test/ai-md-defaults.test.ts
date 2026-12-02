// The document defaults AI.md states are the ones a render applies: the
// language of the document a layout or page sets none for. An agent takes
// them from AI.md, without reading the source, so a changed default fails
// here until AI.md follows.
import { describe, expect, test } from 'bun:test';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { SsrDocumentHelper } from '../src/client/document/document-ssr.helper';
import RootHtml from '../src/ssr/default.html';

/** AI.md on one line, so a re-wrap of its prose never fails a match. */
const text = readFileSync(join(import.meta.dir, '..', 'AI.md'), 'utf8').replace(/\s+/g, ' ');

describe('the document defaults AI.md states', () => {
  const lang = /without `<Lang>`, it is `lang="([^"]+)"`/.exec(text)?.[1];

  test('states the default language', () => {
    expect(lang).toBeDefined();
  });

  test('the document shell has that language', () => {
    expect(renderToStaticMarkup(createElement(RootHtml))).toContain(`<html lang="${lang}">`);
  });

  test('a render that sets no language keeps it', () => {
    expect(new SsrDocumentHelper({}).lang).toBe(lang as string);
  });
});
