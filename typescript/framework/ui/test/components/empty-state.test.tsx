import { describe, expect, test } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { EmptyState } from '../../src/components/empty-state';
import { render } from './render';

describe('EmptyState', () => {
  specTest(
    'renders its title, description and actions from server markup alone',
    {
      feature: 'typescript/ui-system',
      requirement: 'script-free-rendering',
      check: 'an-empty-state-renders-its-content-and-actions-without-a-script',
    },
    () => {
      const html = render(
        <EmptyState
          title='No deployments yet'
          description='Push a commit to deploy it.'
          actions={<a href='/docs/deploy'>Read the deployment guide</a>}
        />,
      );
      expect(html).toContain('<h2');
      expect(html).toContain('No deployments yet');
      expect(html).toContain('Push a commit to deploy it.');
      expect(html).toContain('<a href="/docs/deploy">Read the deployment guide</a>');
      expect(html).not.toContain('<script');
    },
  );

  test('fits the page outline with its heading level', () => {
    const html = render(<EmptyState title='Nothing here' headingLevel={3} />);
    expect(html).toContain('<h3');
    expect(html).not.toContain('<h2');
  });

  test('hides its decorative icon from assistive technology', () => {
    const html = render(<EmptyState title='Empty' icon={<svg />} />);
    expect(html).toMatch(/<div aria-hidden="true"[^>]*><svg>/);
  });

  test('renders only what it is given, and forwards DOM props', () => {
    const html = render(
      <EmptyState title='Empty' id='empty-runs' data-testid='empty'>
        <span>Extra</span>
      </EmptyState>,
    );
    expect(html).not.toContain('<p');
    expect(html).not.toContain('aria-hidden');
    expect(html).toContain('<span>Extra</span>');
    expect(html).toContain('id="empty-runs"');
    expect(html).toContain('data-testid="empty"');
  });
});
