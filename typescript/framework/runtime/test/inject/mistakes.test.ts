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
    'mounting a module whose requirement the parent lacks names the provider and the page',
    check('an-unmet-module-requirement-names-its-fix-and-page'),
    () => {
      class Database {}
      const holder = {
        getRequirements: () => [Database],
        getRegistrations: () => [],
      } as unknown as ContainerHolder;
      const ctx = new ContainerContext('app');

      let error: unknown;
      try {
        ctx.mount(holder, 'billing');
      } catch (e) {
        error = e;
      }
      expect(error).toBeInstanceOf(RequirementNotMetError);
      expect((error as Error).message).toContain(
        'Fix: add .provide(Database) to your application before .use(billing)',
      );
      expect(mistakeOf(error)?.docs).toBe(`${DI_DOCS}#module-requirements`);
    },
  );

  specTest(
    'a requirement a mounted sibling provides names the sibling and the composition',
    check('an-unmet-requirement-a-sibling-provides-names-the-composition'),
    () => {
      class Users {}
      const users: ContainerHolder = { getRegistrations: () => [provide(Users)], getRequirements: () => [] };
      const articles: ContainerHolder = { getRegistrations: () => [], getRequirements: () => [Users] };
      const ctx = new ContainerContext('app');
      ctx.mount(users, 'users');

      let error: unknown;
      try {
        ctx.mount(articles, 'articles');
      } catch (e) {
        error = e;
      }
      expect(error).toBeInstanceOf(RequirementNotMetError);
      expect((error as RequirementNotMetError).providedBy).toEqual(['users']);
      expect((error as Error).message).toContain(
        "Module 'articles' requires Users, which module 'users' provides, but the two are not composed.",
      );
      expect(mistakeOf(error)?.fix).toBe(
        'compose them with composeModules([users, articles]) and .use() the result, or add .provide(Users) to your application before .use(articles)',
      );
      expect(mistakeOf(error)?.docs).toBe(`${DI_DOCS}#module-requirements`);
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
