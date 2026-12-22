import { describe, expect, it } from 'bun:test';
import { ContainerContext } from '../../src/inject/container-context';
import {
  CircularDependencyError,
  ContainerValidationError,
  DuplicateProviderError,
  NotRegisteredError,
  RequirementNotMetError,
} from '../../src/inject/errors';
import type { ContainerHolder } from '../../src/inject/inject.type';
import { provide } from '../../src/inject/provider';
import { formatMistake, FrameworkMistakeException, frameworkDocs, mistakeOf } from '../../src/mistake';
import { specTest } from '../../src/spectest';

const DI_DOCS = 'https://putnami.dev/docs/frameworks/typescript/dependency-injection';
const check = (name: string) => ({
  feature: 'typescript/dependency-injection',
  requirement: 'mistakes-name-their-fix',
  check: name,
});

describe('DI mistakes name their fix and page', () => {
  specTest(
    'a dependency nobody provides fails start with the provider to add and the page',
    check('a-missing-dependency-names-its-fix-and-page'),
    async () => {
      class Mailer {}
      class Signup {}
      const ctx = new ContainerContext('app');
      ctx.register(provide(Signup, { deps: [Mailer] }));

      const error = await ctx.start().then(
        () => undefined,
        (e: unknown) => e,
      );
      expect(error).toBeInstanceOf(ContainerValidationError);
      const message = (error as Error).message;
      expect(message).toContain('Signup depends on Mailer');
      expect(message).toContain('fix: add .provide(Mailer) to your application or to the module that registers Signup');
      expect(message).toContain(`Docs: ${DI_DOCS}#validation`);

      const mistake = mistakeOf(error);
      expect(mistake?.code).toBe('di.missing-dependency');
      expect(mistake?.fix).toContain('.provide(Mailer)');
      expect(mistake?.docs).toBe(`${DI_DOCS}#validation`);
    },
  );

  specTest(
    'resolving an unregistered token names the provider to add and the page',
    check('an-unregistered-token-names-its-fix-and-page'),
    async () => {
      class Clock {}
      const ctx = new ContainerContext('app');
      await ctx.start();

      let error: unknown;
      try {
        ctx.get(Clock);
      } catch (e) {
        error = e;
      }
      expect(error).toBeInstanceOf(NotRegisteredError);
      expect((error as Error).message).toContain('Fix: add .provide(Clock) to your application');
      expect((error as Error).message).toContain(`Docs: ${DI_DOCS}#provider-registration`);
      expect(mistakeOf(error)).toMatchObject({
        code: 'di.not-registered',
        fix: expect.stringContaining('.provide(Clock)'),
        docs: `${DI_DOCS}#provider-registration`,
      });
      await ctx.close();
    },
  );

  specTest(
    'a module whose requirement nothing provides names the provider and the page',
    check('an-unmet-module-requirement-names-its-fix-and-page'),
    async () => {
      class Database {}
      const holder = {
        getRequirements: () => [Database],
        getRegistrations: () => [],
      } as unknown as ContainerHolder;
      const ctx = new ContainerContext('app');
      ctx.mount(holder, 'billing');

      const error = await ctx.start().catch((e: unknown) => e);
      expect(error).toBeInstanceOf(RequirementNotMetError);
      expect((error as Error).message).toContain(
        "Module 'billing' requires Database, which neither the application nor another module provides publicly.",
      );
      expect((error as Error).message).toContain('Fix: add .provide(Database) to your application');
      expect(mistakeOf(error)?.docs).toBe(`${DI_DOCS}#module-requirements`);
    },
  );

  specTest(
    'a requirement two sibling modules provide names both and the fix',
    check('an-ambiguous-requirement-names-the-sibling-modules'),
    async () => {
      class Users {}
      const users: ContainerHolder = { getRegistrations: () => [provide(Users)], getRequirements: () => [] };
      const accounts: ContainerHolder = { getRegistrations: () => [provide(Users)], getRequirements: () => [] };
      const articles: ContainerHolder = { getRegistrations: () => [], getRequirements: () => [Users] };
      const ctx = new ContainerContext('app');
      ctx.mount(articles, 'articles');
      ctx.mount(users, 'users');
      ctx.mount(accounts, 'accounts');

      const error = await ctx.start().catch((e: unknown) => e);
      expect(error).toBeInstanceOf(RequirementNotMetError);
      expect((error as RequirementNotMetError).providedBy).toEqual(['users', 'accounts']);
      expect((error as Error).message).toContain(
        "Module 'articles' requires Users, which modules 'users', 'accounts' all provide publicly.",
      );
      expect(mistakeOf(error)?.fix).toBe(
        "keep one public provider of Users: register it with { visibility: 'private' } in the other modules, or add .provide(Users) to your application, which wins over the modules'",
      );
      expect(mistakeOf(error)?.docs).toBe(`${DI_DOCS}#module-requirements`);
    },
  );

  specTest(
    'a dependency two sibling modules provide, with no require(), fails at start too',
    check('an-ambiguous-requirement-names-the-sibling-modules'),
    async () => {
      class Users {}
      class Articles {}
      const ctx = new ContainerContext('app');
      ctx.mount(
        { getRegistrations: () => [provide(Articles, { deps: [Users] })], getRequirements: () => [] },
        'articles',
      );
      ctx.mount({ getRegistrations: () => [provide(Users)], getRequirements: () => [] }, 'users');
      ctx.mount({ getRegistrations: () => [provide(Users)], getRequirements: () => [] }, 'accounts');

      const error = await ctx.start().catch((e: unknown) => e);
      expect(error).toBeInstanceOf(RequirementNotMetError);
      expect((error as RequirementNotMetError).providedBy).toEqual(['users', 'accounts']);
    },
  );

  specTest(
    'a factory that resolves a token two sibling modules provide fails at start too',
    check('an-ambiguous-requirement-names-the-sibling-modules'),
    async () => {
      class Client {}
      class Orders {
        constructor(readonly client: Client) {}
      }
      const ctx = new ContainerContext('app');
      ctx.mount(
        {
          getRegistrations: () => [provide(Orders, (resolve) => new Orders(resolve(Client)))],
          getRequirements: () => [],
        },
        'orders',
      );
      ctx.mount({ getRegistrations: () => [provide(Client)], getRequirements: () => [] }, 'billing');
      ctx.mount({ getRegistrations: () => [provide(Client)], getRequirements: () => [] }, 'shipping');

      const error = await ctx.start().catch((e: unknown) => e);
      expect(error).toBeInstanceOf(RequirementNotMetError);
      expect((error as RequirementNotMetError).providedBy).toEqual(['billing', 'shipping']);
    },
  );

  specTest(
    'a mistake is one structured value the terminal text is rendered from',
    check('a-mistake-reads-as-a-structured-value'),
    () => {
      const mistake = {
        code: 'web.page-without-export',
        message: 'the page has no component',
        fix: 'export default page(Component)',
        docs: frameworkDocs('react-routing', 'route-files'),
        file: 'src/app/users/page.tsx',
        line: 3,
      };
      const error = new FrameworkMistakeException(mistake);
      expect(mistakeOf(error)).toEqual(mistake);
      expect(JSON.parse(JSON.stringify(mistakeOf(error)))).toEqual(mistake);
      expect(error.message).toBe(
        'the page has no component\n' +
          '  File: src/app/users/page.tsx:3\n' +
          '  Fix: export default page(Component)\n' +
          '  Docs: https://putnami.dev/docs/frameworks/typescript/react-routing#route-files',
      );
      expect(formatMistake({ ...mistake, file: undefined, line: undefined })).not.toContain('File:');
      expect(mistakeOf(new Error('plain'))).toBeUndefined();
      expect(mistakeOf({ mistake: { code: 'x' } })).toBeUndefined();
      expect(mistakeOf(null)).toBeUndefined();
    },
  );
});

