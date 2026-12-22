import { describe, expect } from 'bun:test';
import { ContainerContext } from '../../src/inject/container-context';
import { ContainerValidationError, RequirementNotMetError } from '../../src/inject/errors';
import type { ContainerHolder, Registration, Token } from '../../src/inject/inject.type';
import { provide } from '../../src/inject/provider';
import { specTest } from '../../src/spectest';

const check = (name: string) => ({
  feature: 'typescript/dependency-injection',
  requirement: 'module-provider-reach',
  check: name,
});

function holder(registrations: Registration[], requirements: Token[] = []): ContainerHolder {
  return { getRegistrations: () => registrations, getRequirements: () => requirements };
}

describe('which module providers a root, a scoped provider and a sibling reach', () => {
  specTest(
    'a root provider resolves a public provider of a mounted module, an async one included',
    check('a-root-provider-resolves-a-mounted-module-public-provider'),
    async () => {
      class Database {}
      class Users {
        constructor(readonly db: Database) {}
      }
      class Feed {
        constructor(readonly users: Users) {}
      }
      class Internal {}
      class Audit {}
      const Pool = Symbol('pool') as Token<{ open: boolean }>;
      class Report {
        constructor(readonly pool: { open: boolean }) {}
      }

      const ctx = new ContainerContext('app');
      ctx.register(provide(Database));
      // Registered before the module that provides its dependencies is mounted.
      ctx.register(provide(Feed, { deps: [Users] }));
      ctx.register(provide(Report, { deps: [Pool] }));
      ctx.mount(
        holder([
          provide(Users, { deps: [Database] }),
          provide(Pool, async () => ({ open: true })),
          provide(Internal, { visibility: 'private' }),
        ]),
        'users',
      );
      await ctx.start();

      const feed = ctx.get(Feed);
      expect(feed.users).toBe(ctx.get(Users));
      expect(feed.users.db).toBe(ctx.get(Database));
      // An async module provider is ready before the root provider needs it.
      expect(ctx.get(Report).pool).toEqual({ open: true });
      await ctx.close();

      // A root provider built on a module provider closes first.
      const closed: string[] = [];
      class Pool2 {}
      class Flusher {
        constructor(readonly pool: Pool2) {}
      }
      const ordered = new ContainerContext('app');
      ordered.register(provide(Flusher, { deps: [Pool2], onClose: () => void closed.push('flusher') }));
      ordered.mount(holder([provide(Pool2, { onClose: () => void closed.push('pool') })]), 'pools');
      await ordered.start();
      await ordered.close();
      expect(closed).toEqual(['flusher', 'pool']);

      // A cycle through the root and a module fails validation, before any
      // instance is built.
      let built = 0;
      class Left {
        constructor() {
          built++;
        }
      }
      class Right {}
      const cyclic = new ContainerContext('app');
      cyclic.register(provide(Left, (resolve) => (resolve(Right), new Left()), { deps: [Right] }));
      cyclic.mount(
        holder([provide(Right, (resolve) => (resolve(Left), new Right()), { deps: [Left] })], [Left]),
        'right',
      );
      const failure = await cyclic.start().catch((e: unknown) => e);
      expect(failure).toBeInstanceOf(ContainerValidationError);
      expect((failure as Error).message).toContain('Circular dependency across containers');
      expect(built).toBe(0);

      // A private module provider stays out of the root's reach, at start.
      const hidden = new ContainerContext('app');
      hidden.register(provide(Audit, { deps: [Internal] }));
      hidden.mount(holder([provide(Internal, { visibility: 'private' })]), 'users');
      await expect(hidden.start()).rejects.toBeInstanceOf(ContainerValidationError);
    },
  );

  specTest(
    'a scoped provider declared in a module resolves its dependencies in that module, per scope',
    check('a-module-scoped-provider-resolves-in-its-module'),
    async () => {
      class Users {}
      class Secret {}
      let built = 0;
      class RequestUser {
        constructor(
          readonly users: Users,
          readonly secret: Secret,
        ) {
          built++;
        }
      }
      class Greeter {
        constructor(readonly user: RequestUser) {}
      }

      const ctx = new ContainerContext('app');
      ctx.mount(
        holder([
          provide(Users),
          provide(Secret, { visibility: 'private' }),
          provide(RequestUser, { deps: [Users, Secret], scope: 'scoped' }),
          provide(Greeter, { deps: [RequestUser], scope: 'scoped' }),
        ]),
        'users',
      );
      await ctx.start();

      const [first, second] = await Promise.all([
        ctx.scope((scope) => {
          const greeter = scope.get(Greeter);
          expect(greeter.user).toBe(scope.get(RequestUser));
          return greeter.user;
        }),
        ctx.scope((scope) => scope.get(RequestUser)),
      ]);
      expect(first).not.toBe(second);
      expect(first.users).toBe(ctx.get(Users));
      expect(first.secret).toBeInstanceOf(Secret);
      expect(built).toBe(2);
      await ctx.close();

      // A dependency the module sees as a singleton is its own, even when the
      // root or a sibling module declares a scoped provider of that token.
      class Clock {}
      class Stamp {
        constructor(readonly clock: Clock) {}
      }
      const shadowed = new ContainerContext('app');
      shadowed.mount(holder([provide(Clock, { visibility: 'private', scope: 'scoped' })]), 'other');
      shadowed.mount(
        holder([provide(Clock, { visibility: 'private' }), provide(Stamp, { deps: [Clock], scope: 'scoped' })]),
        'stamps',
      );
      await shadowed.start();
      const stamps = await Promise.all([shadowed.scope((s) => s.get(Stamp)), shadowed.scope((s) => s.get(Stamp))]);
      // The module's singleton Clock: one instance across scopes.
      expect(stamps[0].clock).toBe(stamps[1].clock);
      await shadowed.close();

      // A dependency the module lacks fails at start, not at the first scope.
      class Missing {}
      const broken = new ContainerContext('app');
      broken.mount(holder([provide(RequestUser, { deps: [Missing], scope: 'scoped' })]), 'users');
      await expect(broken.start()).rejects.toBeInstanceOf(ContainerValidationError);
    },
  );

  specTest(
    'a sibling module public provider satisfies a requirement and a dependency of another module',
    check('a-sibling-module-public-provider-satisfies-a-requirement'),
    async () => {
      class Users {}
      class Articles {
        constructor(readonly users: Users) {}
      }

      // Mounted before the module that provides what it requires.
      const ctx = new ContainerContext('app');
      ctx.mount(holder([provide(Articles, { deps: [Users] })], [Users]), 'articles');
      ctx.mount(holder([provide(Users)]), 'users');
      await ctx.start();
      expect(ctx.get(Articles).users).toBe(ctx.get(Users));
      await ctx.close();
    },
  );

  specTest(
    'a sibling module private provider satisfies neither a requirement nor a dependency of another module',
    check('a-sibling-module-private-provider-does-not-satisfy-a-requirement'),
    async () => {
      class Users {}
      class Articles {
        constructor(readonly users: Users) {}
      }

      const required = new ContainerContext('app');
      required.mount(holder([provide(Users, { visibility: 'private' })]), 'users');
      required.mount(holder([], [Users]), 'articles');
      await expect(required.start()).rejects.toBeInstanceOf(RequirementNotMetError);

      const depended = new ContainerContext('app');
      depended.mount(holder([provide(Users, { visibility: 'private' })]), 'users');
      depended.mount(holder([provide(Articles, { deps: [Users] })]), 'articles');
      await expect(depended.start()).rejects.toBeInstanceOf(ContainerValidationError);
    },
  );
});
