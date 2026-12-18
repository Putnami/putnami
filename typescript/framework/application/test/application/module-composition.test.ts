import { describe, expect, it } from 'bun:test';
import { RequirementNotMetError } from '@putnami/runtime';
import { application, composeModules, module } from '../../src/application';

// A modular monolith wires its domain modules once: what a module exposes
// reaches its composed siblings and the root, and a scoped provider resolves
// in the module that declares it.

class Database {}
class Users {
  constructor(readonly db: Database) {}
}
class Articles {
  constructor(readonly users: Users) {}
}

const usersModule = () =>
  module('users')
    .require(Database)
    .provide(Users, { deps: [Database] });
const articlesModule = () =>
  module('articles')
    .require(Users)
    .provide(Articles, { deps: [Users] });

describe('module composition', () => {
  it('satisfies a require() with the public provider of a composed sibling', async () => {
    const app = application()
      .provide(Database)
      .use(composeModules([usersModule(), articlesModule()]));
    await app.context.start();
    expect(app.context.get(Articles).users).toBe(app.context.get(Users));
    await app.context.close();
  });

  it('names the sibling and composeModules when a require() is met by a module that is not composed', () => {
    // The sibling is used after the module that requires it, so the error
    // names it whatever the order.
    const app = application().provide(Database).use(articlesModule()).use(usersModule());
    let error: unknown;
    try {
      void app.context;
    } catch (e) {
      error = e;
    }
    expect(error).toBeInstanceOf(RequirementNotMetError);
    expect((error as RequirementNotMetError).providedBy).toEqual(['users']);
    expect((error as Error).message).toContain("Module 'articles' requires Users, which module 'users' provides");
    expect((error as Error).message).toContain('composeModules([users, articles])');
  });

  it('does not offer to compose a module with the module it is nested in', () => {
    class Comments {}
    const app = application().use(
      module('blog')
        .provide(Users, () => new Users(new Database()))
        .use(module('comments').require(Users).provide(Comments)),
    );
    let error: unknown;
    try {
      void app.context;
    } catch (e) {
      error = e;
    }
    expect(error).toBeInstanceOf(RequirementNotMetError);
    expect((error as RequirementNotMetError).providedBy).toEqual([]);
    expect((error as RequirementNotMetError).enclosedBy).toBe('blog');
    expect((error as Error).message).toContain("which module 'blog' around it provides");
    expect((error as Error).message).toContain('move .provide(Users) from blog to your application before .use(blog)');
    expect((error as Error).message).toContain('blog.use(composeModules([<module that provides Users>, comments]))');
  });

  it('lets a root provider depend on the public provider of a composed module', async () => {
    class Feed {
      constructor(readonly articles: Articles) {}
    }
    const app = application()
      .provide(Database)
      .provide(Feed, { deps: [Articles] })
      .use(composeModules([usersModule(), articlesModule()], { name: 'blog' }));
    await app.context.start();
    expect(app.context.get(Feed).articles).toBe(app.context.get(Articles));
    await app.context.close();
  });

  it('resolves a scoped provider declared in a module in that module, once per request scope', async () => {
    class Signer {}
    class CurrentUser {
      constructor(
        readonly users: Users,
        readonly signer: Signer,
      ) {}
    }
    const app = application()
      .provide(Database)
      .use(
        usersModule()
          .provide(Signer, { visibility: 'private' })
          .provide(CurrentUser, { deps: [Users, Signer], scope: 'scoped' }),
      );
    await app.context.start();
    const [first, again, second] = await Promise.all([
      app.context.scope((scope) => [scope.get(CurrentUser), scope.get(CurrentUser)] as const),
      app.context.scope((scope) => scope.get(CurrentUser)),
    ]).then(([[a, b], c]) => [a, b, c]);
    expect(first).toBe(again);
    expect(first).not.toBe(second);
    expect(first.users).toBe(app.context.get(Users));
    expect(first.signer).toBeInstanceOf(Signer);
    await app.context.close();
  });
});