describe('the other DI mistakes', () => {
  it('a cycle names how to break it and the page', async () => {
    class A {}
    class B {}
    const ctx = new ContainerContext('app');
    ctx.register(provide(A, { deps: [B] }));
    ctx.register(provide(B, { deps: [A] }));
    const error = await ctx.start().then(
      () => undefined,
      (e: unknown) => e,
    );
    expect(error).toBeInstanceOf(ContainerValidationError);
    expect(mistakeOf(error)).toMatchObject({
      code: 'di.circular-dependency',
      fix: expect.stringContaining('break the cycle'),
      docs: `${DI_DOCS}#validation`,
    });
    const cycle = new CircularDependencyError([A, B, A]);
    expect(cycle.message).toContain('Circular dependency detected: A → B → A');
    expect(mistakeOf(cycle)?.code).toBe('di.circular-dependency');
  });

  it('a duplicate provider names the fix and the page', () => {
    class Mailer {}
    const error = new DuplicateProviderError(Mailer, 'app');
    expect(error.message).toContain("Duplicate provider for Mailer in container 'app'.");
    expect(error.message).toContain('Fix: register each token once per container');
    expect(mistakeOf(error)).toMatchObject({ code: 'di.duplicate-provider', docs: `${DI_DOCS}#provider-registration` });
  });

  it('renders the other mistakes of the same check', () => {
    const text = formatMistake({
      code: 'x.y',
      message: 'two files',
      fix: 'rename a',
      docs: 'https://putnami.dev',
      file: 'a',
      also: [{ code: 'x.y', message: 'b', fix: 'rename b', docs: 'https://putnami.dev', file: 'b' }],
    });
    expect(text.endsWith('\n  Also: b: rename b')).toBe(true);
  });
});
