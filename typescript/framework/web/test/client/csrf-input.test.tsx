import { afterEach, describe, expect, it, spyOn } from 'bun:test';
import { maskCsrfToken } from '@putnami/application';
import { Window } from 'happy-dom';
import { act } from 'react';
import { specTest } from '@putnami/runtime/spectest';
import React from 'react';
import { hydrateRoot } from 'react-dom/client';
import { renderToString } from 'react-dom/server';
import { CsrfInput } from '../../src/client/form/csrf-input';
import { CsrfTokenContext } from '../../src/shared/csrf-context';

describe('CsrfInput', () => {
  afterEach(() => {
    Reflect.deleteProperty(globalThis, 'document');
  });

  specTest(
    'renders a hidden input with the CSRF token from context',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'csrf-and-csp',
      check: 'a-form-carries-the-csrf-token-as-a-hidden-input',
    },
    () => {
      const html = renderToString(
        React.createElement(CsrfTokenContext.Provider, { value: 'test-token-123' }, React.createElement(CsrfInput)),
      );
      expect(html).toContain('type="hidden"');
      expect(html).toContain('name="_csrf"');
      expect(html).toContain('value="test-token-123"');
    },
  );

  it('renders nothing when no token is available', () => {
    const html = renderToString(
      React.createElement(CsrfTokenContext.Provider, { value: undefined }, React.createElement(CsrfInput)),
    );
    expect(html).toBe('');
  });

  it('supports a custom field name', () => {
    const html = renderToString(
      React.createElement(
        CsrfTokenContext.Provider,
        { value: 'abc' },
        React.createElement(CsrfInput, { name: 'csrf_token' }),
      ),
    );
    expect(html).toContain('name="csrf_token"');
    expect(html).toContain('value="abc"');
  });

  specTest(
    'hydrates over the masked value the server rendered without a mismatch warning',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'csrf-and-csp',
      check: 'each-response-renders-a-fresh-csrf-mask',
    },
    async () => {
      const token = 'ab'.repeat(32);
      const masked = maskCsrfToken(token);
      const html = renderToString(
        React.createElement(CsrfTokenContext.Provider, { value: masked }, React.createElement(CsrfInput)),
      );
      const window = new Window({ url: 'http://localhost/' });
      const globals = globalThis as Record<string, unknown>;
      const saved = { window: globals['window'], document: globals['document'] };
      globals['window'] = window;
      globals['document'] = window.document;
      const errors = spyOn(console, 'error').mockImplementation(() => undefined);
      const recoverable: unknown[] = [];
      const actEnvironment = globals['IS_REACT_ACT_ENVIRONMENT'];
      globals['IS_REACT_ACT_ENVIRONMENT'] = true;
      try {
        window.document.cookie = `_csrf=${token}`;
        const container = window.document.createElement('div');
        container.innerHTML = html;
        window.document.body.appendChild(container);

        await act(async () => {
          hydrateRoot(container as unknown as Element, React.createElement(CsrfInput), {
            onRecoverableError: (error) => recoverable.push(error),
          });
        });

        // The browser takes the raw token of its cookie in place of the
        // server's mask, without reporting a mismatch; both are accepted.
        expect(container.querySelector('input')?.value).toBe(token);
        expect(errors).not.toHaveBeenCalled();
        expect(recoverable).toEqual([]);
      } finally {
        errors.mockRestore();
        globals['IS_REACT_ACT_ENVIRONMENT'] = actEnvironment;
        globals['window'] = saved.window;
        globals['document'] = saved.document;
        await window.happyDOM.close();
      }
    },
  );
});
