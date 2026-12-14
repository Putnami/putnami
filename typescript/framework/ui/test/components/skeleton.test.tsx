import { describe, expect, test } from 'bun:test';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { specTest } from '@putnami/runtime/spectest';
import { Skeleton, SkeletonText } from '../../src/components/skeleton';
import { render } from './render';

/** The stylesheet of a skeleton block: the rules of its module before the lines'. */
const blockStyles = (): string => {
  const css = readFileSync(join(import.meta.dir, '../../src/components/skeleton.module.css'), 'utf8');
  return css.slice(0, css.indexOf('.pui-skeleton-lines {'));
};

const FEATURE = 'typescript/ui-system';

describe('Skeleton', () => {
  specTest(
    'hides every placeholder from assistive technology',
    { feature: FEATURE, requirement: 'script-free-rendering', check: 'a-skeleton-is-hidden-from-assistive-technology' },
    () => {
      expect(render(<Skeleton />)).toContain('aria-hidden="true"');
      const text = render(<SkeletonText lines={2} />);
      expect(text.match(/aria-hidden="true"/g)?.length).toBe(3);
      expect(render(<Skeleton aria-hidden={false} />)).toContain('aria-hidden="true"');
    },
  );

  specTest(
    'runs its shimmer only when the reader allows motion',
    { feature: FEATURE, requirement: 'script-free-rendering', check: 'skeleton-motion-stops-under-reduced-motion' },
    () => {
      const styles = blockStyles();
      const motion = styles.indexOf('@media (prefers-reduced-motion: no-preference)');
      expect(motion).toBeGreaterThan(-1);
      expect(styles.indexOf('animation')).toBeGreaterThan(motion);
      expect(styles.lastIndexOf('animation', motion)).toBe(-1);
    },
  );

  test('sets its size through inline custom properties, so one class fits every size', () => {
    const small = render(<Skeleton width={40} height='2rem' />);
    expect(small).toContain('--ui-skeleton-width:40px');
    expect(small).toContain('--ui-skeleton-height:2rem');
    const classOf = (html: string) => html.match(/class="([^"]+)"/)?.[1];
    expect(classOf(small)).toBe(classOf(render(<Skeleton width='100%' />)));
  });

  test('a circle without a size is a small round, not a full-width ellipse', () => {
    const html = render(<Skeleton circle />);
    expect(html).toContain('--ui-skeleton-width:1rem');
    expect(html).toContain('--ui-skeleton-height:1rem');
  });

  test('a circle takes its width as its height unless told otherwise', () => {
    const html = render(<Skeleton circle width={32} />);
    expect(html).toContain('data-shape="circle"');
    expect(html).toContain('--ui-skeleton-height:32px');
  });

  test('keeps a caller style and forwards DOM props', () => {
    const html = render(<Skeleton id='loading-avatar' style={{ margin: 4 }} />);
    expect(html).toContain('id="loading-avatar"');
    expect(html).toContain('margin:4px');
  });

  test('renders the requested number of lines, the last one shorter', () => {
    const html = render(<SkeletonText lines={4} />);
    expect(html.match(/--ui-skeleton-height:0.75rem/g)?.length).toBe(4);
    expect(html.match(/--ui-skeleton-width:60%/g)?.length).toBe(1);
    expect(render(<SkeletonText lines={1} />)).not.toContain('60%');
    expect(render(<SkeletonText lines={0} />).match(/0.75rem/g)?.length).toBe(1);
  });

  test('styles read theme variables only', () => {
    expect(blockStyles()).toContain('var(--color-surface-hover)');
    expect(blockStyles()).not.toMatch(/#[0-9a-f]{3,8}\b|rgba?\(/i);
  });
});
