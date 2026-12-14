import { mock } from 'bun:test';
import { readFileSync } from 'node:fs';
import React, { type ComponentPropsWithoutRef } from 'react';
import * as reactDomOrig from 'react-dom';
import { cssModuleExports } from './css-modules';

/**
 * Bun's runtime gives an imported CSS Module no class names. In tests, a CSS Module
 * exports each class it declares under its own name, the key Bun's bundler gives it,
 * so rendered markup carries real, stable class names; a plain stylesheet exports
 * nothing.
 */
Bun.plugin({
  name: 'putnami-ui-test-css',
  setup(build) {
    build.onLoad({ filter: /\.css$/ }, ({ path }) => ({
      exports: path.endsWith('.module.css') ? { default: cssModuleExports(path, readFileSync(path, 'utf8')) } : {},
      loader: 'object',
    }));
  },
});

type MockLinkProps = Omit<ComponentPropsWithoutRef<'a'>, 'href'> & {
  to: string;
};

interface MockDocumentMeta {
  scripts?: Array<{ children?: unknown }>;
  styleExtractors?: Array<() => unknown[]>;
}

let mockDocumentMeta: MockDocumentMeta | null = null;

export function setMockDocumentMeta(value: MockDocumentMeta | null) {
  mockDocumentMeta = value;
}

globalThis.document = {
  body: {},
  addEventListener: () => {},
  removeEventListener: () => {},
  querySelectorAll: () => [],
} as unknown as Document;

mock.module('react-dom', () => ({
  ...reactDomOrig,
  createPortal: (node: React.ReactNode) => node,
}));

mock.module('@putnami/web', () => ({
  Link: ({ to, children, className, ...props }: MockLinkProps) =>
    React.createElement('a', { href: to, className, ...props }, children),
  useNavigate: () => () => {},
  useDocumentMeta: () => mockDocumentMeta,
}));
