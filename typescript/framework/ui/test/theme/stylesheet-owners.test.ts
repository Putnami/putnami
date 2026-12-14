import { describe, expect, test } from 'bun:test';
import { StylesheetOwners } from '../../src/theme/stylesheet';

// The registry of a hydrated document: the server rendered `layout` (depth 1), then `page` (depth 2), which won.
const hydrated = () => {
  const owners = new StylesheetOwners();
  owners.adopt({ owners: ['layout', 'page'], winner: 'page', depth: 2, text: 'server' });
  return owners;
};

describe('the stylesheet owners of a hydrated document', () => {
  test("the server's winner stands in until it registers, whatever registers before it", () => {
    const owners = hydrated();
    expect(owners.winning()).toEqual({ id: 'page', depth: 2, text: 'server' });
    owners.set('layout', 1, 'layout');
    expect(owners.winner()).toBe('server');
    // An owner the server did not render, shallower than the winner, leaves the stand-in in place.
    owners.set('client', 1, 'client');
    expect(owners.winner()).toBe('server');
    owners.set('page', 2, 'page');
    expect(owners.winner()).toBe('page');
    expect(owners.ids()).toEqual(['layout', 'page', 'client']);
  });

  test('an owner the server did not render, at the depth of the stand-in or deeper, replaces it', () => {
    const owners = hydrated();
    owners.set('layout', 1, 'layout');
    owners.set('client', 2, 'client');
    expect(owners.winner()).toBe('client');
    owners.delete('client');
    // The stand-in left: the layout owns the stylesheet again.
    expect(owners.winner()).toBe('layout');
  });

  test('an owner that unmounts ends the stand-in: the tree is no longer the one the server rendered', () => {
    const owners = hydrated();
    owners.set('layout', 1, 'layout');
    owners.set('other', 1, 'other');
    owners.delete('other');
    expect(owners.winner()).toBe('layout');
  });

  test('owners the server rendered keep its order at the same depth, whatever order they register in', () => {
    const owners = new StylesheetOwners();
    owners.adopt({ owners: ['first', 'second'], winner: 'second', depth: 1, text: 'server' });
    owners.set('second', 1, 'second');
    owners.set('first', 1, 'first');
    expect(owners.winner()).toBe('second');
    // An owner the server did not render comes after the ones it did.
    owners.set('client', 1, 'client');
    expect(owners.winner()).toBe('client');
  });
});
