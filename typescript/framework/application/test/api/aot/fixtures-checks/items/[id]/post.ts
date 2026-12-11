import { Constrained, Default, Email, Int, MinLength, Optional } from '@putnami/runtime';
import { endpoint } from '../../../../../../src/api/route/endpoint';

// Fixture endpoint of built-checks.test.ts: one schema for each input the build compiles.
export default endpoint()
  .params({ id: Int })
  .query({ verbose: Optional(Boolean) })
  .headers({ 'x-tenant': String })
  .body({ email: Email, name: Constrained(MinLength(1)), age: Default(Int, 30) })
  .handle(async (ctx) => ({
    params: ctx.params,
    query: ctx.queryParams(),
    headers: ctx.headerParams(),
    body: await ctx.body(),
  }));
