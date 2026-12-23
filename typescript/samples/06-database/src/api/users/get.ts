import { endpoint } from '@putnami/application';
import { Optional } from '@putnami/runtime';
import { Repository } from '@putnami/database';
import { Users } from '../../tables/users';

// GET /users — List users with optional filtering and pagination
export const GET = endpoint()
  .query({
    limit: Optional(Number),
    offset: Optional(Number),
    orderBy: Optional(String),
  })
  .handle(async (ctx) => {
    const query = ctx.queryParams();
    const repo = new Repository(Users);
    // The caller chooses the page size, between 1 and 100.
    const limit = Math.min(Math.max(1, query.limit ?? 50), 100);

    const users = await repo.find(
      {},
      {
        limit,
        offset: query.offset || 0,
        orderBy: query.orderBy || 'createdAt, id',
      },
    );

    const total = await repo.count({});

    return { users, total, limit, offset: query.offset || 0 };
  });
