import { endpoint, Optional } from '@putnami/application';

export default endpoint()
  .query({ name: Optional(String) })
  .handle((ctx) => {
    const { name } = ctx.queryParams();
    const who = name?.trim().toLowerCase() || 'world';
    return { message: `Hello, ${who}!` };
  });
