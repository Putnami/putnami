import { describe, expect, it } from 'bun:test';
import { moduleExportsNamingReactRouter, WALKER_FIXTURE } from './utils/package-api';

describe('the walk of the package API', () => {
  it('finds a React Router type deep, behind an index signature and in a type parameter', () => {
    const found = moduleExportsNamingReactRouter(WALKER_FIXTURE).map((use) => use.split(/[.(<[: ]/)[0]);

    expect(found.sort()).toEqual([
      'ByKey',
      'Cond',
      'Ext',
      'Guarded',
      'Mapped',
      'OnlyDeep',
      'Shallow',
      'Tmpl',
      'WithDefault',
      'cond',
      'constrained',
      'idx',
    ]);
  }, 30_000);
});
