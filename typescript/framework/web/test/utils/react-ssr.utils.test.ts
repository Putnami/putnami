import { describe, expect, it } from 'bun:test';
import { withoutRouteGroups } from '../../src/shared/route-tree.utils';
import {
  applyRoutePrefix,
  asRoute,
  asTreeRoute,
  inModuleOrDefault,
  normalizeRoutePrefix,
  outermostFirst,
} from '../../src/ssr/react-ssr.utils';

describe('react-ssr.utils', () => {
  describe('outermostFirst', () => {
    it('sorts not-found pages outermost first, then by path, whatever the scan order', () => {
      const sorted = ['docs/(g)/not-found.tsx', '(app)/not-found.tsx', 'not-found.tsx', 'docs/not-found.tsx'];
      expect(outermostFirst(sorted)).toEqual([
        'not-found.tsx',
        '(app)/not-found.tsx',
        'docs/not-found.tsx',
        'docs/(g)/not-found.tsx',
      ]);
      expect(outermostFirst([...sorted].reverse())).toEqual(outermostFirst(sorted));
    });
  });

  describe('asTreeRoute', () => {
    it('keeps the route groups the route tree nests under', () => {
      expect(asTreeRoute('(chat)/layout.tsx')).toBe('/(chat)');
      expect(asTreeRoute('(chat)/chat/[id]/page.tsx')).toBe('/(chat)/chat/:id');
      expect(asTreeRoute('(marketing)\\products\\page.tsx')).toBe('/(marketing)/products');
    });

    it('answers the URL route without its groups', () => {
      expect(withoutRouteGroups(asTreeRoute('(chat)/chat/[id]/page.tsx'))).toBe(asRoute('(chat)/chat/[id]/page.tsx'));
      expect(withoutRouteGroups('/(chat)')).toBe('/');
      expect(withoutRouteGroups('/docs*')).toBe('/docs*');
      expect(withoutRouteGroups('/(app)/dashboard*')).toBe('/dashboard*');
      // A folder that opens a parenthesis leaves the URL, as asRoute drops it.
      expect(withoutRouteGroups(asTreeRoute('(.)photo/page.tsx'))).toBe(asRoute('(.)photo/page.tsx'));
    });
  });

  describe('asRoute', () => {
    it('converts a file path to a route path', () => {
      expect(asRoute('pages/home/page.tsx')).toBe('/pages/home');
    });

    it('filters out route groups (parentheses)', () => {
      expect(asRoute('(auth)/login/page.tsx')).toBe('/login');
    });

    it('handles root paths', () => {
      expect(asRoute('./page.tsx')).toBe('/');
    });

    it('handles nested paths with route groups', () => {
      expect(asRoute('(marketing)/products/(featured)/item/page.tsx')).toBe('/products/item');
    });

    it('strips trailing slashes and dots', () => {
      expect(asRoute('folder./page.tsx')).toBe('/folder');
    });

    it('ensures route starts with slash', () => {
      expect(asRoute('api/users/page.tsx')).toBe('/api/users');
    });

    it('derives the same route from a Windows-separated scan path', () => {
      expect(asRoute('blog\\[slug]\\page.tsx')).toBe('/blog/:slug');
      expect(asRoute('(marketing)\\products\\page.tsx')).toBe('/products');
    });

    it('converts dynamic segments to React Router params', () => {
      expect(asRoute('blog/[slug]/page.tsx')).toBe('/blog/:slug');
    });

    it('converts catch-all segments to wildcard', () => {
      expect(asRoute('[...path]/page.tsx')).toBe('/*');
    });

    it('converts optional catch-all to wildcard', () => {
      expect(asRoute('[[...path]]/page.tsx')).toBe('/*');
    });

    it('handles mixed dynamic and static segments', () => {
      expect(asRoute('users/[id]/posts/[postId]/page.tsx')).toBe('/users/:id/posts/:postId');
    });
  });

  describe('route prefix helpers', () => {
    it('normalizes route prefixes', () => {
      expect(normalizeRoutePrefix('projects')).toBe('/projects');
      expect(normalizeRoutePrefix('/projects/')).toBe('/projects');
      expect(normalizeRoutePrefix('/')).toBe('/');
      expect(normalizeRoutePrefix('')).toBeUndefined();
      expect(normalizeRoutePrefix(undefined)).toBeUndefined();
    });

    it('applies prefixes to routes', () => {
      expect(applyRoutePrefix('/items', '/projects')).toBe('/projects/items');
      expect(applyRoutePrefix('/', '/projects')).toBe('/projects');
      expect(applyRoutePrefix('/items', '/')).toBe('/items');
      expect(applyRoutePrefix('/items')).toBe('/items');
    });
  });

  describe('inModuleOrDefault', () => {
    it('returns undefined for undefined module', () => {
      expect(inModuleOrDefault<unknown>(undefined, 'loader')).toBeUndefined();
    });

    it('returns undefined for null module', () => {
      // @ts-expect-error null is outside the signature; the guard still holds at runtime.
      expect(inModuleOrDefault(null, 'loader')).toBeUndefined();
    });

    it('returns the named export if found', () => {
      const module = { loader: () => 'data', other: () => 'other' };
      expect<unknown>(inModuleOrDefault(module, 'loader')).toBe(module.loader);
    });

    it('returns the first matching named export', () => {
      const module = { action: () => 'action', loader: () => 'loader' };
      expect<unknown>(inModuleOrDefault(module, 'loader', 'action')).toBe(module.loader);
    });

    it('returns default export if no named export matches', () => {
      const defaultFn = () => 'default';
      const module: Record<string, unknown> = { default: defaultFn };
      expect<unknown>(inModuleOrDefault(module, 'loader')).toBe(defaultFn);
    });

    it('returns undefined if no match and no default', () => {
      const module: Record<string, unknown> = { other: () => 'other' };
      expect(inModuleOrDefault(module, 'loader')).toBeUndefined();
    });
  });
});
