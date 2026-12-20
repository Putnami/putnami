import { describe, expect, it } from 'bun:test';
import { ContainerContext, provide } from '@putnami/runtime';
import { Column, Key, Repository, Table } from '../src/index';
import { provideRepository, repositoryToken } from '../src/repository/repository-di';

const Users = Table('repository_di_users', {
  id: Key(String),
  name: Column(String),
});

class UserService {
  constructor(readonly users: Repository<typeof Users>) {}
}

describe('provideRepository', () => {
  it('keeps a private repository to the module that registers it', async () => {
    const ctx = new ContainerContext('app');
    ctx.mount(
      {
        getRegistrations: () => [
          provideRepository(Users, { visibility: 'private', tags: ['repository'] }),
          provide(UserService, { deps: [repositoryToken(Users)] }),
        ],
        getRequirements: () => [],
      },
      'users',
    );
    await ctx.start();
    try {
      // The module's own service resolves it; the application does not see it.
      expect(ctx.get(UserService).users).toBeInstanceOf(Repository);
      expect(ctx.has(repositoryToken(Users))).toBe(false);
      expect(ctx.list({ tags: 'repository' })).toEqual([]);
    } finally {
      await ctx.close();
    }
  });

  it('exposes a public repository by default, as a tagged singleton', async () => {
    const ctx = new ContainerContext('app');
    ctx.register(provideRepository(Users, { tags: ['repository'] }));
    await ctx.start();
    try {
      const repository = ctx.get(repositoryToken(Users));
      expect(repository).toBe(ctx.get(repositoryToken(Users)));
      expect(ctx.list({ tags: 'repository' })).toEqual([repository]);
    } finally {
      await ctx.close();
    }
  });
});
