import { afterEach, describe, expect, it } from 'bun:test';
import * as runtime from '@putnami/runtime';
import * as application from '../../src';
import { createTestApp } from '../../src/testing';
import type { TestApp } from '../../src/testing/test-app';

let testApp: TestApp | undefined;

afterEach(async () => {
  await testApp?.stop();
  testApp = undefined;
});

describe('the HTTP exception family', () => {
  it('is re-exported by @putnami/application as the very classes of @putnami/runtime', () => {
    const HttpException = runtime.HttpException;
    const names = Object.entries(runtime)
      .filter(
        ([, value]) =>
          typeof value === 'function' && (value === HttpException || value.prototype instanceof HttpException),
      )
      .map(([name]) => name);
    expect(names).toContain('BadRequestException');
    const missing = names.filter((name) => !(name in application));
    expect(missing).toEqual([]);
    for (const name of names) {
      expect((application as Record<string, unknown>)[name]).toBe((runtime as Record<string, unknown>)[name]);
    }
    expect(application.isHttpException).toBe(runtime.isHttpException);
  });

  it('answers 400 when a route throws the re-exported BadRequestException', async () => {
    testApp = await createTestApp({
      configure: (app) =>
        app.getPlugin(application.HttpPlugin).get('/name', () => {
          throw new application.BadRequestException('name is required');
        }),
    });
    const res = await testApp.fetch('/name');
    expect(res.status).toBe(400);
    expect(await res.text()).toContain('name is required');
  });
});
