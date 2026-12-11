import { Constrained, MinLength } from '@putnami/runtime';
import { endpoint } from '../../../../../src/api/route/endpoint';

// Fixture module of built-checks.test.ts: a multi-method route, each method with its own schema.
export const POST = endpoint()
  .body({ name: Constrained(MinLength(1)) })
  .handle(async (ctx) => ({ body: await ctx.body() }));

export const PUT = endpoint()
  .body({ count: Number })
  .handle(async (ctx) => ({ body: await ctx.body() }));
