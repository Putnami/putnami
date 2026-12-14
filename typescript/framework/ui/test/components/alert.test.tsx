import { describe, expect, test } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { Alert } from '../../src/components/alert';
import { render } from './render';

describe('Alert', () => {
  test('renders with status roles', () => {
    const html = render(<Alert status='error' title='Warning' />);
    // Checking the structural component role
    expect(html).toContain('role="alert"');
    expect(html).toContain('Warning');

    // Check close wrapper maps aria-label
    const closableHtml = render(<Alert onClose={() => {}} />);
    expect(closableHtml).toContain('aria-label="Close alert"');
  });

  test('forwards arbitrary DOM props (id, data-*) to the root element', () => {
    const html = render(<Alert id='session-alert' data-testid='alert' status='info' title='Heads up' />);
    expect(html).toContain('id="session-alert"');
    expect(html).toContain('data-testid="alert"');
  });
});

describe('Alert actions and tones', () => {
  specTest(
    'renders its actions inside the alert, after the message',
    {
      feature: 'typescript/ui-system',
      requirement: 'script-free-rendering',
      check: 'alert-actions-render-inside-the-alert',
    },
    () => {
      const html = render(
        <Alert status='error' title='Deploy failed' actions={<a href='/runs/42'>Open the run</a>}>
          The build step exited with code 1.
        </Alert>,
      );
      expect(html).toMatch(/^<div role="alert"/);
      expect(html.indexOf('<a href="/runs/42">Open the run</a>')).toBeGreaterThan(html.indexOf('exited with code 1'));
      expect(html.endsWith('</div>')).toBe(true);
      expect(html).not.toContain('<script');
      expect(render(<Alert title='Plain' />)).not.toContain('<a');
    },
  );

  test('carries its status and variant as data attributes, not as per-status classes', () => {
    const error = render(<Alert status='error' variant='solid' title='x' />);
    expect(error).toContain('data-tone="error"');
    expect(error).toContain('data-variant="solid"');
    const classOf = (html: string) => html.match(/class="([^"]+)"/)?.[1];
    expect(classOf(error)).toBe(classOf(render(<Alert status='success' variant='subtle' title='x' />)));
  });

  test('an icon set to null renders no icon', () => {
    expect(render(<Alert icon={null} title='x' />)).not.toContain('<svg');
  });
});
